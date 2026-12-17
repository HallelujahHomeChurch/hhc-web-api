-- A paired release may survive exactly two PDF-only writes. Neither step
-- creates a publication or an approval. The original plan remains revocable.
CREATE TABLE hhc_web.bulletin_hans_pdf_carry (
 issue_id uuid NOT NULL REFERENCES hhc_web.bulletin_issue(id) ON DELETE CASCADE,
 phase text NOT NULL CHECK (phase IN ('attach','publish')),
 source_version bigint NOT NULL CHECK (source_version>0),
 issue_version bigint NOT NULL,
 prior_version bigint,
 hant_document_id uuid NOT NULL,
 hant_revision bigint NOT NULL,
 hans_document_id uuid NOT NULL,
 hans_revision bigint NOT NULL,
 plan_checksum text NOT NULL,
 source_asset_id text NOT NULL CHECK (source_asset_id<>''),
 pdf_asset_id text NOT NULL CHECK (pdf_asset_id<>'' AND pdf_asset_id<>source_asset_id),
 pdf_sha256 text NOT NULL CHECK (pdf_sha256 ~ '^[a-f0-9]{64}$'),
 pdf_version bigint NOT NULL CHECK (pdf_version>1),
 workflow_id uuid UNIQUE REFERENCES hhc_web.publication_workflow(id),
 actor_id uuid NOT NULL,
 request_id text NOT NULL CHECK (trim(request_id)<>''),
 created_at timestamptz NOT NULL,
 PRIMARY KEY(issue_id,phase),
 UNIQUE(issue_id,issue_version),
 CHECK (hant_document_id<>hans_document_id),
 CHECK ((phase='attach' AND issue_version=source_version+1 AND workflow_id IS NULL AND prior_version IS NULL)
     OR (phase='publish' AND issue_version=source_version+2 AND workflow_id IS NOT NULL
         AND prior_version IS NOT NULL AND prior_version=source_version+1)),
 FOREIGN KEY(issue_id,prior_version) REFERENCES hhc_web.bulletin_hans_pdf_carry(issue_id,issue_version) ON DELETE CASCADE,
 FOREIGN KEY(hant_document_id,hant_revision,plan_checksum)
   REFERENCES hhc_web.bulletin_history_approval(document_id,revision,plan_checksum) ON DELETE CASCADE,
 FOREIGN KEY(hans_document_id,hans_revision,plan_checksum)
   REFERENCES hhc_web.bulletin_history_approval(document_id,revision,plan_checksum) ON DELETE CASCADE
);
CREATE TRIGGER bulletin_hans_pdf_carry_immutable BEFORE UPDATE ON hhc_web.bulletin_hans_pdf_carry
 FOR EACH ROW EXECUTE FUNCTION hhc_web.reject_online_bulletin_history_update();

-- Preserve the original exact-version branch. For a carry, require both
-- languages at their original approved revisions, including both render
-- snapshots. A detached, revoked or superseded pair cannot be rediscovered.
CREATE OR REPLACE VIEW hhc_web.bulletin_history_current WITH (security_invoker=true) AS
WITH approved AS MATERIALIZED (
 SELECT d.id AS document_id,d.published_revision AS revision,d.content_locale,d.issue_id,
        i.version,a.issue_version,a.plan_checksum,v.pdf_asset_id,p.canonical_metadata,
        i.issue_date,i.issue_number
 FROM hhc_web.bulletin_history_approval a
 JOIN hhc_web.online_bulletin_document d ON d.id=a.document_id AND d.published_revision=a.revision
 JOIN hhc_web.bulletin_issue i ON i.id=d.issue_id AND i.issue_number=a.issue_number
 JOIN hhc_web.online_bulletin_publication p ON p.document_id=a.document_id AND p.revision=a.revision
 JOIN hhc_web.online_bulletin_revision r ON r.document_id=a.document_id AND r.revision=a.revision
 JOIN hhc_web.bulletin_version v ON v.issue_id=d.issue_id AND v.series='general' AND v.locale='zh-Hant'
 JOIN hhc_web.bulletin_published_version pdf ON pdf.issue_id=v.issue_id AND pdf.series=v.series AND pdf.locale=v.locale AND pdf.asset_id=v.pdf_asset_id
 WHERE d.series='general' AND d.content_locale IN ('zh-Hant','zh-Hans') AND NOT d.metadata_sync_pending
  AND p.canonical_metadata->>'issueNumber'=i.issue_number::text AND a.revoked_at IS NULL
  AND v.verified_pdf_asset_id=v.pdf_asset_id AND v.pdf_sha256=a.source_checksum
  AND r.source_asset_checksum=a.source_checksum AND v.status='published'
  AND i.status NOT IN ('archived','unpublished')
)
SELECT document_id,revision FROM approved WHERE version=issue_version
UNION
SELECT pair.document_id,pair.revision
FROM hhc_web.bulletin_hans_pdf_carry c
JOIN approved t ON t.issue_id=c.issue_id AND t.version=c.issue_version AND t.issue_version=c.source_version
 AND t.document_id=c.hant_document_id AND t.revision=c.hant_revision AND t.content_locale='zh-Hant'
 AND t.plan_checksum=c.plan_checksum AND t.pdf_asset_id=c.source_asset_id
JOIN approved s ON s.issue_id=c.issue_id AND s.issue_version=c.source_version
 AND s.document_id=c.hans_document_id AND s.revision=c.hans_revision AND s.content_locale='zh-Hans'
 AND s.plan_checksum=c.plan_checksum
JOIN hhc_web.bulletin_version h ON h.issue_id=c.issue_id AND h.series='general' AND h.locale='zh-Hant'
JOIN hhc_web.bulletin_version v ON v.issue_id=c.issue_id AND v.series='general' AND v.locale='zh-Hans'
 AND v.version=c.pdf_version AND v.pdf_asset_id=c.pdf_asset_id AND v.verified_pdf_asset_id=c.pdf_asset_id
 AND v.pdf_sha256=c.pdf_sha256
CROSS JOIN LATERAL (VALUES(t.document_id,t.revision),(s.document_id,s.revision)) pair(document_id,revision)
WHERE t.canonical_metadata=jsonb_build_object('issueNumber',t.issue_number,'date',t.issue_date::text,'title',h.title,'subtitle',h.subtitle)
 AND s.canonical_metadata=jsonb_build_object('issueNumber',s.issue_number,'date',s.issue_date::text,'title',v.title,'subtitle',v.subtitle)
 AND ((c.phase='attach' AND v.status='draft') OR
 (c.phase='publish' AND EXISTS (
  SELECT FROM hhc_web.bulletin_hans_pdf_carry prior
  JOIN hhc_web.publication_workflow w ON w.id=c.workflow_id AND w.resource_id=c.issue_id
   AND w.resource_type='bulletin' AND w.workflow_type='bulletin_publish' AND w.aggregate_version=c.issue_version
   AND w.series='general' AND w.locale='zh-Hans' AND w.asset_id=c.pdf_asset_id
  WHERE prior.issue_id=c.issue_id AND prior.phase='attach' AND prior.issue_version=c.prior_version
   AND prior.plan_checksum=c.plan_checksum AND prior.pdf_asset_id=c.pdf_asset_id AND prior.pdf_sha256=c.pdf_sha256
   AND prior.source_asset_id=c.source_asset_id AND prior.pdf_version=c.pdf_version-1
   AND prior.hant_document_id=c.hant_document_id AND prior.hant_revision=c.hant_revision
   AND prior.hans_document_id=c.hans_document_id AND prior.hans_revision=c.hans_revision
 )));
