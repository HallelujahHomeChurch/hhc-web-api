-- No existing document is opted in by migration. The reviewed plan binds the
-- exact issue version, language-specific publication and Traditional original.
CREATE TABLE hhc_web.bulletin_history_approval (
 document_id uuid NOT NULL,
 revision bigint NOT NULL,
 issue_number integer NOT NULL CHECK (issue_number BETWEEN 1 AND 1738),
 issue_version bigint NOT NULL CHECK (issue_version > 0),
 source_checksum text NOT NULL CHECK (source_checksum ~ '^[a-f0-9]{64}$'),
 plan_checksum text NOT NULL CHECK (plan_checksum ~ '^[a-f0-9]{64}$'),
 approved_by text NOT NULL CHECK (length(trim(approved_by))>0),
 approved_at timestamptz NOT NULL DEFAULT now(),
 revoked_at timestamptz,
 PRIMARY KEY(document_id,revision,plan_checksum),
 FOREIGN KEY(document_id,revision) REFERENCES hhc_web.online_bulletin_publication(document_id,revision) ON DELETE CASCADE
);

CREATE VIEW hhc_web.bulletin_history_current WITH (security_invoker=true) AS
SELECT DISTINCT d.id AS document_id, d.published_revision AS revision
FROM hhc_web.bulletin_history_approval a
JOIN hhc_web.online_bulletin_document d ON d.id=a.document_id AND d.published_revision=a.revision
JOIN hhc_web.bulletin_issue i ON i.id=d.issue_id AND i.issue_number=a.issue_number AND i.version=a.issue_version
JOIN hhc_web.online_bulletin_publication p ON p.document_id=a.document_id AND p.revision=a.revision
JOIN hhc_web.online_bulletin_revision r ON r.document_id=a.document_id AND r.revision=a.revision
JOIN hhc_web.bulletin_version v ON v.issue_id=d.issue_id AND v.series='general' AND v.locale='zh-Hant'
JOIN hhc_web.bulletin_published_version pdf ON pdf.issue_id=v.issue_id AND pdf.series=v.series AND pdf.locale=v.locale AND pdf.asset_id=v.pdf_asset_id
WHERE d.series='general' AND d.content_locale IN ('zh-Hant','zh-Hans') AND NOT d.metadata_sync_pending
 AND p.canonical_metadata->>'issueNumber'=i.issue_number::text AND a.revoked_at IS NULL
 AND v.verified_pdf_asset_id=v.pdf_asset_id AND v.pdf_sha256=a.source_checksum
 AND r.source_asset_checksum=a.source_checksum AND v.status='published'
 AND i.status NOT IN ('archived','unpublished');
