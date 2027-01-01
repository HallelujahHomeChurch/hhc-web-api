-- This first bridge still speaks the predecessor's exact recognition/update protocols.
CREATE TABLE hhc_web.bulletin_cutover (
  singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
  paused boolean NOT NULL DEFAULT false,
  recognition_protocol text NOT NULL CHECK (recognition_protocol ~ '^[0-9a-f]{64}$'),
  update_protocol text NOT NULL CHECK (update_protocol ~ '^[0-9a-f]{64}$'),
  active_release jsonb,
  pending_release jsonb,
  fallback_release jsonb,
  last_proof jsonb,
  changed_at timestamptz NOT NULL DEFAULT now(),
  CHECK (paused = (pending_release IS NOT NULL)),
  CHECK (paused = (fallback_release IS NOT NULL))
);
INSERT INTO hhc_web.bulletin_cutover(recognition_protocol,update_protocol)
VALUES ('e660843c5b343f9ffdea65f369f14f59c39785a687448644af9e897eedc60787',
        'b662fa61f2ebdf5ecc8e5bd69fd77c5af0a4b118d4ad14e0ff9fe7df272d2cab');

DO $$
DECLARE role_name text;
BEGIN
  FOR role_name IN SELECT rolname FROM pg_roles WHERE rolname IN ('hhc_web','hhc_web_jobs') LOOP
    EXECUTE format('REVOKE INSERT, UPDATE, DELETE ON hhc_web.bulletin_cutover FROM %I',role_name);
    -- SELECT FOR SHARE requires UPDATE privilege on at least one column.
    EXECUTE format('GRANT SELECT, UPDATE (singleton) ON hhc_web.bulletin_cutover TO %I',role_name);
  END LOOP;
END $$;
