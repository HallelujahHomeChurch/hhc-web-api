package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/platform"
)

var recognitionCheckpointHash = regexp.MustCompile(`^[0-9a-f]{64}$`)

func validRecognitionCheckpoint(checkpoint onlinebulletins.RecognitionCheckpoint) bool {
	return checkpoint.Page >= 1 && checkpoint.Page <= 40 && (checkpoint.Phase == "recognition" || checkpoint.Phase == "verification" || checkpoint.Phase == "verified") && recognitionCheckpointHash.MatchString(checkpoint.InputSHA256) && checkpoint.ProtocolSHA256 == onlinebulletins.RecognitionProtocolSHA256() && checkpoint.Deployment == onlinebulletins.RecognitionDeployment && checkpoint.ModelVersion == onlinebulletins.RecognitionModelVersion && (checkpoint.ErrorCode == "" || extractionErrorCode.MatchString(checkpoint.ErrorCode)) && checkpoint.Usage.InputTokens >= 0 && checkpoint.Usage.OutputTokens >= 0 && checkpoint.Usage.ReasoningTokens >= 0 && checkpoint.Usage.ReasoningTokens <= checkpoint.Usage.OutputTokens
}

func lockRecognitionCheckpointLease(ctx context.Context, tx *sql.Tx, job onlinebulletins.ExtractionJob, now time.Time) error {
	var id string
	err := tx.QueryRowContext(ctx, `SELECT j.id::text FROM hhc_web.online_bulletin_extraction_job j
 JOIN hhc_web.bulletin_version v ON v.issue_id=j.issue_id AND v.series=j.series AND v.locale=j.content_locale
 JOIN hhc_web.bulletin_issue i ON i.id=j.issue_id
 WHERE j.id=$1 AND j.lease_token=$2 AND j.lease_until>$3 AND j.status='parsing' AND NOT j.superseded
 AND j.source_asset_id=$4 AND j.source_asset_checksum=$5 AND v.pdf_asset_id=j.source_asset_id AND v.pdf_sha256=j.source_asset_checksum
 AND jsonb_build_object('title',v.title,'subtitle',v.subtitle,'issueNumber',i.issue_number,'date',i.issue_date::text)=$6::jsonb AND COALESCE(j.recheck_of::text,'')=$7 AND j.recheck_mask=$8 FOR UPDATE OF j`, job.ID, job.LeaseToken, now, job.SourceAssetID, job.SourceAssetChecksum, mustJSON(job.Canonical.Metadata), job.RecheckOf, job.RecheckMask).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return onlinebulletins.ErrExtractionLease
	}
	return err
}

