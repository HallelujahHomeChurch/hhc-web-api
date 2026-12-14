-- Reuse the existing publication and section allowlist for every paragraph.
CREATE OR REPLACE VIEW hhc_web.bulletin_current_sentence WITH (security_invoker=true) AS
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
  AND (i.issue_number>=1739 OR EXISTS(SELECT 1 FROM hhc_web.bulletin_history_current h WHERE h.document_id=d.id))
  AND NOT d.metadata_sync_pending
  AND c.value->>'type'='bodySection'
  AND c.value#>>'{bodySection,kind}' IN ('sermon','teaching','reflection');

CREATE VIEW hhc_web.bulletin_current_paragraph WITH (security_invoker=true) AS
SELECT issue_id, issue_number, content_locale, document_id, revision, source_checksum,
 component_order, component_id, section_kind, paragraph_order, block_id,
 array_agg(sentence_id ORDER BY sentence_order) AS sentence_ids,
 string_agg(sentence_text,'' ORDER BY sentence_order) AS paragraph_text
FROM hhc_web.bulletin_current_sentence
GROUP BY issue_id,issue_number,content_locale,document_id,revision,source_checksum,
 component_order,component_id,section_kind,paragraph_order,block_id;

-- A component is an article only if it owns eligible sentences. Byline blocks
-- remain in the original revision, never inferred from arbitrary paragraph text.
CREATE VIEW hhc_web.bulletin_current_article WITH (security_invoker=true) AS
WITH article AS (
 SELECT issue_id, issue_number, content_locale, document_id, revision, source_checksum,
 component_order, component_id, section_kind, count(*) AS paragraph_count
 FROM hhc_web.bulletin_current_paragraph
 GROUP BY issue_id,issue_number,content_locale,document_id,revision,source_checksum,
 component_order,component_id,section_kind
)
SELECT a.*, i.issue_date, heading.title, heading.subtitle
FROM article a
JOIN hhc_web.bulletin_issue i ON i.id=a.issue_id
JOIN hhc_web.online_bulletin_revision r ON r.document_id=a.document_id AND r.revision=a.revision
CROSS JOIN LATERAL (
 SELECT string_agg(part.value->>'text','' ORDER BY s.ord,part.ord) FILTER (WHERE k.name='title') AS title,
        string_agg(part.value->>'text','' ORDER BY s.ord,part.ord) FILTER (WHERE k.name='subtitle') AS subtitle
 FROM (VALUES ('title'),('subtitle')) k(name)
 CROSS JOIN LATERAL jsonb_array_elements(r.document_json->'components'->(a.component_order::integer-1)->'bodySection'->k.name->'sentences') WITH ORDINALITY s(value,ord)
 CROSS JOIN LATERAL jsonb_array_elements(s.value->'spans') WITH ORDINALITY part(value,ord)
) heading;
