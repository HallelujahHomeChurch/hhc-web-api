package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/auditclient"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/bulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
)

// The canonical version can advance when a missing Hans edition is created.
// Compare the frozen metadata, original and revision again on every use.
const historyEvidenceSQL = ` FROM hhc_web.bulletin_history_evidence e
 JOIN hhc_web.bulletin_history_import h ON h.document_id=e.source_document_id
 JOIN hhc_web.online_bulletin_document s ON s.id=h.document_id AND s.local_revision=e.source_revision
 JOIN hhc_web.bulletin_version original ON original.issue_id=s.issue_id AND original.series='general' AND original.locale='zh-Hant'
 JOIN hhc_web.online_bulletin_layout_job j ON j.id=e.layout_job_id AND j.document_id=e.document_id AND j.result_revision=e.revision
 WHERE e.document_id=d.id AND e.revision=d.local_revision AND e.content_locale=d.content_locale
 AND s.issue_id=d.issue_id AND s.series='general' AND s.content_locale='zh-Hant'
 AND i.issue_number BETWEEN 1 AND 1738 AND h.plan_checksum=e.import_checksum
 AND h.source_asset_id=e.source_asset_id AND original.pdf_asset_id=e.source_asset_id AND original.pdf_sha256=e.source_checksum
 AND encode(sha256(convert_to(h.provenance::text,'UTF8')),'hex')=e.provenance_checksum
 AND e.source_checksum=r.source_asset_checksum AND r.review_issues='[]'::jsonb
 AND e.layout_validation_hash=r.layout_validation_hash AND e.content_hash=r.content_hash
 AND j.status='ready' AND j.renderer_artifact_sha256=r.renderer_artifact_sha256
 AND j.measurement_json->>'layoutValidationHash'=e.layout_validation_hash
 AND j.canonical_metadata=e.canonical_metadata
 AND e.canonical_metadata=jsonb_build_object('title',v.title,'subtitle',v.subtitle,'issueNumber',i.issue_number,'date',i.issue_date::text)
 AND e.page_count=jsonb_array_length(r.document_json->'pages')`

type historyReviewBinding struct {
	ImportChecksum, ProvenanceChecksum, LayoutID string
	Metadata                                     onlinebulletins.CanonicalMetadata
}

