-- Expand the two original receipt checks in one statement. Existing writers
-- still insert revision 1/version 2 and omit extractor_draft. The document PK,
-- revision and job FKs, unique layout receipt and provenance checks stay intact.
ALTER TABLE hhc_web.bulletin_history_import
 ADD COLUMN extractor_draft jsonb,
 DROP CONSTRAINT bulletin_history_import_revision_check,
 DROP CONSTRAINT bulletin_history_import_document_version_check,
 ADD CONSTRAINT bulletin_history_import_origin_check CHECK (
  CASE WHEN extractor_draft IS NULL THEN revision = 1 AND document_version = 2
  ELSE (
   failed_job_id IS NULL AND revision >= 3 AND document_version >= 3
   AND document_id <> '00000000-0000-0000-0000-000000000000'::uuid
   AND extractor_draft->>'version' ~ '^[1-9][0-9]*$'
   AND extractor_draft->>'baseRevision' = '1'
   AND extractor_draft->>'localRevision' ~ '^[1-9][0-9]*$'
   AND extractor_draft = jsonb_build_object(
    'documentId', document_id::text,
    'version', document_version::numeric - 1,
    'baseRevision', 1,
    'localRevision', revision::numeric - 1,
    'extractionJobId', extractor_draft->>'extractionJobId',
    'layoutJobId', extractor_draft->>'layoutJobId')
   AND extractor_draft->>'extractionJobId' ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'
   AND extractor_draft->>'layoutJobId' ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'
   AND extractor_draft->>'extractionJobId' NOT IN (document_id::text, '00000000-0000-0000-0000-000000000000')
   AND extractor_draft->>'layoutJobId' NOT IN (document_id::text, layout_job_id::text, '00000000-0000-0000-0000-000000000000', extractor_draft->>'extractionJobId')
  ) IS TRUE END
 );
