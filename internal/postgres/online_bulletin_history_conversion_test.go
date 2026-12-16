package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/bulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins/historyfixture"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/platform"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/publication"
)

func seedHistoricalConversion(t *testing.T, existingHans bool) (*Repository, string, time.Time) {
	t.Helper()
	return seedHistoryLayout(t, existingHans, true, false)
}

func seedHistoryLayout(t *testing.T, existingHans, confirm, retryLayout bool) (*Repository, string, time.Time) {
	t.Helper()
	db := accessDB(t)
	ctx := bulletinAuditContext()
	repo := New(db).WithAudit(NewAuditOutbox(db)).WithAutomaticBulletinExtraction(true).WithLLMBulletinExtraction(true).WithExplicitOnlinePublication(true)
	now := time.Now().UTC()
	actor := postgresBulletinAuditActor
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	src := onlinebulletins.HistoryExtractionSource{AssetID: strings.Repeat("b", 32), SHA: strings.Repeat("a", 64), Number: 1368, Date: "2017-11-01"}
	issue, err := repo.CreateIssue(ctx, src.Number, src.Date, actor, platform.NewID(), now)
	check(err)
	id := issue.ID
	t.Cleanup(func() {
		for _, q := range []string{
			`UPDATE hhc_web.online_bulletin_document SET published_revision=NULL WHERE issue_id=$1`,
			`DELETE FROM hhc_web.online_bulletin_publication WHERE document_id IN (SELECT id FROM hhc_web.online_bulletin_document WHERE issue_id=$1)`,
			`DELETE FROM hhc_web.online_bulletin_conversion_job WHERE issue_id=$1`,
			`DELETE FROM hhc_web.online_bulletin_confirmation WHERE document_id IN (SELECT id FROM hhc_web.online_bulletin_document WHERE issue_id=$1)`,
			`DELETE FROM hhc_web.bulletin_history_evidence WHERE document_id IN (SELECT id FROM hhc_web.online_bulletin_document WHERE issue_id=$1)`,
			`DELETE FROM hhc_web.bulletin_history_import WHERE document_id IN (SELECT id FROM hhc_web.online_bulletin_document WHERE issue_id=$1)`,
			`DELETE FROM hhc_web.online_bulletin_layout_job WHERE document_id IN (SELECT id FROM hhc_web.online_bulletin_document WHERE issue_id=$1)`,
			`DELETE FROM hhc_web.online_bulletin_extraction_job WHERE issue_id=$1`,
			`UPDATE hhc_web.online_bulletin_document SET base_revision=NULL,local_revision=NULL,incoming_revision=NULL WHERE issue_id=$1`,
			`DELETE FROM hhc_web.online_bulletin_revision WHERE issue_id=$1`,
			`DELETE FROM hhc_web.online_bulletin_document WHERE issue_id=$1`,
			`DELETE FROM hhc_web.publication_workflow WHERE resource_id=$1`,
			`DELETE FROM hhc_web.bulletin_published_version WHERE issue_id=$1`,
			`DELETE FROM hhc_web.bulletin_version WHERE issue_id=$1`,
			`DELETE FROM hhc_web.bulletin_issue WHERE id=$1`,
		} {
			if _, err := db.Exec(q, id); err != nil {
				t.Error(err)
			}
		}
	})
	issue, err = repo.PutVersion(ctx, id, issue.Version, bulletins.PutVersionInput{Series: "general", Locale: "zh-Hant", Title: "Synthetic", PDFAssetID: src.AssetID, PDFFileName: "bulletin.pdf"}, actor, now)
	check(err)
	proof := &bulletins.VerifiedHistoryPDF{AssetID: src.AssetID, SHA: src.SHA, Number: src.Number, Date: src.Date}
	publish := func(locale string, proof *bulletins.VerifiedHistoryPDF) {
		_, err = repo.StartPublishSelection(ctx, id, bulletins.PublishInput{Series: "general", Locale: locale, VerifiedHistory: proof}, issue.Version, actor, now)
		check(err)
		var e publication.Event
		e.AggregateID = id
		check(db.QueryRow(`UPDATE hhc_web.outbox_event SET status='processing',attempts=1,claimed_until=$2 WHERE aggregate_id=$1 AND event_type='bulletin.publish.ensure_asset' AND status='pending' RETURNING id::text,event_type,payload_json,aggregate_version,attempts,claimed_until`, id, now.Add(time.Minute)).Scan(&e.ID, &e.EventType, &e.Payload, &e.AggregateVersion, &e.Attempts, &e.ClaimedUntil))
		check(repo.CompletePublish(context.Background(), e, "", "", now))
		issue, err = repo.GetIssue(ctx, id)
		check(err)
	}
	publish("zh-Hant", proof)
	if existingHans {
		issue, err = repo.PutVersion(ctx, id, issue.Version, bulletins.PutVersionInput{Series: "general", Locale: "zh-Hans", Title: "Existing", Subtitle: "Keep", PDFAssetID: strings.Repeat("d", 32), PDFFileName: "hans.pdf"}, actor, now)
		check(err)
		publish("zh-Hans", nil)
	}
	in := historyfixture.Input(src, issue.Version)
	preview, err := repo.ImportHistoryDraft(ctx, id, in, actor, now)
	check(err)
	in.PlanHash, in.DryRun = preview.PlanHash, false
	_, err = repo.ImportHistoryDraft(ctx, id, in, actor, now)
	check(err)
	layout, err := repo.ClaimOnlineBulletinLayout(ctx, now, time.Minute, 3)
	check(err)
	if layout == nil || layout.Document.IssueID != id {
		t.Fatal("missing historical layout")
	}
	if retryLayout {
		check(repo.FailOnlineBulletinLayout(ctx, *layout, "layout_timeout", []onlinebulletins.ReviewIssue{{Code: "layout_validation_failed", Blocking: true}}, now, 1))
		state, err := repo.OnlineBulletinState(ctx, id, "general", "zh-Hant")
		check(err)
		if state.Extraction != nil || state.Layout.Status != "failed" || state.Version != 2 || state.Local.Revision != 1 {
			t.Fatal("unrecognized first layout failure")
		}
		restored, err := repo.RestoreOnlineBulletin(ctx, id, "general", "zh-Hant", onlinebulletins.RestoreInput{OnlineVersion: state.Version, CanonicalVersion: state.CanonicalVersion, Revision: state.Local.Revision}, actor, now)
		check(err)
		layout, err = repo.ClaimOnlineBulletinLayout(ctx, now, time.Minute, 3)
		check(err)
		if layout == nil || layout.ID != restored.LayoutJobID || layout.Revision != 2 {
			t.Fatal("missing restored layout")
		}
	}
	proofLayout := historicalMeasuredLayout(t, *layout)
	check(repo.CompleteOnlineBulletinLayout(ctx, *layout, proofLayout, now))
	state, err := repo.OnlineBulletinState(ctx, id, "general", "zh-Hant")
	check(err)
	if state.Local == nil {
		t.Fatal("missing measured original")
	}
	if !confirm {
		return repo, id, now
	}
	_, err = repo.ConfirmOnlineBulletin(ctx, id, "general", "zh-Hant", onlinebulletins.ConfirmInput{CanonicalVersion: state.CanonicalVersion, OnlineVersion: state.Version, Revision: state.Local.Revision, LayoutValidationHash: proofLayout.LayoutValidationHash, PageCount: len(state.Local.Document.Pages), AcceptedIssues: []onlinebulletins.ReviewIssue{}}, actor, now)
	check(err)
	return repo, id, now
}

