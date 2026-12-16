package postgres

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/bulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
)

// Both queue and completion lock the verified original and require the exact
// confirmed working copy. Historical jobs never carry an automatic release.
const historicalConversionSourceSQL = `WITH original AS (
 SELECT i.id` + historicalSourceSQL + ` AND i.id=$1 FOR UPDATE OF i,v,p
)
 SELECT i.version,d.id::text,d.version,r.revision,r.content_hash,
 v.title,v.subtitle,i.issue_number,i.issue_date::text,
 (EXISTS(SELECT FROM hhc_web.online_bulletin_confirmation cf WHERE cf.document_id=d.id
 AND cf.revision=d.local_revision AND cf.layout_validation_hash=r.layout_validation_hash
 AND cf.canonical_metadata=jsonb_build_object('title',v.title,'subtitle',v.subtitle,'issueNumber',i.issue_number,'date',i.issue_date::text))
 OR EXISTS(SELECT 1` + historyEvidenceSQL + `)) AS approved
 FROM original o JOIN hhc_web.bulletin_issue i ON i.id=o.id
 JOIN hhc_web.bulletin_version v ON v.issue_id=i.id AND v.series='general' AND v.locale='zh-Hant'
 JOIN hhc_web.online_bulletin_document d ON d.issue_id=i.id AND d.series=v.series AND d.content_locale=v.locale
 JOIN hhc_web.online_bulletin_revision r ON r.document_id=d.id AND r.revision=d.local_revision
 WHERE NOT $2::boolean AND d.incoming_revision IS NULL AND d.draft_status='ready'
 AND r.source_asset_checksum=v.pdf_sha256 AND r.layout_validation_hash<>'' FOR UPDATE OF i,v,d`

const historicalConversionOccupiedSQL = `SELECT
 EXISTS(SELECT FROM hhc_web.online_bulletin_conversion_job WHERE document_id=$1)
 OR EXISTS(SELECT FROM hhc_web.online_bulletin_revision WHERE document_id=$1)
 OR EXISTS(SELECT FROM hhc_web.online_bulletin_extraction_job WHERE document_id=$1)
 OR EXISTS(SELECT FROM hhc_web.online_bulletin_layout_job WHERE document_id=$1)`

func (r *Repository) queueHistoricalConversionTx(ctx context.Context, tx *sql.Tx, issueID string, input onlinebulletins.QueueSimplifiedInput, actor string, now time.Time) (onlinebulletins.QueuedExtraction, error) {
	return r.queueConversionFromSourceTx(ctx, tx, issueID, input, actor, now, "", true)
}

// Conversion produces a draft; only a subsequent measured revision can be
// paired. An existing Hans edition owns its own title even if OpenCC differs.
func historicalPairDerivedTx(ctx context.Context, tx *sql.Tx, sourceID, targetID string, sourceRevision, targetRevision int64) error {
	var id string
	err := tx.QueryRowContext(ctx, `SELECT c.id::text
 FROM hhc_web.online_bulletin_conversion_job c
 JOIN hhc_web.bulletin_issue i ON i.id=c.issue_id AND i.issue_number BETWEEN 1 AND 1738
 JOIN hhc_web.online_bulletin_document s ON s.id=c.source_document_id AND s.issue_id=i.id AND s.series='general' AND s.content_locale='zh-Hant'
 JOIN hhc_web.online_bulletin_document t ON t.id=c.document_id AND t.issue_id=i.id AND t.series=s.series AND t.content_locale='zh-Hans'
 JOIN hhc_web.bulletin_version v ON v.issue_id=i.id AND v.series=s.series AND v.locale=s.content_locale
 JOIN hhc_web.bulletin_version w ON w.issue_id=i.id AND w.series=t.series AND w.locale=t.content_locale
 JOIN hhc_web.online_bulletin_revision sr ON sr.document_id=s.id AND sr.revision=s.local_revision
 JOIN hhc_web.online_bulletin_layout_job l ON l.document_id=t.id AND l.source_revision=c.result_revision AND l.status='ready'
 JOIN hhc_web.online_bulletin_revision tr ON tr.document_id=t.id AND tr.revision=l.result_revision
 WHERE s.id=$1 AND t.id=$2 AND c.source_revision=$3 AND s.local_revision=c.source_revision
 AND l.result_revision=$4 AND t.local_revision=l.result_revision AND c.converter_version=$5
 AND c.status='review_ready' AND c.publication_event_id IS NULL AND c.converted_metadata IS NOT NULL
 AND s.incoming_revision IS NULL AND t.incoming_revision IS NULL
 AND c.source_content_hash=sr.content_hash AND sr.source_asset_checksum=v.pdf_sha256
 AND tr.source_asset_checksum=sr.source_asset_checksum
 AND c.source_metadata=jsonb_build_object('title',v.title,'subtitle',v.subtitle,'issueNumber',i.issue_number,'date',i.issue_date::text)
 AND l.canonical_metadata=jsonb_build_object('title',w.title,'subtitle',w.subtitle,'issueNumber',i.issue_number,'date',i.issue_date::text)
 AND l.canonical_metadata=CASE WHEN c.initializes_metadata THEN c.converted_metadata ELSE c.target_metadata END
 AND l.measurement_json->>'layoutValidationHash'=tr.layout_validation_hash AND tr.layout_validation_hash<>''
 AND l.renderer_artifact_sha256=tr.renderer_artifact_sha256
 FOR UPDATE OF i,v,w,s,t,c,l`, sourceID, targetID, sourceRevision, targetRevision, onlinebulletins.SimplifiedConverterVersion).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return bulletins.ErrConflict
	}
	return err
}
