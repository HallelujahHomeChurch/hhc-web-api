package postgres

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/platform"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/recordings"
)

func (r *RecordingRepository) PostChatMessage(ctx context.Context, id, user string, in recordings.ChatInput, now time.Time) (recordings.ChatReceipt, bool, error) {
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
	err = tx.QueryRowContext(ctx, `SELECT id,created_at,body=$4 FROM hhc_web.recording_chat_message WHERE recording_id=$1 AND account_id=$2 AND client_message_id=$3`, id, user, in.ClientMessageID, in.Text).Scan(&receipt.ID, &receipt.CreatedAt, &sameBody)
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
	err = tx.QueryRowContext(ctx, `INSERT INTO hhc_web.recording_chat_message(id,recording_id,account_id,client_message_id,body,created_at) VALUES($1,$2,$3,$4,$5,$6) RETURNING created_at`, receipt.ID, id, user, in.ClientMessageID, in.Text, now).Scan(&receipt.CreatedAt)
	if err != nil {
		return receipt, false, err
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
 WHERE recording_id=$1 AND b.payload_json->'View'->>'announced'='true' AND b.payload_json->>'Revoked'='false'
 AND b.payload_json->'View'->>'phase' IN ('live','end_pending'))`, room).Scan(&visible)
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
	query := `SELECT stream_seq,id,body,created_at,account_id FROM hhc_web.recording_chat_message WHERE recording_id=$1 AND stream_seq>$2 ORDER BY stream_seq LIMIT 100`
	if after < 0 {
		query = `SELECT * FROM (SELECT stream_seq,id,body,created_at,account_id FROM hhc_web.recording_chat_message WHERE recording_id=$1 AND stream_seq>$2 ORDER BY stream_seq DESC LIMIT 100) recent ORDER BY stream_seq`
	}
	rows, err := tx.QueryContext(ctx, query, room, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []recordings.ChatEvent
	for rows.Next() {
		var e recordings.ChatEvent
		if err := rows.Scan(&e.Sequence, &e.ID, &e.Text, &e.CreatedAt, &e.AuthorID); err != nil {
			return nil, err
		}
		events = append(events, e)
	}
	return events, rows.Err()
}
