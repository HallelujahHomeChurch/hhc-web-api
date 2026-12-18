package postgres

import (
	"context"
	"database/sql"
	"errors"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/bulletins"
)

// Only the first Simplified PDF for an unpublished structured import. The
// caller holds the issue lock. Published pairs keep their separate approval path.
func privateHansImport(ctx context.Context, tx *sql.Tx, issue string) (bool, error) {
	var found bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (
 SELECT FROM hhc_web.online_bulletin_document d
 JOIN hhc_web.bulletin_history_import h ON h.document_id=d.id
 LEFT JOIN hhc_web.bulletin_version z ON z.issue_id=d.issue_id AND z.series=d.series AND z.locale='zh-Hans'
 WHERE d.issue_id=$1 AND d.series='general' AND d.content_locale='zh-Hant'
 AND d.published_revision IS NULL AND NOT EXISTS (
 SELECT FROM hhc_web.bulletin_published_version p WHERE p.issue_id=d.issue_id AND p.series=d.series AND p.locale='zh-Hans')
 AND (z.id IS NULL OR (z.published_at IS NULL AND EXISTS (
 SELECT FROM hhc_web.bulletin_product_command c
 WHERE c.issue_id=d.issue_id AND c.operation='complete_upload' AND c.result_json ? 'privateImportPin'
 AND c.result_json->'versions' @> jsonb_build_array(jsonb_build_object('id',z.id))
 AND NOT EXISTS (SELECT FROM hhc_web.publication_workflow w
 WHERE w.resource_type='bulletin' AND w.resource_id=d.issue_id AND w.series=z.series AND w.locale=z.locale
 AND w.workflow_type='bulletin_publish' AND w.status='completed'
 AND w.aggregate_version=(c.result_json->>'version')::bigint+1)))))`, issue).Scan(&found)
	return found, err
}

// Keep the pin internal to the immutable upload receipt. Replay decodes only
// Issue. No online revision, review, approval or source receipt is updated.
type privateImportReceipt struct {
	bulletins.Issue
	Pin string `json:"privateImportPin"`
}

// Recompute the same pin under lock immediately after creating the first
// edition, after metadata invalidation, before publish, and at first review.
// The version delta alone never establishes a PDF-only change.
func privateImportPin(ctx context.Context, tx *sql.Tx, issue string, base int64, step int) (string, error) {
	var pin string
	err := tx.QueryRowContext(ctx, `SELECT encode(sha256(convert_to(jsonb_build_array(
 i.id,i.issue_number,i.issue_date,h.issue_version,h.plan_checksum,h.layout_job_id,
 d.id,d.version,d.base_revision,d.local_revision,r.content_hash,r.layout_validation_hash,
 v.id,v.version,v.pdf_asset_id,v.pdf_sha256,v.title,v.subtitle,
 z.id,z.pdf_asset_id,z.pdf_sha256,z.title,z.subtitle,z.pdf_file_name)::text,'UTF8')),'hex')
 FROM hhc_web.bulletin_issue i
 JOIN hhc_web.bulletin_version v ON v.issue_id=i.id AND v.series='general' AND v.locale='zh-Hant'
 JOIN hhc_web.bulletin_published_version p ON p.issue_id=i.id AND p.series=v.series AND p.locale=v.locale
 JOIN hhc_web.bulletin_version z ON z.issue_id=i.id AND z.series=v.series AND z.locale='zh-Hans'
 JOIN hhc_web.online_bulletin_document d ON d.issue_id=i.id AND d.series=v.series AND d.content_locale=v.locale
 JOIN hhc_web.bulletin_history_import h ON h.document_id=d.id
 JOIN hhc_web.online_bulletin_revision r ON r.document_id=d.id AND r.revision=d.local_revision
 JOIN hhc_web.online_bulletin_layout_job j ON j.id=h.layout_job_id AND j.document_id=d.id
 WHERE i.id=$1 AND h.issue_version=$2 AND i.version=h.issue_version+$3::int
 AND i.issue_number BETWEEN 1 AND 1738 AND i.status=CASE WHEN $3=1 THEN 'draft' ELSE 'published' END
 AND v.status='published' AND v.pdf_asset_id=v.verified_pdf_asset_id AND v.pdf_asset_id=p.asset_id
 AND p.issue_number=i.issue_number AND p.issue_date=i.issue_date AND v.title=p.title AND v.subtitle=p.subtitle
 AND h.source_asset_id=v.pdf_asset_id AND v.pdf_sha256=r.source_asset_checksum
 AND NOT v.auto_publish AND NOT v.auto_notify AND v.online_intent_id IS NULL
 AND d.draft_status='ready' AND d.incoming_revision IS NULL AND d.published_revision IS NULL AND NOT d.metadata_sync_pending
 AND d.base_revision=h.revision AND d.local_revision=h.revision+1 AND d.version=h.document_version+1
 AND j.source_revision=h.revision AND j.result_revision=d.local_revision AND j.status='ready'
 AND j.canonical_metadata=jsonb_build_object('title',v.title,'subtitle',v.subtitle,'issueNumber',i.issue_number,'date',i.issue_date::text)
 AND z.pdf_asset_id=z.verified_pdf_asset_id AND z.pdf_asset_id<>v.pdf_asset_id AND z.pdf_sha256 ~ '^[0-9a-f]{64}$'
 AND z.pdf_file_name=i.issue_number::text||'-zh-Hans.pdf'
 AND NOT z.auto_publish AND NOT z.auto_notify AND z.online_intent_id IS NULL
 AND NOT EXISTS(SELECT FROM hhc_web.online_bulletin_document x WHERE x.issue_id=i.id AND x.id<>d.id)
 AND NOT EXISTS(SELECT FROM hhc_web.online_bulletin_confirmation x WHERE x.document_id=d.id)
 AND NOT EXISTS(SELECT FROM hhc_web.bulletin_history_evidence x WHERE x.document_id=d.id)
 AND NOT EXISTS(SELECT FROM hhc_web.online_bulletin_publication x WHERE x.document_id=d.id)
 AND NOT EXISTS(SELECT FROM hhc_web.online_bulletin_conversion_job WHERE issue_id=i.id AND status IN ('queued','converting'))
 AND NOT EXISTS(SELECT FROM hhc_web.online_bulletin_extraction_job WHERE issue_id=i.id AND NOT superseded)
 AND NOT EXISTS(SELECT FROM hhc_web.online_bulletin_layout_job WHERE document_id=d.id AND status IN ('queued','validating'))
 AND NOT EXISTS(SELECT FROM hhc_web.online_bulletin_update_job WHERE document_id=d.id AND status IN ('queued','planning'))
 AND NOT EXISTS(SELECT FROM hhc_web.outbox_event WHERE aggregate_id=i.id AND event_type='bulletin.online.ensure_extraction' AND status<>'delivered')
 AND NOT EXISTS(SELECT FROM hhc_web.publication_workflow WHERE resource_id=i.id AND resource_type='bulletin' AND status NOT IN ('completed','cancelled'))
 AND (($3<2 AND z.version=1 AND z.status='draft' AND z.published_at IS NULL
  AND NOT EXISTS(SELECT FROM hhc_web.bulletin_published_version x WHERE x.issue_id=i.id AND x.series=z.series AND x.locale=z.locale))
 OR ($3=2 AND z.version=2 AND z.status='published' AND EXISTS (
 SELECT FROM hhc_web.bulletin_published_version x WHERE x.issue_id=i.id AND x.series=z.series AND x.locale=z.locale
 AND x.version=i.version AND x.asset_id=z.pdf_asset_id AND x.title=z.title AND x.subtitle=z.subtitle
 AND x.issue_number=i.issue_number AND x.issue_date=i.issue_date)))
 FOR UPDATE OF i,v,p,z,d,h,j`, issue, base, step).Scan(&pin)
	if errors.Is(err, sql.ErrNoRows) {
		return "", bulletins.ErrConflict
	}
	return pin, err
}

// The publisher must be the attaching actor. Later review (empty actor)
// checks the recorded workflow owner instead of constraining the reviewer.
func verifyPrivateImportPDF(ctx context.Context, tx *sql.Tx, issue string, base int64, actor string) error {
	step := 1
	if actor == "" {
		step = 2
	}
	pin, err := privateImportPin(ctx, tx, issue, base, step)
	if err != nil {
		return err
	}
	var ok bool
	err = tx.QueryRowContext(ctx, `SELECT count(*)=1 AND bool_and(c.result_json->>'privateImportPin'=$2 AND
 CASE WHEN $3::text<>'' THEN c.actor_id=$3 ELSE EXISTS (
 SELECT FROM hhc_web.publication_workflow w JOIN hhc_web.bulletin_version z
 ON z.issue_id=w.resource_id AND z.series=w.series AND z.locale=w.locale AND z.pdf_asset_id=w.asset_id
 WHERE w.resource_id=c.issue_id AND w.resource_type='bulletin' AND w.workflow_type='bulletin_publish'
 AND w.series='general' AND w.locale='zh-Hans' AND w.aggregate_version=$4
 AND w.created_by::text=c.actor_id AND w.status='completed') END)
 FROM hhc_web.bulletin_product_command c WHERE c.issue_id=$1 AND c.operation='complete_upload'
 AND c.result_json ? 'privateImportPin' AND (c.result_json->>'version')::bigint=$4::bigint-1`, issue, pin, actor, base+2).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return bulletins.ErrConflict
	}
	return nil
}
