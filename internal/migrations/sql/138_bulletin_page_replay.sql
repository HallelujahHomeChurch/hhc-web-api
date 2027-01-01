-- Bit zero is page one. A recheck with zero mask is the terminal full pass.
ALTER TABLE hhc_web.online_bulletin_extraction_job
 ADD COLUMN recheck_mask bigint NOT NULL DEFAULT 0
 CHECK (recheck_mask BETWEEN 0 AND 1099511627775 AND (recheck_mask=0 OR recheck_of IS NOT NULL));

-- Private, verified structural results only. No source raster, prompts or provider envelopes.
CREATE TABLE hhc_web.online_bulletin_page_replay (
 job_id uuid NOT NULL,
 source_page integer NOT NULL,
 result jsonb NOT NULL CHECK(jsonb_typeof(result)='object'),
 expires_at timestamptz NOT NULL,
 PRIMARY KEY(job_id,source_page),
 FOREIGN KEY(job_id,source_page) REFERENCES hhc_web.online_bulletin_production_page(job_id,source_page) ON DELETE CASCADE
);
CREATE INDEX online_bulletin_page_replay_expiry ON hhc_web.online_bulletin_page_replay(expires_at);