func (r *Repository) LoadRecognitionCheckpoint(ctx context.Context, job onlinebulletins.ExtractionJob, key onlinebulletins.RecognitionCheckpoint, now time.Time) (*onlinebulletins.RecognitionCheckpoint, error) {
	if !validRecognitionCheckpoint(key) || now.IsZero() {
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
	var raw []byte
	err = tx.QueryRowContext(ctx, `SELECT checkpoint_json FROM hhc_web.online_bulletin_recognition_checkpoint WHERE job_id=$1 AND source_page=$2 ORDER BY (COALESCE(checkpoint_json->>'errorCode','')=$3) DESC,(phase='verified') DESC,created_at DESC,id DESC LIMIT 1`, job.ID, key.Page, onlinebulletins.RecognitionAttemptPending).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, tx.Commit()
	}
	if err != nil {
		return nil, err
	}
	var saved onlinebulletins.RecognitionCheckpoint
	if json.Unmarshal(raw, &saved) != nil || saved.Page != key.Page || saved.InputSHA256 != key.InputSHA256 || saved.ProtocolSHA256 != key.ProtocolSHA256 || saved.Deployment != key.Deployment || saved.ModelVersion != key.ModelVersion || saved.Canonical != job.Canonical.Metadata || (saved.Phase == "verified" && !recognitionCheckpointHash.MatchString(saved.Result.SemanticSHA256)) || !validRecognitionCheckpoint(saved) {
		return nil, onlinebulletins.ErrExtractionJob
	}
	if saved.ErrorCode == "extraction_timeout" {
		// Ambiguous paid attempts cannot be replayed, but retain their timeout class.
		return nil, context.DeadlineExceeded
	}
	if saved.ErrorCode != "" || saved.Phase == "verification" || saved.Phase == "verified" && !saved.TotalUsage.ValidVerified() {
		return nil, onlinebulletins.ErrRecognition
	}
	if saved.Phase == "recognition" {
		// Only a lone, successful first read is safe to resume. A later
		// unverified attempt may represent a disagreement, a failed repair or
		// an ambiguous charge. Do not overwrite it by starting a new pass.
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM hhc_web.online_bulletin_recognition_checkpoint WHERE job_id=$1 AND source_page=$2`, job.ID, key.Page).Scan(&count); err != nil {
			return nil, err
		}
		if count != 1 {
			return nil, onlinebulletins.ErrRecognition
		}
	}
	return &saved, tx.Commit()
}

func (r *Repository) SaveRecognitionCheckpoint(ctx context.Context, job onlinebulletins.ExtractionJob, checkpoint onlinebulletins.RecognitionCheckpoint, now time.Time) error {
	if checkpoint.Canonical != job.Canonical.Metadata || !validRecognitionCheckpoint(checkpoint) || now.IsZero() || checkpoint.Phase == "verified" && (checkpoint.ErrorCode != "" || !checkpoint.TotalUsage.ValidVerified() || !recognitionCheckpointHash.MatchString(checkpoint.Result.SemanticSHA256) || checkpoint.Result.Page != checkpoint.Page || len(checkpoint.Result.UnassignedIDs) != 0) {
		return onlinebulletins.ErrExtractionJob
	}
	raw, err := json.Marshal(checkpoint)
	if err != nil || len(raw) > 4<<20 {
		return onlinebulletins.ErrExtractionJob
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = lockRecognitionCheckpointLease(ctx, tx, job, now); err != nil {
		return err
	}
	// Reserve under the same job lease before calling the provider. Unknown
	// acceptance is durable and cannot be mistaken for an unsent request.
	if checkpoint.ErrorCode == onlinebulletins.RecognitionAttemptPending {
		if checkpoint.Usage != (onlinebulletins.RecognitionUsage{}) || checkpoint.Result.Page != 0 || checkpoint.Phase == "recognition" && checkpoint.TotalUsage.Requests != 0 || checkpoint.Phase != "recognition" && (checkpoint.TotalUsage.Requests < 1 || checkpoint.TotalUsage.Requests > 3) {
			return onlinebulletins.ErrExtractionJob
		}
		var count int
		var blocked bool
		if err := tx.QueryRowContext(ctx, `SELECT count(*),COALESCE(bool_or(phase='verified' OR checkpoint_json->>'errorCode'=$3 OR input_sha256<>$4 OR protocol_sha256<>$5 OR deployment<>$6 OR model_version<>$7),false) FROM hhc_web.online_bulletin_recognition_checkpoint WHERE job_id=$1 AND source_page=$2`, job.ID, checkpoint.Page, onlinebulletins.RecognitionAttemptPending, checkpoint.InputSHA256, checkpoint.ProtocolSHA256, checkpoint.Deployment, checkpoint.ModelVersion).Scan(&count, &blocked); err != nil {
			return err
		}
		if blocked || count != checkpoint.TotalUsage.Requests {
			return onlinebulletins.ErrRecognition
		}
	} else {
		var pendingID string
		var pendingRaw []byte
		err := tx.QueryRowContext(ctx, `SELECT id::text,checkpoint_json FROM hhc_web.online_bulletin_recognition_checkpoint WHERE job_id=$1 AND source_page=$2 AND checkpoint_json->>'errorCode'=$3`, job.ID, checkpoint.Page, onlinebulletins.RecognitionAttemptPending).Scan(&pendingID, &pendingRaw)
		if err == nil {
			var pending onlinebulletins.RecognitionCheckpoint
			if json.Unmarshal(pendingRaw, &pending) != nil || pending.Canonical != checkpoint.Canonical || pending.InputSHA256 != checkpoint.InputSHA256 || pending.ProtocolSHA256 != checkpoint.ProtocolSHA256 || pending.Deployment != checkpoint.Deployment || pending.ModelVersion != checkpoint.ModelVersion || (pending.Phase == "recognition") != (checkpoint.Phase == "recognition") || checkpoint.Usage.Requests < 0 || checkpoint.Usage.Requests > 1 || pending.TotalUsage.Requests+checkpoint.Usage.Requests != checkpoint.TotalUsage.Requests {
				return onlinebulletins.ErrExtractionJob
			}
			// This is the only mutable attempt state. Confirmed receipts retain the existing immutability rule.
			if _, err := tx.ExecContext(ctx, `UPDATE hhc_web.online_bulletin_recognition_checkpoint SET phase=$2,checkpoint_json=$3 WHERE id=$1`, pendingID, checkpoint.Phase, raw); err != nil {
				return err
			}
			return tx.Commit()
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO hhc_web.online_bulletin_recognition_checkpoint(id,job_id,source_page,phase,input_sha256,protocol_sha256,deployment,model_version,checkpoint_json,created_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) ON CONFLICT(job_id,source_page) WHERE phase='verified' DO NOTHING`, platform.NewID(), job.ID, checkpoint.Page, checkpoint.Phase, checkpoint.InputSHA256, checkpoint.ProtocolSHA256, checkpoint.Deployment, checkpoint.ModelVersion, raw, now)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		var same bool
		if err = tx.QueryRowContext(ctx, `SELECT checkpoint_json=$3::jsonb FROM hhc_web.online_bulletin_recognition_checkpoint WHERE job_id=$1 AND source_page=$2 AND phase='verified'`, job.ID, checkpoint.Page, raw).Scan(&same); err != nil {
			return err
		}
		if !same {
			return onlinebulletins.ErrExtractionJob
		}
	}
	return tx.Commit()
}