func TestHistoricalConversion(t *testing.T) {
	for _, existing := range []bool{true, false} {
		name := "existing"
		if !existing {
			name = "new"
		}
		t.Run(name, func(t *testing.T) {
			repo, id, now := seedHistoricalConversion(t, existing)
			ctx, actor := bulletinAuditContext(), postgresBulletinAuditActor
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			state, err := repo.OnlineBulletinState(ctx, id, "general", "zh-Hant")
			check(err)
			input := onlinebulletins.QueueSimplifiedInput{CanonicalVersion: state.CanonicalVersion, SourceOnlineVersion: state.Version, SourceRevision: state.Local.Revision}
			if _, err = repo.QueueOnlineBulletinConversion(ctx, id, input, actor, now); !errors.Is(err, bulletins.ErrNotFound) {
				t.Fatal("ordinary route accepted history", err)
			}
			tx, err := repo.db.BeginTx(ctx, nil)
			check(err)
			defer tx.Rollback()
			queued, err := repo.queueHistoricalConversionTx(ctx, tx, id, input, actor, now)
			check(err)
			check(tx.Commit())
			hans, layout := finishHistoricalConversion(t, repo, id, now)
			if hans.DocumentID != queued.DocumentID || hans.Conversion == nil || hans.Conversion.ID != queued.Job.ID {
				t.Fatal("wrong derived document")
			}
			converted := state.CanonicalMetadata
			converted.Title, converted.Subtitle = "Converted", "Converted subtitle"
			source, err := repo.OnlineBulletinState(ctx, id, "general", "zh-Hant")
			check(err)
			if !source.Confirmed || source.Local.Revision != input.SourceRevision || hans.Local == nil || source.CanonicalVersion != hans.CanonicalVersion {
				t.Fatal("lost source confirmation or derived revision")
			}
			var asset string
			check(repo.db.QueryRow(`SELECT pdf_asset_id FROM hhc_web.bulletin_version WHERE issue_id=$1 AND locale='zh-Hans'`, id).Scan(&asset))
			if existing {
				if asset != strings.Repeat("d", 32) || hans.CanonicalMetadata.Title != "Existing" || hans.CanonicalMetadata.Subtitle != "Keep" || source.CanonicalVersion != input.CanonicalVersion {
					t.Fatal("existing edition changed")
				}
			} else if asset != "" || hans.CanonicalMetadata != converted || source.CanonicalVersion != input.CanonicalVersion+2 {
				t.Fatal("missing converted metadata or unexpected PDF")
			}
			tx, err = repo.db.BeginTx(ctx, nil)
			check(err)
			defer tx.Rollback()
			pair := func(src string, rev, target int64) error {
				return historicalPairDerivedTx(ctx, tx, src, hans.DocumentID, rev, target)
			}
			check(pair(source.DocumentID, input.SourceRevision, hans.Local.Revision))
			for _, bad := range []error{pair(platform.NewID(), input.SourceRevision, hans.Local.Revision), pair(source.DocumentID, input.SourceRevision+1, hans.Local.Revision), pair(source.DocumentID, input.SourceRevision, layout.Revision)} {
				if !errors.Is(bad, bulletins.ErrConflict) {
					t.Fatal("unrelated revision accepted", bad)
				}
			}
			_, err = tx.Exec(`UPDATE hhc_web.bulletin_version SET title='Changed' WHERE issue_id=$1 AND locale='zh-Hans'`, id)
			check(err)
			if err = pair(source.DocumentID, input.SourceRevision, hans.Local.Revision); !errors.Is(err, bulletins.ErrConflict) {
				t.Fatal("stale title accepted", err)
			}
		})
	}
}

