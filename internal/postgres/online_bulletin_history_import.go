package postgres

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/auditclient"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/bulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/platform"
)

// ImportHistoryDraft stages the first structured Traditional revision. The API
// has already checked the live asset. The same locks as extraction staging
// protect its canonical metadata and the absence of a competing document.
func (r *Repository) ImportHistoryDraft(ctx context.Context, issueID string, input onlinebulletins.HistoryDraftInput, actor string, now time.Time) (onlinebulletins.HistoryDraftResult, error) {
	var out onlinebulletins.HistoryDraftResult
	src := input.Source
	if !input.Valid() || now.IsZero() || uuid.Validate(issueID) != nil {
		return out, bulletins.ErrInvalid
	}
	if input.FailedJobID != "" {
		id, err := uuid.Parse(input.FailedJobID)
		if err != nil || id.String() != input.FailedJobID {
			return out, bulletins.ErrInvalid
		}
	}
	prov, ok := auditclient.ProvenanceFromContext(ctx)
	if !ok || r.auditOutbox == nil || prov.ActorType != "user" || prov.ActorID != actor || !auditclient.ValidActorRequest(actor, prov.RequestID) {
		return out, bulletins.ErrAuditUnavailable
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if err := requireBulletinCutoverOpen(ctx, tx); err != nil {
		return out, err
	}
	var canonical onlinebulletins.CanonicalMetadata
	err = tx.QueryRowContext(ctx, `SELECT v.title,v.subtitle,i.issue_number,i.issue_date::text`+historicalSourceSQL+`
 AND i.id=$1 AND i.version=$2 AND v.pdf_asset_id=$3 AND v.pdf_sha256=$4
 AND i.issue_number=$5 AND i.issue_date::text=$6 FOR UPDATE OF i,v,p`, issueID, input.CanonicalVersion, src.AssetID, src.SHA, src.Number, src.Date).Scan(&canonical.Title, &canonical.Subtitle, &canonical.IssueNumber, &canonical.Date)
	if errors.Is(err, sql.ErrNoRows) {
		return out, bulletins.ErrPrecondition
	}
	if err != nil {
		return out, err
	}
	doc, hash, err := onlinebulletins.BuildHistoryDraft(issueID, input, canonical)
	if err != nil {
		return out, bulletins.ErrInvalid
	}
	replayOnly := false
	if input.DryRun {
		submission, _, err := onlinebulletins.MarshalLayoutSubmission(doc, canonical)
		if err != nil || len(submission) > onlinebulletins.MaxDocumentBytes {
			return out, bulletins.ErrInvalid
		}
	} else if hash != input.PlanHash {
		if !onlinebulletins.MatchesPriorHistoryPlan(input, canonical, doc) {
			return out, bulletins.ErrPrecondition
		}
		hash, replayOnly = input.PlanHash, true
	}
	out.DryRun, out.PlanHash = input.DryRun, hash
	var origin any
	if input.ExtractorDraft != nil {
		origin = mustJSON(input.ExtractorDraft)
	}
	// Use the original immutable receipt, even if layout has since completed.
	// Replaying cannot save another revision or enqueue another wake/audit.
	if !input.DryRun {
		err = tx.QueryRowContext(ctx, `SELECT h.document_id::text,h.document_version,h.revision,h.layout_job_id::text
 FROM hhc_web.bulletin_history_import h
 JOIN hhc_web.online_bulletin_revision b ON b.document_id=h.document_id AND b.revision=h.revision
 WHERE b.issue_id=$1 AND h.issue_version=$2 AND h.plan_checksum=$3 AND b.created_by=$4
 AND h.source_asset_id=$5 AND b.source_asset_checksum=$6 AND coalesce(h.failed_job_id::text,'')=$7
 AND h.extractor_draft IS NOT DISTINCT FROM $8::jsonb`,
			issueID, input.CanonicalVersion, hash, actor, src.AssetID, src.SHA, input.FailedJobID, origin).Scan(&out.DocumentID, &out.Version, &out.Revision, &out.LayoutJobID)
		if err == nil {
			out.Replay = true
			return out, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return out, err
		}
	}
	if replayOnly {
		return out, bulletins.ErrPrecondition
	}
	version := int64(1)
	job := input.FailedJobID
	if prior := input.ExtractorDraft; prior != nil {
		job = prior.ExtractionJobID
		err = tx.QueryRowContext(ctx, extractorHistoryImportSQL, issueID, job, actor,
			input.CanonicalVersion, src.AssetID, src.SHA, mustJSON(canonical),
			prior.DocumentID, prior.Version, prior.BaseRevision, prior.LocalRevision, prior.LayoutJobID).
			Scan(&out.DocumentID, &out.Version, &out.Revision)
		if errors.Is(err, sql.ErrNoRows) {
			return out, bulletins.ErrConflict
		}
		if err != nil {
			return out, err
		}
		version = out.Version
	} else if job == "" {
		var exists bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM hhc_web.online_bulletin_document WHERE issue_id=$1 AND series='general')`, issueID).Scan(&exists); err != nil {
			return out, err
		}
		if exists {
			return out, bulletins.ErrConflict
		}
	} else {
		err = tx.QueryRowContext(ctx, emptyHistoryImportSQL, issueID, input.FailedJobID, actor, input.CanonicalVersion, src.AssetID, src.SHA, mustJSON(canonical)).Scan(&out.DocumentID)
		if errors.Is(err, sql.ErrNoRows) {
			return out, bulletins.ErrConflict
		}
		if err != nil {
			return out, err
		}
	}
	if input.DryRun {
		return out, nil
	}
	if job == "" {
		out.DocumentID = platform.NewID()
		if _, err = tx.ExecContext(ctx, `INSERT INTO hhc_web.online_bulletin_document(id,issue_id,series,content_locale,created_at,updated_at) VALUES($1,$2,'general','zh-Hant',$3,$3)`, out.DocumentID, issueID, now); err != nil {
			return out, err
		}
	} else {
		// Keep the extraction job and all its evidence, but exclude it from live state.
		if _, err = tx.ExecContext(ctx, `UPDATE hhc_web.online_bulletin_extraction_job SET superseded=true WHERE id=$1`, job); err != nil {
			return out, err
		}
	}
	saved, err := writeOnlineLocal(ctx, tx, onlinebulletins.SavedDraft{DocumentID: out.DocumentID, Version: version}, doc, nil, "history-structured", canonical, actor, now)
	if err != nil {
		return out, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE hhc_web.online_bulletin_document SET base_revision=$2 WHERE id=$1`, saved.DocumentID, saved.Revision); err != nil {
		return out, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO hhc_web.bulletin_history_import
 (document_id,revision,document_version,issue_version,plan_checksum,source_asset_id,failed_job_id,layout_job_id,provenance,extractor_draft)
 VALUES($1,$2,$3,$4,$5,$6,NULLIF($7,'')::uuid,$8,$9,$10)`, saved.DocumentID, saved.Revision, saved.Version, input.CanonicalVersion, hash, src.AssetID, input.FailedJobID, saved.LayoutJobID, mustJSON(input.Provenance), origin); err != nil {
		return out, err
	}
	if err = r.enqueueBulletinAudit(ctx, tx, "cms.bulletin.online.update", saved.DocumentID, actor, now); err != nil {
		return out, err
	}
	out.Version, out.Revision, out.LayoutJobID = saved.Version, saved.Revision, saved.LayoutJobID
	return out, tx.Commit()
}

// An import is not an extraction retry. Even a failed replacement is eligible
// only while its original editor, metadata and published source still match.
const emptyHistoryImportSQL = `SELECT d.id::text
 FROM hhc_web.online_bulletin_document d
 JOIN hhc_web.online_bulletin_extraction_job j ON j.document_id=d.id AND j.issue_id=d.issue_id
 WHERE d.issue_id=$1 AND j.id=$2 AND j.authorizer_id=$3 AND j.history_issue_version=$4
 AND j.source_asset_id=$5 AND j.source_asset_checksum=$6 AND j.requested_metadata=$7::jsonb
 AND j.status='failed' AND j.attempts>0 AND NOT j.superseded
 AND j.last_error_code IN ('recognition_failed','unsupported_source','source_limit','extraction_failed')
 AND j.series='general' AND j.content_locale='zh-Hant' AND j.template_version='v1'
 AND j.lease_token IS NULL AND j.lease_until IS NULL AND j.snapshot_json IS NULL AND j.result_revision IS NULL
 AND NOT j.auto_publish AND j.publication_intent_id IS NULL AND j.publication_intent_epoch IS NULL
 AND d.series='general' AND d.content_locale='zh-Hant' AND d.version=1 AND d.draft_status='extracting'
 AND NOT d.metadata_sync_pending AND d.base_revision IS NULL AND d.local_revision IS NULL
 AND d.incoming_revision IS NULL AND d.published_revision IS NULL
 AND NOT EXISTS (SELECT FROM hhc_web.online_bulletin_document x WHERE x.issue_id=d.issue_id AND x.series='general' AND x.id<>d.id)
 AND NOT EXISTS (SELECT FROM hhc_web.online_bulletin_revision x WHERE x.document_id=d.id)
 AND NOT EXISTS (SELECT FROM hhc_web.online_bulletin_extraction_job x WHERE x.document_id=d.id AND x.id<>j.id AND NOT x.superseded)
 FOR UPDATE OF d,j`

// Only the first extraction and an optional unchanged retry after layout
// failure are eligible. A Simplified PDF may have advanced the issue version;
// the original asset, metadata and current canonical version must still match.
const extractorHistoryImportSQL = `SELECT d.id::text,d.version,d.local_revision
 FROM hhc_web.online_bulletin_document d
 JOIN hhc_web.online_bulletin_extraction_job j ON j.document_id=d.id AND j.issue_id=d.issue_id
 JOIN hhc_web.online_bulletin_revision b ON b.document_id=d.id AND b.revision=d.base_revision
 JOIN hhc_web.online_bulletin_layout_job l ON l.document_id=d.id AND l.result_revision=d.local_revision
 JOIN hhc_web.online_bulletin_revision s ON s.document_id=d.id AND s.revision=l.source_revision
 JOIN hhc_web.online_bulletin_revision r ON r.document_id=d.id AND r.revision=d.local_revision
 WHERE d.issue_id=$1 AND j.id=$2 AND j.authorizer_id=$3 AND (j.history_issue_version=$4 OR
 (j.history_issue_version=$4-2 AND EXISTS (
 SELECT FROM hhc_web.bulletin_version cv JOIN hhc_web.bulletin_published_version cp
 ON cp.issue_id=cv.issue_id AND cp.series=cv.series AND cp.locale=cv.locale
 WHERE cv.issue_id=d.issue_id AND cv.series=d.series AND cv.locale='zh-Hans'
 AND cv.status='published' AND cv.pdf_asset_id=cp.asset_id AND cv.pdf_asset_id<>'')))
 AND j.source_asset_id=$5 AND j.source_asset_checksum=$6 AND j.requested_metadata=$7::jsonb
 AND d.id=$8 AND d.version=$9 AND d.base_revision=$10 AND d.local_revision=$11 AND l.id=$12
 AND d.series='general' AND d.content_locale='zh-Hant' AND d.draft_status='ready'
 AND d.base_revision=1 AND d.local_revision IN (2,3) AND d.version=d.local_revision+1
 AND d.incoming_revision IS NULL AND d.published_revision IS NULL AND NOT d.metadata_sync_pending
 AND j.status='review_ready' AND NOT j.superseded AND j.result_revision=d.base_revision
 AND j.series=d.series AND j.content_locale=d.content_locale AND j.template_version='v1'
 AND j.lease_token IS NULL AND j.lease_until IS NULL AND NOT j.auto_publish
 AND j.publication_intent_id IS NULL AND j.publication_intent_epoch IS NULL
 AND b.created_by='bulletin-extractor' AND b.source_asset_checksum=$6
 AND s.source_asset_checksum=$6 AND s.document_json=b.document_json AND s.content_hash=b.content_hash
 AND l.status='ready' AND l.source_revision=d.local_revision-1 AND l.content_hash=s.content_hash
 AND l.canonical_metadata=j.requested_metadata AND r.source_asset_checksum=$6
 AND r.created_by='bulletin-layout-validator' AND r.review_issues='[]'::jsonb
 AND (s.revision=1 OR (s.revision=2 AND s.created_by=$3 AND EXISTS(
 SELECT FROM hhc_web.online_bulletin_layout_job y WHERE y.document_id=d.id AND y.source_revision=1
 AND y.status='failed' AND y.content_hash=b.content_hash AND y.canonical_metadata=l.canonical_metadata)))
 AND NOT EXISTS (SELECT FROM hhc_web.online_bulletin_document x WHERE x.issue_id=d.issue_id AND x.series=d.series AND x.id<>d.id)
 AND NOT EXISTS (SELECT FROM hhc_web.online_bulletin_revision x WHERE x.document_id=d.id AND x.revision>d.local_revision)
 AND NOT EXISTS (SELECT FROM hhc_web.online_bulletin_extraction_job x WHERE x.document_id=d.id AND x.id<>j.id AND NOT x.superseded)
 AND NOT EXISTS (SELECT FROM hhc_web.online_bulletin_layout_job x WHERE x.document_id=d.id AND x.status IN ('queued','validating'))
 AND NOT EXISTS (SELECT FROM hhc_web.online_bulletin_publication x WHERE x.document_id=d.id)
 AND NOT EXISTS (SELECT FROM hhc_web.online_bulletin_confirmation x WHERE x.document_id=d.id)
 AND NOT EXISTS (SELECT FROM hhc_web.bulletin_history_import x WHERE x.document_id=d.id)
 AND NOT EXISTS (SELECT FROM hhc_web.bulletin_history_evidence x WHERE x.document_id=d.id)
 FOR UPDATE OF d,j,l`
