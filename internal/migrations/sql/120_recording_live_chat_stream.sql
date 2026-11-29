-- Writers already serialize on the room row until commit. Keep the order
-- independent of the HTTP request timestamp and include existing B1 messages.
CREATE SEQUENCE hhc_web.recording_chat_seq;
ALTER TABLE hhc_web.recording_chat_message ADD COLUMN stream_seq bigint NOT NULL DEFAULT nextval('hhc_web.recording_chat_seq');
WITH ordered AS (
 SELECT id, row_number() OVER (ORDER BY created_at,id) AS seq
 FROM hhc_web.recording_chat_message
)
UPDATE hhc_web.recording_chat_message m SET stream_seq=o.seq FROM ordered o WHERE o.id=m.id;
SELECT setval('hhc_web.recording_chat_seq',COALESCE(max(stream_seq),0)+1,false)
FROM hhc_web.recording_chat_message;
ALTER SEQUENCE hhc_web.recording_chat_seq OWNED BY hhc_web.recording_chat_message.stream_seq;
CREATE UNIQUE INDEX recording_chat_room_sequence ON hhc_web.recording_chat_message(recording_id,stream_seq);
