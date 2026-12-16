-- One private import per document. Retain source mappings without duplicating
-- the article, account credentials or a client-supplied layout.
CREATE TABLE hhc_web.bulletin_history_import (
 document_id uuid PRIMARY KEY,
 revision bigint NOT NULL CHECK (revision=1),
 document_version bigint NOT NULL CHECK (document_version=2),
 issue_version bigint NOT NULL CHECK (issue_version>0),
 plan_checksum text NOT NULL CHECK (plan_checksum ~ '^[0-9a-f]{64}$'),
 source_asset_id text NOT NULL CHECK (source_asset_id ~ '^[0-9a-f]{32}$'),
 failed_job_id uuid REFERENCES hhc_web.online_bulletin_extraction_job(id),
 layout_job_id uuid NOT NULL UNIQUE REFERENCES hhc_web.online_bulletin_layout_job(id),
 provenance jsonb NOT NULL CHECK (jsonb_typeof(provenance)='array' AND jsonb_array_length(provenance)>0),
 FOREIGN KEY (document_id,revision) REFERENCES hhc_web.online_bulletin_revision(document_id,revision)
);
