package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/auditclient"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/bulletinwatermark"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/platform"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/recordings"
)

func (r *RecordingRepository) PostChatMessage(ctx context.Context, id, user string, kind recordings.ChatAuthorKind, in recordings.ChatInput, now time.Time) (recordings.ChatReceipt, bool, error) {
	var receipt recordings.ChatReceipt
	tx, finish, record, err := r.recordingMemberWrite(ctx, id, user)
	if err != nil {
		return receipt, false, err
	}
	defer finish()
	if !record.Broadcast || record.Hidden || record.Expired(now) {
		return receipt, false, recordings.ErrNotFound
	}
	// Hold broadcast visibility and room policy stable through the insert.
	// Fetch only the flags, rather than loading the broadcast command journal.
	var paused, ended bool
	var phase string
	err = tx.QueryRowContext(ctx, `SELECT room.paused, b.payload_json->>'EndedAt' IS NOT NULL,
       b.payload_json->'View'->>'phase'
FROM hhc_web.recording_chat_room room
JOIN hhc_web.member_recording_broadcast b USING (recording_id)
WHERE room.recording_id=$1 AND b.payload_json->'View'->>'announced'='true'
  AND b.payload_json->>'Revoked'='false'
  AND b.payload_json->'View'->>'phase' NOT IN ('cancelled','failed')
FOR SHARE OF b FOR UPDATE OF room`, id).Scan(&paused, &ended, &phase)
	if errors.Is(err, sql.ErrNoRows) {
		return receipt, false, recordings.ErrNotFound
	}
	if err != nil {
		return receipt, false, err
	}
	receipt.ClientMessageID = in.ClientMessageID
	var sameBody bool
	err = tx.QueryRowContext(ctx, `SELECT id,created_at,body=$4 AND author_kind=$5 FROM hhc_web.recording_chat_message WHERE recording_id=$1 AND account_id=$2 AND client_message_id=$3`, id, user, in.ClientMessageID, in.Text, kind).Scan(&receipt.ID, &receipt.CreatedAt, &sameBody)
	if err == nil {
		if !sameBody {
			return receipt, false, recordings.ErrConflict
		}
		return receipt, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return receipt, false, err
	}
	if paused || ended || (phase != "live" && phase != "end_pending") {
		return receipt, false, recordings.ErrChatClosed
	}
	var muted, limited bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM hhc_web.recording_chat_mute WHERE recording_id=$1 AND account_id=$2),
 EXISTS(SELECT FROM hhc_web.recording_chat_message WHERE recording_id=$1 AND account_id=$2 AND created_at>$3)`, id, user, now.Add(-recordings.ChatSendInterval)).Scan(&muted, &limited)
	if err != nil {
		return receipt, false, err
	}
	if muted {
		return receipt, false, recordings.ErrChatMuted
	}
	if limited {
		return receipt, false, recordings.ErrChatRate
	}
	receipt.ID = platform.NewID()
	err = tx.QueryRowContext(ctx, `INSERT INTO hhc_web.recording_chat_message(id,recording_id,account_id,client_message_id,body,created_at,author_kind) VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING created_at`, receipt.ID, id, user, in.ClientMessageID, in.Text, now, kind).Scan(&receipt.CreatedAt)
	if err != nil {
		return receipt, false, err
	}
	if kind == recordings.ChatOfficial {
		if err = chatAudit(ctx, tx, "recording.chat.official_message", "recording", id, user, map[string]any{"messageId": receipt.ID}, now); err != nil {
			return receipt, false, err
		}
	}
	if _, err = tx.ExecContext(ctx, "SELECT pg_notify('recording_live_chat',$1)", id); err != nil {
		return receipt, false, err
	}
	return receipt, true, tx.Commit()
}

func (r *RecordingRepository) ReadChat(ctx context.Context, room, user string, after int64, resume bool, now time.Time) ([]recordings.ChatEvent, error) {
	tx, finish, rec, err := r.recordingMemberWrite(ctx, room, user)
	if err != nil {
		return nil, err
	}
	defer finish()
	if !rec.Broadcast || rec.Hidden || rec.Expired(now) {
		return nil, recordings.ErrNotFound
	}
	var visible bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM hhc_web.recording_chat_room JOIN hhc_web.member_recording_broadcast b USING(recording_id)
 WHERE recording_id=$1 AND NOT paused AND b.payload_json->'View'->>'announced'='true' AND b.payload_json->>'Revoked'='false'
 AND b.payload_json->>'EndedAt' IS NULL AND b.payload_json->'View'->>'phase' IN ('live','end_pending'))`, room).Scan(&visible)
	if err != nil {
		return nil, err
	}
	if !visible {
		return nil, recordings.ErrNotFound
	}
	if resume {
		var exists bool
		err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT FROM hhc_web.recording_chat_message WHERE recording_id=$1 AND stream_seq=$2)", room, after).Scan(&exists)
		if err != nil {
			return nil, err
		}
		if !exists {
			return nil, recordings.ErrConflict
		}
	}
	query := `SELECT stream_seq,id,body,created_at,CASE WHEN author_kind='member' THEN account_id::text ELSE '' END,author_kind FROM hhc_web.recording_chat_message WHERE recording_id=$1 AND stream_seq>$2 ORDER BY stream_seq LIMIT 100`
	if after < 0 {
		query = `SELECT * FROM (SELECT stream_seq,id,body,created_at,CASE WHEN author_kind='member' THEN account_id::text ELSE '' END,author_kind FROM hhc_web.recording_chat_message WHERE recording_id=$1 AND stream_seq>$2 ORDER BY stream_seq DESC LIMIT 100) recent ORDER BY stream_seq`
	}
	rows, err := tx.QueryContext(ctx, query, room, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []recordings.ChatEvent
	for rows.Next() {
		var e recordings.ChatEvent
		if err := rows.Scan(&e.Sequence, &e.ID, &e.Text, &e.CreatedAt, &e.AuthorID, &e.AuthorKind); err != nil {
			return nil, err
		}
		events = append(events, e)
	}
	return events, rows.Err()
}

