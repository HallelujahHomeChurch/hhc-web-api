-- A transition's inventory and predecessor snapshot survive runner restarts.
ALTER TABLE hhc_web.bulletin_cutover ADD COLUMN generation text,
 ADD COLUMN capture jsonb,
 ADD COLUMN rollback_started boolean NOT NULL DEFAULT false;
CREATE TABLE hhc_web.bulletin_cutover_recovery (
  generation text NOT NULL,
  work_kind text NOT NULL,
  work_id uuid NOT NULL,
  before_claim jsonb NOT NULL,
  disposition text NOT NULL,
  recorded_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (generation,work_kind,work_id)
);
DO $$
DECLARE role_name text;
BEGIN
  FOR role_name IN SELECT rolname FROM pg_roles WHERE rolname IN ('hhc_web','hhc_web_jobs') LOOP
    EXECUTE format('REVOKE ALL ON hhc_web.bulletin_cutover, hhc_web.bulletin_cutover_recovery FROM %I',role_name);
    EXECUTE format('GRANT SELECT (singleton,paused,recognition_protocol,update_protocol), UPDATE (singleton) ON hhc_web.bulletin_cutover TO %I',role_name);
  END LOOP;
END $$;
