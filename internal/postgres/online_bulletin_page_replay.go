package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
)

// A resumed lease sets p.reused even for this job’s own pages. Only reusedFrom indicates a different job. Replays cannot renew that TTL.
func retainVerifiedPages(ctx context.Context, tx *sql.Tx, job onlinebulletins.ExtractionJob, now time.Time) error {
	if job.ExtractorVersion != onlinebulletins.RecognitionExtractorVersion() || job.RecheckOf != "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO hhc_web.online_bulletin_page_replay(job_id,source_page,result,expires_at)
 SELECT p.job_id,p.source_page,c.checkpoint_json->'result',$2
 FROM hhc_web.online_bulletin_production_page p
 JOIN hhc_web.online_bulletin_recognition_checkpoint c USING(job_id,source_page)
 JOIN hhc_web.online_bulletin_extraction_job j ON j.id=p.job_id
 WHERE p.job_id=$1 AND c.phase='verified' AND c.input_sha256=p.input_sha256
 AND j.history_issue_version IS NULL AND j.snapshot_json#>>'{candidate,recognition,sourceSha256}'=j.source_asset_checksum
 AND NOT (c.checkpoint_json ? 'reusedFrom')
 AND c.checkpoint_json#>>'{result,semanticSha256}'=p.semantic_sha256
 AND encode(sha256(convert_to((c.checkpoint_json->'result')::text,'UTF8')),'hex')=p.result_sha256
 ON CONFLICT DO NOTHING`, job.ID, now.Add(7*24*time.Hour))
	return err
}

// Load no caller-supplied proposals. The runner must still reconstitute the entire
// original input and proof from current pixels, text and semantic continuation.
func (r *Repository) LoadPageReplay(ctx context.Context, job onlinebulletins.ExtractionJob, page int, now time.Time) (*onlinebulletins.PageReplay, error) {
	if page < 1 || page > 40 || now.IsZero() || job.TemplateSnapshot == nil || job.ExtractorVersion != onlinebulletins.RecognitionExtractorVersion() {
		return nil, onlinebulletins.ErrExtractionJob
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err = lockRecognitionCheckpointLease(ctx, tx, job, now); err != nil {
		return nil, err
	}
	var old onlinebulletins.PageReplay
	var result, usage []byte
	err = tx.QueryRowContext(ctx, `SELECT j.id::text,j.source_asset_checksum,p.input_sha256,p.semantic_sha256,p.previous_sha256,p.next_sha256,b.result,c.checkpoint_json->'totalUsage'
 FROM hhc_web.online_bulletin_extraction_job current_job
 JOIN hhc_web.online_bulletin_extraction_job j ON j.document_id=current_job.document_id AND j.id<>current_job.id
 JOIN hhc_web.online_bulletin_page_replay b ON b.job_id=j.id
 JOIN hhc_web.online_bulletin_production_page p USING(job_id,source_page)
 JOIN hhc_web.online_bulletin_recognition_checkpoint c USING(job_id,source_page)
 WHERE current_job.id=$1 AND current_job.history_issue_version IS NULL AND current_job.extractor_version=$3
 AND j.template_snapshot_json=current_job.template_snapshot_json AND j.template_snapshot_json=$4::jsonb
 AND j.status='review_ready' AND j.extractor_version=$3 AND j.recheck_of IS NULL AND j.history_issue_version IS NULL
 AND b.source_page=$2 AND b.expires_at>$5 AND c.phase='verified' AND c.input_sha256=p.input_sha256
 AND c.protocol_sha256=$6 AND c.deployment=$7 AND c.model_version=$8
 AND c.checkpoint_json->'canonical'=$9::jsonb AND j.snapshot_json->'canonicalMetadata'=$9::jsonb
 AND j.snapshot_json#>>'{candidate,recognition,protocolSha256}'=$6
 AND j.snapshot_json#>>'{candidate,recognition,sourceSha256}'=j.source_asset_checksum
 AND j.snapshot_json#>'{candidate,recognition,pages}'->($2::int-1)->>'semanticSha256'=p.semantic_sha256
 AND j.snapshot_json#>'{candidate,recognition,pages}'->($2::int-1)->>'inputSha256'=p.input_sha256
 AND encode(sha256(convert_to(b.result::text,'UTF8')),'hex')=p.result_sha256
 AND ((current_job.recheck_of IS NULL AND NOT EXISTS(SELECT FROM hhc_web.online_bulletin_update_job u WHERE u.extraction_job_id=j.id AND u.status='failed'))
 OR (current_job.recheck_of IS NOT NULL AND current_job.recheck_mask<>0 AND (current_job.recheck_mask & (1::bigint<<($2::int-1)))=0
 AND j.source_asset_checksum=current_job.source_asset_checksum AND EXISTS(SELECT FROM hhc_web.online_bulletin_update_job u WHERE u.id=current_job.recheck_of AND u.extraction_job_id=j.id)))
 ORDER BY j.created_at DESC,j.id DESC LIMIT 1`, job.ID, page, job.ExtractorVersion, mustJSON(job.TemplateSnapshot), now, onlinebulletins.RecognitionProtocolSHA256(), onlinebulletins.RecognitionDeployment, onlinebulletins.RecognitionModelVersion, mustJSON(job.Canonical.Metadata)).Scan(&old.JobID, &old.SourceSHA256, &old.Proof.InputSHA256, &old.Proof.SemanticSHA256, &old.Proof.PreviousSHA256, &old.Proof.NextSHA256, &result, &usage)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, tx.Commit()
	}
	if err != nil {
		return nil, err
	}
	if json.Unmarshal(result, &old.Result) != nil || json.Unmarshal(usage, &old.Usage) != nil {
		return nil, onlinebulletins.ErrRecognition
	}
	return &old, tx.Commit()
}