// The singleton has a stable resource ID in the CMS audit ledger.
const chatDefaultsAuditID = "c96a0fc9-8b20-498d-8699-bafd6ddb271b"

func chatAudit(ctx context.Context, tx *sql.Tx, action, resource, id, user string, details map[string]any, now time.Time) error {
	p, ok := auditclient.ProvenanceFromContext(ctx)
	if !ok || p.ActorType != "user" || p.ActorID != user || !auditclient.ValidActorRequest(user, p.RequestID) {
		return recordings.ErrAuditUnavailable
	}
	details["requestId"] = p.RequestID
	payload, err := json.Marshal(details)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO hhc_web.cms_audit_event(id,action,resource_type,resource_id,actor,payload_json,created_at)
 VALUES($1,$2,$3,$4,$5,$6,$7)`, platform.NewID(), action, resource, id, user, payload, now)
	return err
}

func (r *RecordingRepository) ChatEnabled(ctx context.Context, room string) (bool, error) {
	var enabled bool
	var err error
	if room == "" {
		err = r.db.QueryRowContext(ctx, `SELECT enabled FROM hhc_web.recording_chat_defaults WHERE singleton`).Scan(&enabled)
	} else {
		err = r.db.QueryRowContext(ctx, `SELECT COALESCE(NOT room.paused,false)
 FROM hhc_web.member_recording_broadcast b JOIN hhc_web.member_recording r ON r.id=b.recording_id
 LEFT JOIN hhc_web.recording_chat_room room ON room.recording_id=b.recording_id
 WHERE b.recording_id=$1 AND r.deleted_at IS NULL`, room).Scan(&enabled)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return false, recordings.ErrNotFound
	}
	return enabled, err
}
func (r *RecordingRepository) SetChatEnabled(ctx context.Context, room, user string, enabled bool, now time.Time) error {
	tx, finish, err := r.beginRecordingTransaction(ctx)
	if err != nil {
		return err
	}
	defer finish()
	if err = shareWatermarkSubject(ctx, tx, user); err != nil {
		return err
	}
	restricted, err := watermarkRestricted(ctx, tx, user)
	if err != nil {
		return err
	}
	if restricted {
		return bulletinwatermark.ErrRestricted
	}
	resource, id := "recording", room
	if room == "" {
		resource, id = "recording_chat_defaults", chatDefaultsAuditID
		_, err = tx.ExecContext(ctx, `UPDATE hhc_web.recording_chat_defaults SET enabled=$1 WHERE singleton`, enabled)
	} else {
		var exists bool
		err = tx.QueryRowContext(ctx, `SELECT true FROM hhc_web.member_recording r JOIN hhc_web.member_recording_broadcast b ON r.id=b.recording_id WHERE r.id=$1 AND r.deleted_at IS NULL FOR SHARE OF r,b`, room).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			return recordings.ErrNotFound
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO hhc_web.recording_chat_room(recording_id,paused) VALUES($1,NOT $2::boolean)
  ON CONFLICT(recording_id) DO UPDATE SET paused=EXCLUDED.paused`, room, enabled)
		if err == nil {
			_, err = tx.ExecContext(ctx, "SELECT pg_notify('recording_live_chat',$1)", room)
		}
	}
	if err != nil {
		return err
	}
	if err = chatAudit(ctx, tx, "recording.chat.configure", resource, id, user, map[string]any{"enabled": enabled}, now); err != nil {
		return err
	}
	return tx.Commit()
}
