package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/assetclient"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/recordings"
)

func (r *RecordingRepository) LifecycleBindings(ctx context.Context) ([]assetclient.RecordingLifecycleBinding, error) {
	// ponytail: one bounded snapshot covers 1000 non-terminal packages; page this
	// owner contract if the active catalogue grows beyond that operational limit.
	rows, err := r.db.QueryContext(ctx, `SELECT id::text,package_id FROM hhc_web.member_recording WHERE deleted_at IS NULL AND package_id IS NOT NULL AND NOT media_terminal ORDER BY id LIMIT 1001`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []assetclient.RecordingLifecycleBinding{}
	for rows.Next() {
		var b assetclient.RecordingLifecycleBinding
		if err := rows.Scan(&b.RecordingID, &b.PackageID); err != nil {
			return nil, err
		}
		items = append(items, b)
	}
	if len(items) > 1000 {
		return nil, recordings.ErrConflict
	}
	return items, rows.Err()
}

func (r *RecordingRepository) ApplyLifecycle(ctx context.Context, v assetclient.RecordingLifecycleSnapshot) error {
	// A repeated primary-state projection must not consume scarce write admission.
	changed, err := r.lifecycleNeedsWrite(ctx, v)
	if err != nil || !changed {
		return err
	}
	tx, finishTx, err := r.beginRecordingTransaction(ctx)
	if err != nil {
		return err
	}
	defer finishTx()
	if err := applyLifecycleTransaction(ctx, tx, v); err != nil {
		return err
	}

	return tx.Commit()
}

func applyLifecycleTransaction(ctx context.Context, tx *sql.Tx, v assetclient.RecordingLifecycleSnapshot) error {
	for _, p := range v.Items {
		terminal := p.State == "expired" || p.State == "failed"
		if p.ReadyAt == nil {
			if terminal {
				if _, err := tx.ExecContext(ctx, `UPDATE hhc_web.member_recording SET media_terminal=true WHERE `+lifecycleTerminalChange, p.RecordingID, p.PackageID, p.RetentionVersion); err != nil {
					return err
				}
			}
			continue
		}
		if p.UploadedAt == nil || p.PermanentRetention != (p.MediaExpiresAt == nil) || p.RetentionRevision < 1 {
			return recordings.ErrConflict
		}
		// Never overwrite a newer revision or a terminal deletion fence. Immutable
		// upload time may replace the old ready-time projection only once.
		_, err := tx.ExecContext(ctx, `UPDATE hhc_web.member_recording SET uploaded_at=$3,ready_at=$4,expires_at=$5,retention_revision=$6,media_terminal=$7,permanent_retention=$8,retention_version=$9,version=version+CASE WHEN retention_version<$9 THEN 1 ELSE 0 END
 WHERE `+lifecycleReadyChange, p.RecordingID, p.PackageID, p.UploadedAt, p.ReadyAt, p.MediaExpiresAt, p.RetentionRevision, terminal, p.PermanentRetention, p.RetentionVersion)
		if err != nil {
			return err
		}
	}
	return nil
}

const lifecycleTerminalChange = `id::text=$1 AND package_id=$2 AND deleted_at IS NULL AND NOT media_terminal AND retention_version<=$3`
const lifecycleReadyChange = `id::text=$1 AND package_id=$2 AND deleted_at IS NULL AND NOT media_terminal AND retention_revision<=$6 AND retention_version<=$9 AND (retention_version<$9 OR permanent_retention=$8) AND (retention_revision=0 OR uploaded_at=$3)
 AND (uploaded_at,ready_at,expires_at,retention_revision,media_terminal,permanent_retention,retention_version) IS DISTINCT FROM ($3::timestamptz,$4::timestamptz,$5::timestamptz,$6::bigint,$7::boolean,$8::boolean,$9::bigint)`

func (r *RecordingRepository) lifecycleNeedsWrite(ctx context.Context, v assetclient.RecordingLifecycleSnapshot) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	for _, p := range v.Items {
		terminal := p.State == "expired" || p.State == "failed"
		where := lifecycleTerminalChange
		args := []any{p.RecordingID, p.PackageID}
		if p.ReadyAt == nil {
			if !terminal {
				continue
			}
			args = append(args, p.RetentionVersion)
		} else {
			if p.UploadedAt == nil || p.PermanentRetention != (p.MediaExpiresAt == nil) || p.RetentionRevision < 1 {
				return false, recordings.ErrConflict
			}
			where = lifecycleReadyChange
			args = append(args, p.UploadedAt, p.ReadyAt, p.MediaExpiresAt, p.RetentionRevision, terminal, p.PermanentRetention, p.RetentionVersion)
		}
		var changed bool
		if err := r.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM hhc_web.member_recording WHERE `+where+`)`, args...).Scan(&changed); err != nil {
			return false, err
		}
		if changed {
			return true, nil
		}
	}
	return false, ctx.Err()
}

// Serialize editing authority and the external compare-and-set with publication,
// deletion, and other edits. Asset's retentionVersion fences delayed requests
// and lets lifecycle reconciliation recover a lost response.
func (r *RecordingRepository) SetPermanentRetention(ctx context.Context, id string, expected int64, permanent bool, actor string, canPublish bool, now time.Time, set recordings.RetentionWriter) (recordings.Recording, error) {
	tx, finish, err := r.beginRecordingTransaction(ctx)
	if err != nil {
		return recordings.Recording{}, err
	}
	defer finish()
	current, err := scanRecording(tx.QueryRowContext(ctx, `SELECT `+recordingColumns+` FROM hhc_web.member_recording WHERE id=$1 AND deleted_at IS NULL FOR UPDATE`, id))
	if err != nil {
		return current, err
	}
	if current.Status == "published" && !canPublish {
		return current, recordings.ErrForbidden
	}
	if current.Version != expected {
		return current, recordings.ErrPrecondition
	}
	if current.MediaTerminal || current.PrimaryAssetVersionID != "" && current.PackageID == "" {
		return current, recordings.ErrConflict
	}
	state, err := set(ctx, id, assetclient.SetRecordingRetentionInput{PermanentRetention: permanent, ExpectedRetentionVersion: current.RetentionVersion, PackageID: current.PackageID, SourceID: current.SourceID})
	if err != nil {
		return current, err
	}
	if current.UploadedAt != nil && (state.RetentionRevision < 1 || !permanent && state.MediaExpiresAt == nil) {
		return current, recordings.ErrConflict
	}
	if _, err = tx.ExecContext(ctx, `UPDATE hhc_web.member_recording SET permanent_retention=$2,retention_version=$3,expires_at=CASE WHEN uploaded_at IS NOT NULL THEN $4::timestamptz END,retention_revision=CASE WHEN uploaded_at IS NULL THEN retention_revision ELSE GREATEST(retention_revision,$5) END,updated_by=$6,updated_at=$7,version=version+1 WHERE id=$1`, id, permanent, state.RetentionVersion, state.MediaExpiresAt, state.RetentionRevision, actor, now); err != nil {
		return current, err
	}
	current, err = readSubjectGet(ctx, tx, id)
	if err != nil {
		return current, err
	}
	return current, tx.Commit()
}

// Project only explicit owner receipts. Expiry, failed processing and absent
// package metadata never imply that the recording's objects were removed.
func (r *RecordingRepository) ApplyRecordingRetentionStates(ctx context.Context, states []assetclient.RecordingRetentionState) (bool, error) {
	raw, err := json.Marshal(states)
	if err != nil {
		return false, err
	}
	result, err := r.db.ExecContext(ctx, `UPDATE hhc_web.member_recording r
 SET media_cleaned=s."mediaCleaned",media_terminal=r.media_terminal OR s."mediaCleaned",
 permanent_retention=CASE WHEN s."mediaCleaned" THEN r.permanent_retention ELSE s."permanentRetention" END,retention_version=s."retentionVersion",
 version=r.version+1
 FROM jsonb_to_recordset($1::jsonb) AS s("recordingId" uuid,"permanentRetention" boolean,"retentionVersion" bigint,"mediaCleaned" boolean)
 WHERE r.id=s."recordingId" AND r.deleted_at IS NULL AND NOT r.media_cleaned AND
 ((s."mediaCleaned" AND r.retention_version<=s."retentionVersion") OR
 (r.uploaded_at IS NULL AND NOT r.media_terminal AND r.retention_version<s."retentionVersion"))`, raw)
	if err != nil {
		return false, err
	}
	changed, err := result.RowsAffected()
	return changed > 0, err
}
