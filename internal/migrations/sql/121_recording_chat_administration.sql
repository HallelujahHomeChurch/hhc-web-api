-- Snapshot the current setting only for newly created broadcasts, including
-- broadcasts created by another writer during a rolling release.
CREATE TABLE hhc_web.recording_chat_defaults (
 singleton boolean PRIMARY KEY CHECK (singleton),
 enabled boolean NOT NULL
);
INSERT INTO hhc_web.recording_chat_defaults VALUES (true, true);
CREATE FUNCTION hhc_web.initialize_recording_chat() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 INSERT INTO hhc_web.recording_chat_room(recording_id, paused)
 SELECT NEW.recording_id, NOT enabled FROM hhc_web.recording_chat_defaults WHERE singleton FOR SHARE;
 RETURN NEW;
END
$$;
CREATE TRIGGER initialize_recording_chat AFTER INSERT ON hhc_web.member_recording_broadcast
 FOR EACH ROW EXECUTE FUNCTION hhc_web.initialize_recording_chat();
ALTER TABLE hhc_web.recording_chat_message ADD COLUMN author_kind text NOT NULL DEFAULT 'member'
 CHECK (author_kind IN ('member','official'));
