package postgres

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/auditclient"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/bulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/platform"
)

// Recheck the published source at enqueue, worker claim and result commit.
// Never adopt, cancel or replace an automatic production or publication.
const historicalSourceSQL = `
 FROM hhc_web.bulletin_issue i
 JOIN hhc_web.bulletin_version v ON v.issue_id=i.id AND v.series='general' AND v.locale='zh-Hant'
 JOIN hhc_web.bulletin_published_version p ON p.issue_id=i.id AND p.series=v.series AND p.locale=v.locale
 WHERE i.issue_number BETWEEN 1 AND 1738 AND i.status='published' AND v.status='published'
 AND v.pdf_asset_id=v.verified_pdf_asset_id AND v.pdf_asset_id=p.asset_id
 AND i.issue_number=p.issue_number AND i.issue_date=p.issue_date AND v.title=p.title AND v.subtitle=p.subtitle
 AND NOT v.auto_publish AND NOT v.auto_notify AND v.online_intent_id IS NULL
 AND NOT EXISTS (SELECT FROM hhc_web.outbox_event WHERE aggregate_id=i.id AND event_type='bulletin.online.ensure_extraction' AND status<>'delivered')
 AND NOT EXISTS (SELECT FROM hhc_web.publication_workflow WHERE resource_id=i.id AND resource_type='bulletin' AND status NOT IN ('completed','cancelled'))
`