func historicalMeasuredLayout(t *testing.T, job onlinebulletins.LayoutJob) onlinebulletins.LayoutResult {
	t.Helper()
	document := job.Document
	document.LayoutManifest.ContentHash, document.LayoutManifest.LayoutValidationHash = "", ""
	submission, _, err := onlinebulletins.MarshalLayoutSubmission(document, job.Canonical)
	if err != nil {
		t.Fatal(err)
	}
	var fonts []string
	for _, asset := range document.LayoutManifest.Assets {
		if asset.Kind == "font" {
			fonts = append(fonts, asset.SHA256)
		}
	}
	pages := make([]map[string]any, len(document.Pages))
	for i, page := range document.Pages {
		slots := []map[string]any{}
		for _, slot := range document.LayoutManifest.Pages[i].Slots {
			slots = append(slots, map[string]any{"slotId": slot.ID})
		}
		for _, slot := range document.LayoutManifest.Pages[i].FixedSlots {
			slots = append(slots, map[string]any{"slotId": slot.ID})
		}
		pages[i] = map[string]any{"pageId": page.ID, "width": page.Width, "height": page.Height, "slots": slots}
	}
	measurement, err := json.Marshal(map[string]any{"contentHash": job.ContentHash, "rendererArtifactSha256": job.RendererArtifactSHA256, "chromiumVersion": "153.0.8010.12", "fontHashes": fonts, "pages": pages, "overflow": []any{}})
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(measurement)
	hash := hex.EncodeToString(digest[:])
	measurement = append(measurement[:len(measurement)-1], []byte(`,"layoutValidationHash":"`+hash+`"}`)...)
	return onlinebulletins.LayoutResult{Document: document, SubmissionJSON: submission, MeasurementJSON: measurement, ContentHash: job.ContentHash, LayoutValidationHash: hash}
}

