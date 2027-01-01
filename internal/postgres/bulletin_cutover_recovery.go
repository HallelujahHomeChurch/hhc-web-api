package postgres

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// A same-protocol protected reopening can resolve stranded claims only after
// positive execution inventory. Paid work is marked for explicit review, never
// requeued. Preserve the original attempts and all recognition/repair evidence.
func recoverBulletinCutoverClaims(ctx context.Context, tx *sql.Tx, generation string, proof BulletinCutoverProof, now time.Time) error {
	var paid bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM hhc_web.online_bulletin_extraction_job WHERE NOT superseded AND status='parsing')
 OR EXISTS(SELECT FROM hhc_web.online_bulletin_update_job WHERE status='planning')
 OR EXISTS(SELECT FROM hhc_web.online_bulletin_layout_job WHERE status='validating')
 OR EXISTS(SELECT FROM hhc_web.online_bulletin_conversion_job WHERE status='converting')`).Scan(&paid); err != nil {
		return err
	}
	if paid {
		var live bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM hhc_web.online_bulletin_extraction_job WHERE NOT superseded AND status='parsing' AND (lease_until IS NULL OR lease_until>$1))
 OR EXISTS(SELECT FROM hhc_web.online_bulletin_update_job WHERE status='planning' AND (lease_until IS NULL OR lease_until>$1))
 OR EXISTS(SELECT FROM hhc_web.online_bulletin_layout_job WHERE status='validating' AND (lease_until IS NULL OR lease_until>$1))
 OR EXISTS(SELECT FROM hhc_web.online_bulletin_conversion_job WHERE status='converting' AND (lease_until IS NULL OR lease_until>$1))`, now).Scan(&live); err != nil {
			return err
		}
		if live {
			return errors.New("live paid bulletin lease requires original terminal result")
		}
		for _, execution := range proof.Executions {
			if !terminalCutoverExecution(execution.Status) {
				return errors.New("paid claims require terminal extractor executions for recovery")
			}
		}
		for _, work := range []struct{ table, kind, predicate string }{
			{"online_bulletin_extraction_job", "extraction", "NOT superseded AND status='parsing'"},
			{"online_bulletin_update_job", "update", "status='planning'"},
			{"online_bulletin_layout_job", "layout", "status='validating'"},
			{"online_bulletin_conversion_job", "conversion", "status='converting'"},
		} {
			// The gate is locked and the positive inventory proves its previous
			// executors have stopped. The row itself keeps all paid checkpoints.
			if _, err := tx.ExecContext(ctx, `WITH recorded AS (
 INSERT INTO hhc_web.bulletin_cutover_recovery(generation,work_kind,work_id,before_claim,disposition,recorded_at)
 SELECT $1,$2,id,jsonb_build_object('status',status,'attempts',attempts,'leaseToken',lease_token,'leaseUntil',lease_until,'lastErrorCode',last_error_code,'availableAt',available_at),'manual_review',$3
 FROM hhc_web.`+work.table+` WHERE `+work.predicate+` RETURNING work_id)
 UPDATE hhc_web.`+work.table+` j SET status='failed',last_error_code='cutover_interrupted',lease_token=NULL,lease_until=NULL,updated_at=$3 FROM recorded WHERE j.id=recorded.work_id`, generation, work.kind, now); err != nil {
				return err
			}
		}
	}
	// Expired delivery claims for these scoped, fenced operations can retry the
	// same event identity. Neither another attempt nor a model request is issued
	// here. Live outbox claims still prevent reopening.
	_, err := tx.ExecContext(ctx, `WITH recorded AS (
 INSERT INTO hhc_web.bulletin_cutover_recovery(generation,work_kind,work_id,before_claim,disposition,recorded_at)
 SELECT $1,'outbox',id,jsonb_build_object('status',status,'attempts',attempts,'claimedUntil',claimed_until,'lastError',last_error,'nextAttemptAt',next_attempt_at),'same_event_retry',$2
 FROM hhc_web.outbox_event WHERE status='processing' AND event_type<>'bulletin.online.wake' AND claimed_until<=$2 AND `+bulletinCutoverEvent+` RETURNING work_id)
 UPDATE hhc_web.outbox_event e SET status='pending',claimed_until=NULL,updated_at=$2 FROM recorded WHERE e.id=recorded.work_id`, generation, now)
	return err
}
