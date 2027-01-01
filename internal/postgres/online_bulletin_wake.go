package postgres

import (
	"context"
	"database/sql"
	"os"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/platform"
)

func enqueueOnlineBulletinWake(ctx context.Context, tx *sql.Tx, jobID string, now time.Time) error {
	id := platform.NewID()
	_, err := tx.ExecContext(ctx, `INSERT INTO hhc_web.outbox_event(id,destination,event_type,aggregate_type,aggregate_id,aggregate_version,payload_json,idempotency_key,status,next_attempt_at,created_at,updated_at) VALUES($1::uuid,'bulletin-extraction-queue','bulletin.online.wake','bulletin_work',$2,1,'{"version":1}',$1::text,'pending',$3,$3,$3)`, id, jobID, now)
	return err
}

// Include delayed retries and live leases: an empty claim must not discard the
// last wake while a crashed execution's database lease is still valid.
func (r *Repository) NextOnlineBulletinWork(ctx context.Context) (time.Time, error) {
	var open bool
	if err := r.db.QueryRowContext(ctx, `SELECT NOT paused AND recognition_protocol=$1 AND update_protocol=$2 AND (writer_release IS NULL OR writer_release=$3) FROM hhc_web.bulletin_cutover WHERE singleton`, onlinebulletins.RecognitionProtocolSHA256(), onlinebulletins.UpdateProtocolSHA256(), os.Getenv("RELEASE")).Scan(&open); err != nil {
		return time.Time{}, err
	}
	if !open {
		// The durable gate, not this backoff, decides when work can resume.
		return time.Now().UTC().Add(time.Minute), nil
	}
	var next sql.NullTime
	query := `SELECT min(ready_at) FROM (
 SELECT CASE WHEN status='queued' THEN available_at ELSE lease_until END AS ready_at FROM hhc_web.online_bulletin_extraction_job WHERE NOT superseded AND status IN ('queued','parsing')
 UNION ALL SELECT CASE WHEN status='queued' THEN available_at ELSE lease_until END FROM hhc_web.online_bulletin_layout_job WHERE status IN ('queued','validating')
 UNION ALL SELECT CASE WHEN status='queued' THEN available_at ELSE lease_until END FROM hhc_web.online_bulletin_conversion_job WHERE status IN ('queued','converting')
 UNION ALL SELECT CASE WHEN status='queued' THEN available_at ELSE lease_until END FROM hhc_web.online_bulletin_update_job WHERE status IN ('queued','planning')
 ) pending`
	args := []any{}
	if r.llmBulletinExtraction {
		query = `SELECT min(ready_at) FROM (` + query + ` UNION ALL SELECT now()` + recognitionReleaseFrom + ` UNION ALL SELECT now()` + independentPDFEligibility + ` UNION ALL SELECT now()` + failedBulletinIntentFrom + `) all_work(ready_at)`
		args = append(args, onlinebulletins.RecognitionExtractorVersion(), onlinebulletins.UpdateProtocolSHA256())
	}
	err := r.db.QueryRowContext(ctx, query, args...).Scan(&next)
	return next.Time, err
}
