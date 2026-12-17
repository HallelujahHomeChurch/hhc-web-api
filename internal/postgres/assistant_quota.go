package postgres

import (
	"context"
	"crypto/sha256"
	"fmt"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/staffassistant"
)

// ReserveAssistant charges attempts, including unknown outcomes. The existing
// counters table is shared, never the translation scopes or cooldown records.
func (r *Repository) ReserveAssistant(ctx context.Context, actor string, minuteLimit, dayLimit, monthLimit int) error {
	if actor == "" || minuteLimit <= 0 || dayLimit <= 0 || monthLimit <= 0 {
		return staffassistant.ErrUnavailable
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var now time.Time
	if err = tx.QueryRowContext(ctx, "SELECT CURRENT_TIMESTAMP").Scan(&now); err != nil {
		return err
	}
	now = now.UTC()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	subject := fmt.Sprintf("%x", sha256.Sum256([]byte(actor)))
	for _, limit := range []struct {
		scope  string
		window time.Time
		max    int
	}{
		{"assistant:month", month, monthLimit},
		{"assistant:day:" + subject, now.Truncate(24 * time.Hour), dayLimit},
		{"assistant:minute:" + subject, now.Truncate(time.Minute), minuteLimit},
	} {
		res, err := tx.ExecContext(ctx, `INSERT INTO hhc_web.translation_rate_limit AS counters(scope,window_start,count) VALUES($1,$2,1)
 ON CONFLICT(scope,window_start) DO UPDATE SET count=counters.count+1 WHERE counters.count<$3`, limit.scope, limit.window, limit.max)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return staffassistant.ErrLimit
		}
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM hhc_web.translation_rate_limit WHERE scope LIKE 'assistant:%' AND window_start < $1 AND (scope <> 'assistant:month' OR window_start < $2)`, now.Add(-48*time.Hour), month); err != nil {
		return err
	}
	return tx.Commit()
}