func (r *Repository) checkHistoryReview(ctx context.Context, tx *sql.Tx, a, b releaseSnapshot, in onlinebulletins.HistoryReleaseInput, id, asset string) (historyReviewBinding, error) {
	var binding historyReviewBinding
	review := in.Review
	selected := a
	if review.Locale == "zh-Hans" {
		selected = b
		var approved bool
		err := tx.QueryRowContext(ctx, `SELECT approved FROM (`+historicalConversionSourceSQL+`) source`, id, false).Scan(&approved)
		if errors.Is(err, sql.ErrNoRows) || err == nil && !approved {
			return binding, bulletins.ErrConflict
		}
		if err != nil {
			return binding, err
		}
		if err := historicalPairDerivedTx(ctx, tx, a.ID, b.ID, a.Revision, b.Revision); err != nil {
			return binding, err
		}
	} else if b.ID != "" {
		return binding, bulletins.ErrConflict
	}
	if selected.Status != "ready" || selected.Checksum != in.SourceChecksum || selected.Revision != review.Revision || selected.Hash != review.ContentHash || selected.Proof != review.LayoutValidationHash {
		return binding, bulletins.ErrConflict
	}
	// A layout retry may restore the imported bytes, but an edited Local
	// cannot borrow the old provenance or a failed job from another document.
	var raw, input, measurement, metadata []byte
	var draftJSON, ranges, sourceMetadata, extractorDraft []byte
	var receipt onlinebulletins.HistoryDraftInput
	err := tx.QueryRowContext(ctx, `SELECT h.plan_checksum,encode(sha256(convert_to(h.provenance::text,'UTF8')),'hex'),j.id::text,
 j.canonical_metadata,r.document_json,prior.document_json,j.measurement_json,
 imported.document_json,h.provenance,firstjob.canonical_metadata,h.issue_version,coalesce(h.failed_job_id::text,''),h.extractor_draft
 FROM hhc_web.bulletin_history_import h
 JOIN hhc_web.online_bulletin_document s ON s.id=h.document_id AND s.base_revision=h.revision
 JOIN hhc_web.online_bulletin_revision imported ON imported.document_id=s.id AND imported.revision=h.revision
 JOIN hhc_web.online_bulletin_layout_job firstjob ON firstjob.id=h.layout_job_id AND firstjob.document_id=s.id AND firstjob.source_revision=h.revision
 JOIN hhc_web.online_bulletin_layout_job sl ON sl.document_id=s.id AND sl.result_revision=s.local_revision AND sl.status='ready'
 JOIN hhc_web.online_bulletin_revision original ON original.document_id=s.id AND original.revision=sl.source_revision
 JOIN hhc_web.online_bulletin_document d ON d.issue_id=s.issue_id AND d.series='general'
 JOIN hhc_web.bulletin_issue i ON i.id=d.issue_id
 JOIN hhc_web.bulletin_version v ON v.issue_id=i.id AND v.series=d.series AND v.locale=d.content_locale
 JOIN hhc_web.online_bulletin_revision r ON r.document_id=d.id AND r.revision=d.local_revision
 JOIN hhc_web.online_bulletin_layout_job j ON j.document_id=d.id AND j.result_revision=r.revision AND j.status='ready'
 JOIN hhc_web.online_bulletin_revision prior ON prior.document_id=d.id AND prior.revision=j.source_revision
 WHERE s.id=$1 AND d.id=$2 AND d.content_locale=$3 AND h.source_asset_id=$4
 AND (d.id<>s.id OR h.issue_version=i.version OR h.issue_version=i.version-2)
 AND imported.extractor_version='history-structured' AND imported.source_asset_checksum=$5
 AND (h.extractor_draft IS NULL OR EXISTS (
  SELECT FROM hhc_web.online_bulletin_extraction_job prior_extraction
  JOIN hhc_web.online_bulletin_layout_job prior_layout ON prior_layout.document_id=prior_extraction.document_id
  WHERE prior_extraction.document_id=s.id AND prior_extraction.id=(h.extractor_draft->>'extractionJobId')::uuid
  AND prior_extraction.status='review_ready' AND prior_extraction.superseded
  AND prior_extraction.result_revision=(h.extractor_draft->>'baseRevision')::bigint
  AND prior_extraction.source_asset_id=h.source_asset_id AND prior_extraction.source_asset_checksum=$5
  AND prior_layout.id=(h.extractor_draft->>'layoutJobId')::uuid AND prior_layout.status='ready'
  AND prior_layout.result_revision=h.revision-1 AND prior_layout.source_revision=h.revision-2
  AND prior_layout.canonical_metadata=firstjob.canonical_metadata))
 AND original.document_json=imported.document_json AND original.content_hash=imported.content_hash
 AND firstjob.canonical_metadata=sl.canonical_metadata
 AND (firstjob.id=sl.id OR (firstjob.status='failed' AND sl.source_revision=h.revision+1))
 AND NOT v.auto_publish AND NOT v.auto_notify AND v.online_intent_id IS NULL
 AND NOT EXISTS(SELECT FROM hhc_web.online_bulletin_publication p WHERE p.document_id IN (s.id,d.id))
 AND j.content_hash=prior.content_hash AND r.created_by='bulletin-layout-validator'
 AND r.review_issues='[]'::jsonb AND j.review_issues='[]'::jsonb
 AND j.renderer_artifact_sha256=r.renderer_artifact_sha256
 AND j.canonical_metadata=jsonb_build_object('title',v.title,'subtitle',v.subtitle,'issueNumber',i.issue_number,'date',i.issue_date::text)
 AND NOT EXISTS(SELECT FROM hhc_web.online_bulletin_confirmation c WHERE c.document_id=d.id AND c.revision=r.revision)
 AND NOT EXISTS(SELECT FROM hhc_web.bulletin_history_evidence e WHERE e.document_id=d.id AND e.revision=r.revision)
 AND NOT EXISTS(SELECT FROM hhc_web.online_bulletin_layout_job x WHERE x.document_id IN (s.id,d.id) AND x.status IN ('queued','validating'))
 AND NOT EXISTS(SELECT FROM hhc_web.online_bulletin_update_job u WHERE u.document_id IN (s.id,d.id) AND u.status IN ('queued','planning'))
 AND NOT EXISTS(SELECT FROM hhc_web.online_bulletin_extraction_job x WHERE x.document_id=s.id AND NOT x.superseded)
 AND NOT EXISTS(SELECT FROM hhc_web.online_bulletin_conversion_job x WHERE x.issue_id=i.id AND x.status IN ('queued','converting'))
 FOR UPDATE OF h,j,v`, a.ID, selected.ID, review.Locale, asset, in.SourceChecksum).Scan(&binding.ImportChecksum, &binding.ProvenanceChecksum, &binding.LayoutID, &metadata, &raw, &input, &measurement, &draftJSON, &ranges, &sourceMetadata, &receipt.CanonicalVersion, &receipt.FailedJobID, &extractorDraft)
	if errors.Is(err, sql.ErrNoRows) {
		return binding, bulletins.ErrConflict
	}
	if err != nil {
		return binding, err
	}
	// Only an immutable attachment receipt and its completed workflow can
	// explain the two issue increments. Rehash the import with its original version.
	if selected.ID == a.ID && receipt.CanonicalVersion != in.CanonicalVersion {
		if err = verifyPrivateImportPDF(ctx, tx, id, receipt.CanonicalVersion, ""); err != nil {
			return binding, err
		}
	}
	var original onlinebulletins.Document
	var canonical onlinebulletins.CanonicalMetadata
	if json.Unmarshal(draftJSON, &original) != nil || json.Unmarshal(ranges, &receipt.Provenance) != nil || json.Unmarshal(sourceMetadata, &canonical) != nil {
		return binding, bulletins.ErrConflict
	}
	// An absent pin must stay nil so legacy imports retain their exact digest.
	if extractorDraft != nil {
		var draft onlinebulletins.HistoryExtractorDraft
		if json.Unmarshal(extractorDraft, &draft) != nil || !draft.Valid() || draft.DocumentID != a.ID || receipt.FailedJobID != "" {
			return binding, bulletins.ErrConflict
		}
		receipt.ExtractorDraft = &draft
	}
	receipt.Source = onlinebulletins.HistoryExtractionSource{Number: canonical.IssueNumber, Date: canonical.Date, SHA: in.SourceChecksum, AssetID: asset}
	if digest, err := onlinebulletins.HistoryImportChecksum(receipt, canonical, original); err != nil || digest != binding.ImportChecksum {
		return binding, bulletins.ErrConflict
	}
	var doc, prior onlinebulletins.Document
	if json.Unmarshal(raw, &doc) != nil || json.Unmarshal(input, &prior) != nil || json.Unmarshal(metadata, &binding.Metadata) != nil ||
		doc.IssueID != id || doc.ContentLocale != review.Locale || doc.SourceAssetChecksum != in.SourceChecksum || len(doc.Pages) != review.PageCount ||
		doc.LayoutManifest.ContentHash != review.ContentHash || doc.LayoutManifest.LayoutValidationHash != review.LayoutValidationHash ||
		!doc.LayoutManifest.ValidRecognitionRenderer() || r.stalePaperLayout(doc.LayoutManifest) {
		return binding, bulletins.ErrConflict
	}
	if issues, err := onlinebulletins.ValidateDocument(doc); err != nil || len(issues) != 0 {
		return binding, bulletins.ErrConflict
	}
	doc.LayoutManifest.ContentHash, doc.LayoutManifest.LayoutValidationHash = "", ""
	submission, hash, err := onlinebulletins.MarshalLayoutSubmission(doc, binding.Metadata)
	if err != nil || hash != review.ContentHash {
		return binding, bulletins.ErrConflict
	}
	proof := onlinebulletins.LayoutResult{Document: doc, SubmissionJSON: submission, MeasurementJSON: measurement, ContentHash: hash, LayoutValidationHash: review.LayoutValidationHash}
	if _, err = onlinebulletins.VerifyComposedLayout(proof, prior, binding.Metadata); err != nil {
		return binding, bulletins.ErrConflict
	}
	return binding, nil
}

