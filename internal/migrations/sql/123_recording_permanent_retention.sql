-- Asset remains the authority for retention and completed byte cleanup.
ALTER TABLE hhc_web.member_recording
  ADD COLUMN permanent_retention boolean NOT NULL DEFAULT false,
  ADD COLUMN retention_version bigint NOT NULL DEFAULT 0 CHECK(retention_version >= 0),
  ADD COLUMN media_cleaned boolean NOT NULL DEFAULT false,
  DROP CONSTRAINT member_recording_completion_check,
  ADD CONSTRAINT member_recording_completion_check CHECK (
    (uploaded_at IS NULL AND expires_at IS NULL AND status='draft') OR
    (uploaded_at IS NOT NULL AND (expires_at IS NOT NULL OR permanent_retention))
  );
