-- A previously confirmed Local may gain source findings recovered by the
-- compatibility bridge. Keep the original acceptance and append the human's
-- complete, current acceptance to the same immutable measured revision.
CREATE TABLE hhc_web.online_bulletin_confirmation_supplement (
  document_id uuid NOT NULL,
  revision bigint NOT NULL,
  accepted_issues jsonb NOT NULL CHECK (jsonb_typeof(accepted_issues)='array' AND jsonb_array_length(accepted_issues)<=4096),
  created_by text NOT NULL,
  created_at timestamptz NOT NULL,
  PRIMARY KEY(document_id,revision),
  FOREIGN KEY(document_id,revision) REFERENCES hhc_web.online_bulletin_confirmation(document_id,revision) ON DELETE CASCADE
);
CREATE TRIGGER online_bulletin_confirmation_supplement_immutable BEFORE UPDATE ON hhc_web.online_bulletin_confirmation_supplement
 FOR EACH ROW EXECUTE FUNCTION hhc_web.reject_online_bulletin_history_update();
CREATE VIEW hhc_web.online_bulletin_effective_confirmation WITH (security_invoker=true) AS
 SELECT c.document_id,c.revision,c.canonical_metadata,c.layout_validation_hash,c.page_count,
 COALESCE(s.accepted_issues,c.accepted_issues) AS accepted_issues,
 COALESCE(s.created_by,c.created_by) AS created_by,COALESCE(s.created_at,c.created_at) AS created_at
 FROM hhc_web.online_bulletin_confirmation c LEFT JOIN hhc_web.online_bulletin_confirmation_supplement s USING(document_id,revision);