// Copy only a contiguous verified prefix. The runner rechecks input hashes,
// continuation and semantic receipts before skipping inference.
func copyVerifiedRecognitionPrefix(ctx context.Context, tx *sql.Tx, oldJob, newJob string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO hhc_web.online_bulletin_recognition_checkpoint
		(id,job_id,source_page,phase,input_sha256,protocol_sha256,deployment,model_version,checkpoint_json,created_at)
		SELECT gen_random_uuid(),$2,source_page,phase,input_sha256,protocol_sha256,deployment,model_version,checkpoint_json || jsonb_build_object('reusedFrom',$1::uuid::text),created_at
		FROM (SELECT c.*,row_number() OVER (ORDER BY source_page) AS ordinal
		      FROM hhc_web.online_bulletin_recognition_checkpoint c
		      JOIN hhc_web.online_bulletin_extraction_job old ON old.id=c.job_id
		      JOIN hhc_web.online_bulletin_extraction_job fresh ON fresh.id=$2
		      WHERE c.job_id=$1 AND c.phase='verified' AND c.protocol_sha256=$3 AND c.deployment=$4 AND c.model_version=$5
		      AND old.extractor_version=$6 AND fresh.extractor_version=$6
		      AND old.document_id=fresh.document_id AND old.source_asset_id=fresh.source_asset_id AND old.source_asset_checksum=fresh.source_asset_checksum
		      AND old.requested_metadata=fresh.requested_metadata AND c.checkpoint_json->'canonical'=fresh.requested_metadata
		      AND old.template_snapshot_json=fresh.template_snapshot_json AND COALESCE(old.learning_rules_json,'[]'::jsonb)=COALESCE(fresh.learning_rules_json,'[]'::jsonb)
		      AND c.checkpoint_json ? 'result' AND COALESCE(c.checkpoint_json->>'errorCode','')=''
		      AND c.checkpoint_json#>>'{totalUsage,Requests}' IN ('2','4')) prefix
		WHERE source_page=ordinal`, oldJob, newJob, onlinebulletins.RecognitionProtocolSHA256(),
		onlinebulletins.RecognitionDeployment, onlinebulletins.RecognitionModelVersion, onlinebulletins.RecognitionExtractorVersion())
	return err
}
