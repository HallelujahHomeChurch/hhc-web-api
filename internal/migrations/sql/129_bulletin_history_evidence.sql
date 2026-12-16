-- Delegated checks never create or impersonate an editor confirmation.
CREATE TABLE hhc_web.bulletin_history_evidence (
 document_id uuid NOT NULL,
 revision bigint NOT NULL,
 content_locale text NOT NULL CHECK (content_locale IN ('zh-Hant','zh-Hans')),
 review_mode text NOT NULL CHECK (review_mode='delegated_automated_review'),
 operator_id uuid NOT NULL,
 audit_event_id uuid NOT NULL UNIQUE,
 reviewed_at timestamptz NOT NULL,
 source_document_id uuid NOT NULL REFERENCES hhc_web.bulletin_history_import(document_id),
 source_revision bigint NOT NULL,
 source_asset_id text NOT NULL CHECK (source_asset_id ~ '^[0-9a-f]{32}$'),
 source_checksum text NOT NULL CHECK (source_checksum ~ '^[0-9a-f]{64}$'),
 import_checksum text NOT NULL CHECK (import_checksum ~ '^[0-9a-f]{64}$'),
 provenance_checksum text NOT NULL CHECK (provenance_checksum ~ '^[0-9a-f]{64}$'),
 issue_version bigint NOT NULL CHECK (issue_version>0),
 canonical_metadata jsonb NOT NULL CHECK (jsonb_typeof(canonical_metadata)='object'),
 layout_job_id uuid NOT NULL UNIQUE REFERENCES hhc_web.online_bulletin_layout_job(id),
 content_hash text NOT NULL CHECK (content_hash ~ '^[0-9a-f]{64}$'),
 layout_validation_hash text NOT NULL CHECK (layout_validation_hash ~ '^[0-9a-f]{64}$'),
 page_count integer NOT NULL CHECK (page_count BETWEEN 1 AND 80),
 review_digest text NOT NULL CHECK (review_digest ~ '^[0-9a-f]{64}$'),
 plan_checksum text NOT NULL CHECK (plan_checksum ~ '^[0-9a-f]{64}$'),
 PRIMARY KEY(document_id,revision),
 FOREIGN KEY(document_id,revision) REFERENCES hhc_web.online_bulletin_revision(document_id,revision),
 FOREIGN KEY(source_document_id,source_revision) REFERENCES hhc_web.online_bulletin_revision(document_id,revision)
);
CREATE TRIGGER bulletin_history_evidence_immutable BEFORE UPDATE ON hhc_web.bulletin_history_evidence
 FOR EACH ROW EXECUTE FUNCTION hhc_web.reject_online_bulletin_history_update();
