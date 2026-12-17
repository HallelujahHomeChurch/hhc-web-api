package postgres

import (
	"context"
	"database/sql"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/auditclient"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/bulletins"
)

// Both callers already hold the issue lock and audit the enclosing command.
// Pin the actor/request without issuing another approval or confirmation.
func hansPDFRequest(ctx context.Context, actor string) (string, error) {
	p, ok := auditclient.ProvenanceFromContext(ctx)
	if !ok || p.ActorType != "user" || p.ActorID != actor || !auditclient.ValidActorRequest(actor, p.RequestID) {
		return "", bulletins.ErrAuditUnavailable
	}
	return p.RequestID, nil
}

// Each step requires the same two published, unmodified reading editions. Lock
// the documents and approvals as well as the canonical PDF rows. No extraction,
// conversion or layout may be running when the aggregate version advances.
const hansPDFPair = `
 JOIN hhc_web.bulletin_version z ON z.issue_id=i.id AND z.series='general' AND z.locale='zh-Hans'
 JOIN hhc_web.online_bulletin_document t ON t.issue_id=i.id AND t.series='general' AND t.content_locale='zh-Hant'
 JOIN hhc_web.online_bulletin_document s ON s.issue_id=i.id AND s.series='general' AND s.content_locale='zh-Hans'
 JOIN hhc_web.bulletin_history_approval a ON a.document_id=t.id AND a.revision=t.published_revision AND a.revoked_at IS NULL
 JOIN hhc_web.bulletin_history_approval b ON b.document_id=s.id AND b.revision=s.published_revision AND b.revoked_at IS NULL
  AND b.plan_checksum=a.plan_checksum AND b.issue_version=a.issue_version AND b.source_checksum=a.source_checksum
 JOIN hhc_web.online_bulletin_publication pt ON pt.document_id=t.id AND pt.revision=t.published_revision
 JOIN hhc_web.online_bulletin_publication ps ON ps.document_id=s.id AND ps.revision=s.published_revision
 WHERE t.draft_status='published' AND s.draft_status='published'
  AND t.local_revision=t.published_revision AND s.local_revision=s.published_revision
  AND t.incoming_revision IS NULL AND s.incoming_revision IS NULL
  AND NOT t.metadata_sync_pending AND NOT s.metadata_sync_pending
  AND (SELECT count(*) FROM hhc_web.bulletin_history_approval
       WHERE document_id IN (t.id,s.id) AND revoked_at IS NULL)=2
  AND NOT z.auto_publish AND NOT z.auto_notify AND z.online_intent_id IS NULL
  AND z.public_grant_id IS NULL AND z.retiring_asset_id IS NULL AND z.retiring_grant_id IS NULL
  AND z.published_at IS NULL
  AND pt.canonical_metadata=jsonb_build_object('issueNumber',i.issue_number,'date',i.issue_date::text,'title',i.title,'subtitle',i.subtitle)
  AND ps.canonical_metadata=jsonb_build_object('issueNumber',i.issue_number,'date',i.issue_date::text,'title',z.title,'subtitle',z.subtitle)
  AND NOT EXISTS (SELECT FROM hhc_web.bulletin_published_version p WHERE p.issue_id=i.id AND p.series='general' AND p.locale='zh-Hans')
  AND NOT EXISTS (SELECT FROM hhc_web.online_bulletin_conversion_job WHERE issue_id=i.id AND status IN ('queued','converting'))
  AND NOT EXISTS (SELECT FROM hhc_web.online_bulletin_extraction_job WHERE issue_id=i.id AND NOT superseded AND status IN ('queued','parsing'))
  AND NOT EXISTS (SELECT FROM hhc_web.online_bulletin_layout_job WHERE document_id IN (t.id,s.id) AND status IN ('queued','validating'))
  AND NOT EXISTS (SELECT FROM hhc_web.online_bulletin_update_job WHERE document_id IN (t.id,s.id) AND status IN ('queued','planning'))
`

const insertHansPDFCarry = `INSERT INTO hhc_web.bulletin_hans_pdf_carry
 (issue_id,phase,source_version,issue_version,prior_version,hant_document_id,hant_revision,hans_document_id,hans_revision,
 plan_checksum,source_asset_id,pdf_asset_id,pdf_sha256,pdf_version,workflow_id,actor_id,request_id,created_at)`

