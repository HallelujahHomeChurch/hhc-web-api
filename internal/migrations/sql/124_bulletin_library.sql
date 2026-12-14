-- Internal projection only. A published revision is not a member entitlement.
-- No copies to refresh, no grants, no timestamp or draft-based visibility.
CREATE VIEW hhc_web.bulletin_current_sentence WITH (security_invoker=true) AS
SELECT d.issue_id, i.issue_number, d.content_locale, d.id AS document_id,
       r.revision, r.source_asset_checksum AS source_checksum,
       c.ord AS component_order, c.value->>'id' AS component_id,
       c.value#>>'{bodySection,kind}' AS section_kind,
       b.ord AS paragraph_order, b.value->>'id' AS block_id,
       s.ord AS sentence_order, s.value->>'id' AS sentence_id,
       s.value->'source' AS source_location,
       (SELECT string_agg(part.value->>'text','' ORDER BY part.ord)
        FROM jsonb_array_elements(s.value->'spans') WITH ORDINALITY part(value,ord)) AS sentence_text
FROM hhc_web.online_bulletin_document d
JOIN hhc_web.bulletin_issue i ON i.id=d.issue_id
JOIN hhc_web.online_bulletin_publication pub ON pub.document_id=d.id AND pub.revision=d.published_revision
JOIN hhc_web.online_bulletin_revision r ON r.document_id=d.id AND r.revision=pub.revision
CROSS JOIN LATERAL jsonb_array_elements(r.document_json->'components') WITH ORDINALITY c(value,ord)
CROSS JOIN LATERAL jsonb_array_elements(c.value#>'{bodySection,blocks}') WITH ORDINALITY b(value,ord)
CROSS JOIN LATERAL jsonb_array_elements(b.value->'sentences') WITH ORDINALITY s(value,ord)
WHERE d.series='general' AND d.content_locale IN ('zh-Hant','zh-Hans')
  AND i.issue_number>=1739 AND NOT d.metadata_sync_pending
  AND c.value->>'type'='bodySection'
  AND c.value#>>'{bodySection,kind}' IN ('sermon','teaching','reflection');
