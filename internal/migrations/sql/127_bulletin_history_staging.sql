-- Only explicit archive staging pins an issue revision across the worker lease.
ALTER TABLE hhc_web.online_bulletin_extraction_job
 ADD COLUMN history_issue_version bigint,
 ADD CONSTRAINT history_extraction_is_private CHECK (
   history_issue_version IS NULL OR
   (history_issue_version>0 AND series='general' AND content_locale='zh-Hant'
    AND NOT auto_publish AND publication_intent_id IS NULL AND publication_intent_epoch IS NULL
    AND authorizer_id IS NOT NULL AND authorizer_request_id IS NOT NULL AND requested_metadata IS NOT NULL)
 );
