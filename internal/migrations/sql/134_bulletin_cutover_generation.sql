-- Remember every consumed generation, even after another release succeeds.
CREATE TABLE hhc_web.bulletin_cutover_generation (
  generation text PRIMARY KEY,
  completed_action text CHECK (completed_action IN ('activate','rollback'))
);
INSERT INTO hhc_web.bulletin_cutover_generation(generation,completed_action)
SELECT generation, CASE WHEN paused THEN NULL WHEN last_proof->>'rollbackVerified'='true' THEN 'rollback' ELSE 'activate' END
FROM hhc_web.bulletin_cutover WHERE generation IS NOT NULL;
ALTER TABLE hhc_web.bulletin_cutover ADD COLUMN writer_release text CHECK (writer_release ~ '^[0-9a-f]{40}$');
DO $$
DECLARE role_name text;
BEGIN
  FOR role_name IN SELECT rolname FROM pg_roles WHERE rolname IN ('hhc_web','hhc_web_jobs') LOOP
    EXECUTE format('REVOKE ALL ON hhc_web.bulletin_cutover_generation FROM %I',role_name);
    EXECUTE format('GRANT SELECT (writer_release) ON hhc_web.bulletin_cutover TO %I',role_name);
  END LOOP;
END $$;