// Called immediately before the edition upsert. This path can fill the blank
// created during conversion, never create a missing edition or replace a PDF.
func beginHansPDFCarry(ctx context.Context, tx *sql.Tx, issue string, expected int64, input bulletins.PutVersionInput, actor string, now time.Time) error {
	req, err := hansPDFRequest(ctx, actor)
	if err != nil {
		return err
	}
	return productAffected(tx.ExecContext(ctx, `WITH original AS (
 SELECT i.id,i.version,i.issue_number,i.issue_date,v.pdf_asset_id,v.title,v.subtitle`+historicalSourceSQL+`
 AND i.id=$1 AND i.version=$2 FOR UPDATE OF i,v,p
 ) `+insertHansPDFCarry+`
 SELECT i.id,'attach',i.version,i.version+1,NULL,t.id,t.published_revision,s.id,s.published_revision,
 a.plan_checksum,i.pdf_asset_id,$3,$4,z.version+1,NULL,$5,$6,$7 FROM original i`+hansPDFPair+`
 AND a.issue_version=i.version AND z.status='draft' AND z.title=$8 AND z.subtitle=$9
 AND z.pdf_asset_id='' AND z.pdf_file_name='' AND z.pdf_sha256='' AND z.verified_pdf_asset_id IS NULL
 AND $10::text=i.issue_number::text||'-zh-Hans.pdf' AND $3::text<>'' AND $3<>i.pdf_asset_id AND $4::text ~ '^[0-9a-f]{64}$'
 AND EXISTS (SELECT FROM hhc_web.bulletin_history_current x WHERE x.document_id=t.id AND x.revision=t.published_revision)
 AND EXISTS (SELECT FROM hhc_web.bulletin_history_current x WHERE x.document_id=s.id AND x.revision=s.published_revision)
 FOR UPDATE OF z,t,s,a,b ON CONFLICT DO NOTHING`,
		issue, expected, input.PDFAssetID, input.HistoryPDFSHA256, actor, req, now, input.Title, input.Subtitle, input.PDFFileName))
}

// The workflow, its asset and the second receipt must commit together. The
// approved pair must already be visible at the new version before commit.
func publishHansPDFCarry(ctx context.Context, tx *sql.Tx, issue string, expected int64, workflow bulletins.Workflow, actor string, now time.Time) error {
	req, err := hansPDFRequest(ctx, actor)
	if err != nil {
		return err
	}
	if workflow.AggregateVersion != expected+1 || workflow.Status != "waiting_asset_scan" {
		return bulletins.ErrConflict
	}
	err = productAffected(tx.ExecContext(ctx, `WITH original AS (
 SELECT i.id,i.version,i.issue_number,i.issue_date,v.pdf_asset_id,v.title,v.subtitle,
 c.source_version,c.issue_version,c.pdf_asset_id AS asset,c.pdf_sha256,c.pdf_version,c.plan_checksum,
 c.hant_document_id,c.hans_document_id,c.hant_revision,c.hans_revision
 FROM hhc_web.bulletin_issue i
 JOIN hhc_web.bulletin_version v ON v.issue_id=i.id AND v.series='general' AND v.locale='zh-Hant'
 JOIN hhc_web.bulletin_hans_pdf_carry c ON c.issue_id=i.id AND c.phase='attach' AND c.issue_version=$2 AND c.source_asset_id=v.pdf_asset_id
 JOIN hhc_web.publication_workflow w ON w.resource_id=i.id AND w.id=$3 AND w.aggregate_version=i.version
  AND w.asset_id=c.pdf_asset_id AND w.created_by=$4 AND w.status='waiting_asset_scan'
 WHERE i.id=$1 AND i.version=c.issue_version+1 AND i.status='publishing'
 AND NOT v.auto_publish AND NOT v.auto_notify AND v.online_intent_id IS NULL
 FOR UPDATE OF i,v,c,w
 ) `+insertHansPDFCarry+`
 SELECT i.id,'publish',i.source_version,i.version,i.issue_version,t.id,t.published_revision,s.id,s.published_revision,
 i.plan_checksum,i.pdf_asset_id,i.asset,i.pdf_sha256,z.version,$3,$4::uuid,$5,$6 FROM original i`+hansPDFPair+`
 AND t.id=i.hant_document_id AND s.id=i.hans_document_id AND t.published_revision=i.hant_revision AND s.published_revision=i.hans_revision
 AND a.plan_checksum=i.plan_checksum AND a.issue_version=i.source_version
 AND z.status='publishing' AND z.version=i.pdf_version+1 AND z.pdf_asset_id=i.asset
 AND z.pdf_file_name=i.issue_number::text||'-zh-Hans.pdf' AND z.verified_pdf_asset_id=i.asset AND z.pdf_sha256=i.pdf_sha256
 FOR UPDATE OF z,t,s,a,b ON CONFLICT DO NOTHING`, issue, expected, workflow.ID, actor, req, now))
	if err != nil {
		return err
	}
	var count int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM hhc_web.bulletin_history_current h
 JOIN hhc_web.bulletin_hans_pdf_carry c ON c.issue_id=$1 AND c.phase='publish'
 AND h.document_id IN (c.hant_document_id,c.hans_document_id)`, issue).Scan(&count); err != nil {
		return err
	}
	if count != 2 {
		return bulletins.ErrConflict
	}
	return nil
}
