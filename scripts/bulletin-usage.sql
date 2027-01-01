-- psql -X -v ON_ERROR_STOP=1 -v issue=1754 -f scripts/bulletin-usage.sql
-- CMS receipt estimates at USD 2/7.50 per million tokens, before discounts.
-- Only provider settlement can resolve uncertain calls. No document content.
WITH jobs AS (
 SELECT e.id,e.created_at,e.status,e.result_revision,e.document_id,
        e.recognition_reused_from IS NOT NULL AS snapshot_reuse,
        CASE WHEN e.recheck_of IS NULL THEN 'initial' WHEN e.recheck_mask=0 THEN 'full' ELSE 'local' END AS pass
 FROM hhc_web.online_bulletin_extraction_job e JOIN hhc_web.bulletin_issue i ON i.id=e.issue_id
 WHERE i.issue_number=:'issue'::integer AND e.series='general' AND e.content_locale='zh-Hant'
), calls AS (
 SELECT j.id, CASE WHEN c.checkpoint_json ? 'reusedFrom' THEN 'reuse'
 WHEN c.phase='recognition' THEN 'read'
 WHEN (c.checkpoint_json#>>'{totalUsage,Requests}')::int>2 THEN 'repair' ELSE 'verify' END AS stage,
 c.checkpoint_json AS attempt
 FROM jobs j JOIN hhc_web.online_bulletin_recognition_checkpoint c ON c.job_id=j.id
 UNION ALL
 SELECT j.id, 'review', a FROM jobs j JOIN hhc_web.online_bulletin_update_job u ON u.extraction_job_id=j.id
 CROSS JOIN LATERAL jsonb_array_elements(u.attempt_history_json) a
), usage AS (
 SELECT id,stage, count(*) AS receipts,
 sum((attempt#>>'{usage,Requests}')::int) AS requests,
 sum((attempt#>>'{usage,InputTokens}')::bigint) AS tokens_in,
 sum((attempt#>>'{usage,OutputTokens}')::bigint) AS tokens_out,
 count(*) FILTER(WHERE attempt->>'errorCode' IN ('recognition_attempt_pending','update_attempt_pending','update_attempt_unknown')
 OR (coalesce(attempt->>'errorCode','')<>'' AND coalesce(attempt#>>'{usage,Model}','')='')) AS unresolved
 FROM calls GROUP BY id,stage
)
SELECT j.created_at,j.pass,j.status,j.result_revision,j.snapshot_reuse,
 d.published_revision=j.result_revision AS current_revision,
 u.stage,u.receipts,u.requests,u.tokens_in,u.tokens_out,u.unresolved,
 CASE WHEN u.unresolved=0 AND u.stage<>'reuse' THEN round((u.tokens_in*2+u.tokens_out*7.5)/1000000,6) END AS estimated_usd
FROM jobs j LEFT JOIN usage u ON u.id=j.id
JOIN hhc_web.online_bulletin_document d ON d.id=j.document_id
ORDER BY j.created_at,u.stage;