func (r *Repository) saveHistoryReview(ctx context.Context, tx *sql.Tx, a, b releaseSnapshot, in onlinebulletins.HistoryReleaseInput, binding historyReviewBinding, asset, plan, actor, request string, now time.Time) error {
	review := in.Review
	selected := a
	if review.Locale == "zh-Hans" {
		selected = b
	}
	// The audit producer accepts empty metadata only. Link its event ID to
	// the immutable delegated record; never emit a human confirmation.
	event, err := auditclient.NewEvent("cms.bulletin.online.update", selected.ID, actor, request, now, auditclient.Metadata{})
	if err != nil {
		return bulletins.ErrAuditUnavailable
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO hhc_web.bulletin_history_evidence
 (document_id,revision,content_locale,review_mode,operator_id,audit_event_id,reviewed_at,source_document_id,source_revision,
 source_asset_id,source_checksum,import_checksum,provenance_checksum,issue_version,canonical_metadata,layout_job_id,content_hash,
 layout_validation_hash,page_count,review_digest,plan_checksum)
 VALUES ($1,$2,$3,'delegated_automated_review',$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20)`,
		selected.ID, selected.Revision, review.Locale, actor, event.EventID, now, a.ID, a.Revision, asset, in.SourceChecksum, binding.ImportChecksum, binding.ProvenanceChecksum, in.CanonicalVersion, mustJSON(binding.Metadata), binding.LayoutID, review.ContentHash, review.LayoutValidationHash, review.PageCount, review.ReviewDigest, plan)
	if err != nil {
		return err
	}
	if _, err = r.auditOutbox.EnqueueTx(ctx, tx, event, now); err != nil {
		return bulletins.ErrAuditUnavailable
	}
	return productAffected(tx.ExecContext(ctx, `UPDATE hhc_web.online_bulletin_document SET version=version+1,updated_at=$2 WHERE id=$1 AND version=$3`, selected.ID, now, selected.Version))
}