func finishHistoricalConversion(t *testing.T, repo *Repository, id string, now time.Time) (onlinebulletins.AdminState, onlinebulletins.LayoutJob) {
	t.Helper()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ctx := bulletinAuditContext()
	job, err := repo.ClaimOnlineBulletinConversion(ctx, now, time.Minute, 3)
	check(err)
	if job == nil || job.IssueID != id || job.PublicationEventID != "" {
		t.Fatal("wrong conversion")
	}
	draft := job.Source
	draft.ContentLocale = "zh-Hans"
	draft.TemplateVersion, draft.LayoutManifest.TemplateVersion = "v2", "v2"
	converted := job.SourceMetadata
	converted.Title, converted.Subtitle = "Converted", "Converted subtitle"
	check(repo.CompleteOnlineBulletinConversion(ctx, *job, draft, converted, now))
	layout, err := repo.ClaimOnlineBulletinLayout(ctx, now, time.Minute, 3)
	check(err)
	if layout == nil || layout.DocumentID != job.DocumentID {
		t.Fatal("missing derived layout")
	}
	check(repo.CompleteOnlineBulletinLayout(ctx, *layout, historicalMeasuredLayout(t, *layout), now))
	hans, err := repo.OnlineBulletinState(ctx, id, "general", "zh-Hans")
	check(err)

	return hans, *layout
}

func TestHistoricalConversionRechecksOriginalAtCompletion(t *testing.T) {
	repo, id, now := seedHistoricalConversion(t, true)
	ctx := bulletinAuditContext()
	state, err := repo.OnlineBulletinState(ctx, id, "general", "zh-Hant")
	if err != nil {
		t.Fatal(err)
	}
	tx, err := repo.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	input := onlinebulletins.QueueSimplifiedInput{CanonicalVersion: state.CanonicalVersion, SourceOnlineVersion: state.Version, SourceRevision: state.Local.Revision}
	if _, err = repo.queueHistoricalConversionTx(ctx, tx, id, input, postgresBulletinAuditActor, now); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	job, err := repo.ClaimOnlineBulletinConversion(ctx, now, time.Minute, 3)
	if err != nil || job == nil || job.IssueID != id {
		t.Fatal("conversion claim", err)
	}
	if _, err = repo.db.Exec(`UPDATE hhc_web.bulletin_version SET pdf_sha256=$2 WHERE issue_id=$1 AND locale='zh-Hant'`, id, strings.Repeat("e", 64)); err != nil {
		t.Fatal(err)
	}
	draft := job.Source
	draft.ContentLocale = "zh-Hans"
	draft.TemplateVersion, draft.LayoutManifest.TemplateVersion = "v2", "v2"
	if err = repo.CompleteOnlineBulletinConversion(ctx, *job, draft, job.SourceMetadata, now); !errors.Is(err, onlinebulletins.ErrConversionStale) {
		t.Fatal("changed original accepted", err)
	}
	hans, err := repo.OnlineBulletinState(ctx, id, "general", "zh-Hans")
	if err != nil || hans.Local != nil || hans.Layout != nil {
		t.Fatal("stale result wrote derived draft", err)
	}
}
