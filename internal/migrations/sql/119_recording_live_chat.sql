-- Opt in one broadcast at a time. Existing broadcasts have no room.
CREATE TABLE hhc_web.recording_chat_room (
 recording_id uuid PRIMARY KEY REFERENCES hhc_web.member_recording_broadcast(recording_id) ON DELETE CASCADE,
 paused boolean NOT NULL DEFAULT false
);
CREATE TABLE hhc_web.recording_chat_mute (
 recording_id uuid NOT NULL REFERENCES hhc_web.recording_chat_room ON DELETE CASCADE,
 account_id uuid NOT NULL,
 PRIMARY KEY (account_id, recording_id)
);
CREATE TABLE hhc_web.recording_chat_message (
 id uuid PRIMARY KEY,
 recording_id uuid NOT NULL REFERENCES hhc_web.recording_chat_room ON DELETE CASCADE,
 account_id uuid NOT NULL,
 client_message_id uuid NOT NULL,
 body text NOT NULL CHECK (length(body) BETWEEN 1 AND 200),
 created_at timestamptz NOT NULL,
 UNIQUE (recording_id, account_id, client_message_id)
);
CREATE INDEX recording_chat_sender_time ON hhc_web.recording_chat_message(account_id,recording_id,created_at DESC);
