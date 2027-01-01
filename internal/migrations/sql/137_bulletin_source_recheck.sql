-- One independent fresh extraction per rejected update. Retain its original evidence.
ALTER TABLE hhc_web.online_bulletin_extraction_job
  ADD COLUMN recheck_of uuid REFERENCES hhc_web.online_bulletin_update_job(id) ON DELETE CASCADE;
CREATE UNIQUE INDEX online_bulletin_single_recheck ON hhc_web.online_bulletin_extraction_job(recheck_of)
  WHERE recheck_of IS NOT NULL;