func (r *Repository) stageHistoricalRecognition(ctx context.Context, tx *sql.Tx, issueID string, input onlinebulletins.QueueExtractionInput, actor string, now time.Time) (onlinebulletins.QueuedExtraction, error) {
	var result onlinebulletins.QueuedExtraction
	src := input.HistorySource
	if !r.llmBulletinExtraction || src == nil || !input.ValidHistoryRequest() || input.SourceAssetID != src.AssetID || input.SourceChecksum != src.SHA {
		return result, bulletins.ErrInvalid
	}
	prov, ok := auditclient.ProvenanceFromContext(ctx)
	if !ok || r.auditOutbox == nil || prov.ActorType != "user" || prov.ActorID != actor || !auditclient.ValidActorRequest(actor, prov.RequestID) {
		return result, bulletins.ErrAuditUnavailable
	}

	var canonical onlinebulletins.CanonicalMetadata
	err := tx.QueryRowContext(ctx, `SELECT v.title,v.subtitle,i.issue_number,i.issue_date::text`+historicalSourceSQL+`
 AND i.id=$1 AND i.version=$2 AND v.pdf_asset_id=$3 AND v.pdf_sha256=$4
 AND i.issue_number=$5 AND i.issue_date::text=$6 FOR UPDATE OF i,v,p`, issueID, input.CanonicalVersion, src.AssetID, src.SHA, src.Number, src.Date).Scan(&canonical.Title, &canonical.Subtitle, &canonical.IssueNumber, &canonical.Date)
	if errors.Is(err, sql.ErrNoRows) {
		return result, bulletins.ErrPrecondition
	}
	if err != nil {
		return result, err
	}
	// Separate statement after the issue lock so concurrent attempts see the winner.
	if input.Retry {
		var replay bool
		result, replay, err = reserveHistoryRetry(ctx, tx, issueID, input, actor, r.bulletinExtractorVersion())
		if err != nil || replay {
			return result, err
		}
	} else {
		var exists bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM hhc_web.online_bulletin_document WHERE issue_id=$1 AND series='general')`, issueID).Scan(&exists); err != nil {
			return result, err
		}
		if exists {
			return result, bulletins.ErrConflict
		}

		result.DocumentID, result.Version = platform.NewID(), 1

		if _, err = tx.ExecContext(ctx, `INSERT INTO hhc_web.online_bulletin_document(id,issue_id,series,content_locale,created_at,updated_at) VALUES($1,$2,'general','zh-Hant',$3,$3)`, result.DocumentID, issueID, now); err != nil {
			return result, err
		}
	}
	result.Job = onlinebulletins.AdminJob{ID: platform.NewID(), Status: "queued"}
	if _, err = tx.ExecContext(ctx, `INSERT INTO hhc_web.online_bulletin_extraction_job
 (id,document_id,issue_id,series,content_locale,source_asset_id,source_asset_checksum,template_version,extractor_version,
 available_at,created_at,updated_at,template_snapshot_json,learning_rules_json,authorizer_id,authorizer_request_id,auto_publish,requested_metadata,history_issue_version)
 VALUES($1,$2,$3,'general','zh-Hant',$4,$5,'v1',$6,$7,$7,$7,$8,'[]',$9,$10,false,$11,$12)`,
		result.Job.ID, result.DocumentID, issueID, input.SourceAssetID, input.SourceChecksum, r.bulletinExtractorVersion(), now,
		mustJSON(onlinebulletins.ConversionTemplateSettings()), actor, prov.RequestID, mustJSON(canonical), input.CanonicalVersion); err != nil {
		return result, err
	}
	if input.Retry {
		if err = copyVerifiedRecognitionPrefix(ctx, tx, input.HistoryFailedJobID, result.Job.ID); err != nil {
			return result, err
		}
	}
	if err = r.enqueueBulletinAudit(ctx, tx, "cms.bulletin.online.extract", result.DocumentID, actor, now); err != nil {
		return result, err
	}
	return result, enqueueOnlineBulletinWake(ctx, tx, result.Job.ID, now)
}

func historicalRecognitionSourceMatches(ctx context.Context, tx *sql.Tx, job onlinebulletins.ExtractionJob) (bool, error) {
	var valid bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1`+historicalSourceSQL+`
 AND EXISTS (SELECT 1 FROM hhc_web.online_bulletin_extraction_job j
 JOIN hhc_web.online_bulletin_document d ON d.id=j.document_id AND d.issue_id=j.issue_id
 WHERE j.id=$1 AND j.issue_id=$2 AND j.extractor_version=$3 AND j.issue_id=i.id AND j.history_issue_version=i.version AND NOT j.superseded
 AND j.requested_metadata=jsonb_build_object('title',v.title,'subtitle',v.subtitle,'issueNumber',i.issue_number,'date',i.issue_date::text)
 AND j.source_asset_id=v.pdf_asset_id AND j.source_asset_checksum=v.pdf_sha256
 AND d.version=1 AND d.base_revision IS NULL AND d.local_revision IS NULL AND d.incoming_revision IS NULL AND d.published_revision IS NULL
 AND NOT EXISTS (SELECT FROM hhc_web.online_bulletin_document x WHERE x.issue_id=i.id AND x.series='general' AND x.id<>d.id)))`, job.ID, job.Canonical.IssueID, job.ExtractorVersion).Scan(&valid)
	return valid, err
}

// The read-side eligibility hint and the write-side lock use the same source
// and empty-document conditions. Only the write path verifies the actor and
// rechecks the live Asset. The old job ID fences replays even after a failure.
const historyRetryCandidateSQL = `
 j.status='failed' AND j.attempts>0
 AND ((j.extractor_version=$5 AND j.last_error_code IN ('cutover_interrupted','recognition_failed','extractor_update_required','extraction_timeout','attempt_limit'))
 OR (j.extractor_version<>$5 AND j.extractor_version LIKE 'azure-bulletin-v1-%' AND j.last_error_code IN ('cutover_interrupted','recognition_failed','extractor_update_required','history_source_changed','attempt_limit','extraction_timeout')))
 AND j.template_version='v1' AND j.lease_token IS NULL AND j.lease_until IS NULL
 AND j.snapshot_json IS NULL AND j.result_revision IS NULL
 AND NOT j.auto_publish AND j.publication_intent_id IS NULL AND j.publication_intent_epoch IS NULL
 AND d.series='general' AND d.content_locale='zh-Hant'
 AND d.version=1 AND d.draft_status='extracting' AND NOT d.metadata_sync_pending
 AND d.base_revision IS NULL AND d.local_revision IS NULL AND d.incoming_revision IS NULL AND d.published_revision IS NULL
 AND NOT EXISTS (SELECT FROM hhc_web.online_bulletin_revision x WHERE x.document_id=d.id)
 AND NOT EXISTS (SELECT FROM hhc_web.online_bulletin_document x WHERE x.issue_id=d.issue_id AND x.series='general' AND x.id<>d.id)
 AND EXISTS (SELECT 1` + historicalSourceSQL + `
 AND i.id=d.issue_id AND i.id=j.issue_id AND j.history_issue_version=i.version
 AND j.source_asset_id=v.pdf_asset_id AND j.source_asset_checksum=v.pdf_sha256
 AND j.requested_metadata=jsonb_build_object('title',v.title,'subtitle',v.subtitle,'issueNumber',i.issue_number,'date',i.issue_date::text))`

// Called with the issue and published PDF locked. Keep the failed job,
// evidence, attempts, timestamps and original authorization for audit.
// Version 1 remains the worker's empty-document fence until a draft exists.
func reserveHistoryRetry(ctx context.Context, tx *sql.Tx, issueID string, input onlinebulletins.QueueExtractionInput, actor, extractor string) (onlinebulletins.QueuedExtraction, bool, error) {
	var result onlinebulletins.QueuedExtraction
	var replaced bool
	var others int
	err := tx.QueryRowContext(ctx, `SELECT d.id::text,d.version,j.superseded,
 (SELECT count(*) FROM hhc_web.online_bulletin_extraction_job x WHERE x.document_id=d.id AND x.id<>j.id)
 FROM hhc_web.online_bulletin_document d JOIN hhc_web.online_bulletin_extraction_job j ON j.document_id=d.id
 WHERE d.issue_id=$1 AND d.version=$2 AND j.id=$3 AND j.authorizer_id=$4
 AND `+historyRetryCandidateSQL+` FOR UPDATE OF d,j`,
		issueID, input.OnlineVersion, input.HistoryFailedJobID, actor, extractor).Scan(&result.DocumentID, &result.Version, &replaced, &others)
	if errors.Is(err, sql.ErrNoRows) {
		return result, false, bulletins.ErrConflict
	}
	if err != nil {
		return result, false, err
	}
	if replaced && others == 1 {
		err = tx.QueryRowContext(ctx, `SELECT id::text,status,attempts,last_error_code
 FROM hhc_web.online_bulletin_extraction_job WHERE document_id=$1 AND NOT superseded
 AND history_issue_version=$2 AND source_asset_id=$3 AND source_asset_checksum=$4
 AND authorizer_id=$5 AND extractor_version=$6 AND template_version='v1'
 AND status IN ('queued','parsing','failed') AND snapshot_json IS NULL AND result_revision IS NULL
 FOR UPDATE`, result.DocumentID, input.CanonicalVersion, input.SourceAssetID, input.SourceChecksum, actor, extractor).Scan(&result.Job.ID, &result.Job.Status, &result.Job.Attempts, &result.Job.ErrorCode)
		if errors.Is(err, sql.ErrNoRows) {
			err = bulletins.ErrConflict
		}
		return result, true, err
	}
	if replaced || others != 0 {
		return result, false, bulletins.ErrConflict
	}
	err = tx.QueryRowContext(ctx, `UPDATE hhc_web.online_bulletin_extraction_job SET superseded=true WHERE id=$1 AND NOT superseded RETURNING superseded`, input.HistoryFailedJobID).Scan(&replaced)
	if errors.Is(err, sql.ErrNoRows) {
		err = bulletins.ErrConflict
	}
	return result, false, err
}
