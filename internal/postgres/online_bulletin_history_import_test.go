package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/auditclient"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/bulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins/historyfixture"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/platform"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/publication"
)

func TestImportHistoryDraft(t *testing.T) {
	t.Run("first", func(t *testing.T) { testImportHistoryDraft(t, false) })
	t.Run("failed", func(t *testing.T) { testImportHistoryDraft(t, true) })
}
func seedHistoryImport(t *testing.T, failed bool) (*Repository, string, onlinebulletins.HistoryDraftInput, time.Time) {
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
	src := onlinebulletins.HistoryExtractionSource{AssetID: strings.Repeat("b", 32), SHA: strings.Repeat("a", 64), Number: 1366, Date: "2017-10-18"}
	if failed {
		src.Number, src.Date = 1367, "2017-10-25"
	}
	issue, err := repo.CreateIssue(ctx, src.Number, src.Date, actor, platform.NewID(), now)
	check(err)
	id := issue.ID
	t.Cleanup(func() {
		for _, q := range []string{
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
	_, err = repo.StartPublishSelection(ctx, id, bulletins.PublishInput{Series: "general", Locale: "zh-Hant", VerifiedHistory: proof}, issue.Version, actor, now)
	check(err)
	var e publication.Event
	e.AggregateID = id
	check(db.QueryRow(`UPDATE hhc_web.outbox_event SET status='processing',attempts=1,claimed_until=$2 WHERE aggregate_id=$1 AND event_type='bulletin.publish.ensure_asset' AND status='pending' RETURNING id::text,event_type,payload_json,aggregate_version,attempts,claimed_until`, id, now.Add(time.Minute)).Scan(&e.ID, &e.EventType, &e.Payload, &e.AggregateVersion, &e.Attempts, &e.ClaimedUntil))
	check(repo.CompletePublish(context.Background(), e, "", "", now))
	issue, err = repo.GetIssue(ctx, id)
	check(err)
	return repo, id, historyfixture.Input(src, issue.Version), now
}

func testImportHistoryDraft(t *testing.T, failed bool) {
	repo, id, in, now := seedHistoryImport(t, failed)
	ctx, actor := bulletinAuditContext(), postgresBulletinAuditActor
	db, src := repo.db, in.Source
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	run := func(input onlinebulletins.HistoryDraftInput) (onlinebulletins.HistoryDraftResult, error) {
		return repo.ImportHistoryDraft(ctx, id, input, actor, now)
	}
	if _, err := repo.ImportHistoryDraft(context.Background(), id, in, actor, now); !errors.Is(err, bulletins.ErrAuditUnavailable) {
		t.Fatal("unaudited preview", err)
	}
	bad := in
	bad.Source.SHA = strings.Repeat("d", 64)
	if _, err := run(bad); !errors.Is(err, bulletins.ErrPrecondition) {
		t.Fatal("wrong PDF", err)
	}
	bad = in
	bad.CanonicalVersion--
	if _, err := run(bad); !errors.Is(err, bulletins.ErrPrecondition) {
		t.Fatal("stale source", err)
	}
	if failed {
		q := onlinebulletins.QueueExtractionInput{CanonicalVersion: in.CanonicalVersion, HistorySource: &src, SourceChecksum: src.SHA, SourceAssetID: src.AssetID}
		staged, err := repo.QueueOnlineBulletinExtraction(ctx, id, q, actor, now)
		check(err)
		in.FailedJobID = staged.Job.ID
		if _, err = run(in); !errors.Is(err, bulletins.ErrConflict) {
			t.Fatal("queued job", err)
		}
		job, err := repo.ClaimOnlineBulletinExtraction(ctx, now, time.Minute, 3)
		check(err)
		if job == nil || job.ID != staged.Job.ID {
			t.Fatal("missing recognition lease")
		}
		check(repo.FailOnlineBulletinExtraction(ctx, *job, "recognition_failed", now, 3))
		bad = in
		bad.FailedJobID = platform.NewID()
		if _, err = run(bad); !errors.Is(err, bulletins.ErrConflict) {
			t.Fatal("different failure", err)
		}
		other := platform.NewID()
		if _, err = repo.ImportHistoryDraft(auditclient.WithProvenance(context.Background(), other, platform.NewID()), id, in, other, now); !errors.Is(err, bulletins.ErrConflict) {
			t.Fatal("different editor", err)
		}
	}
	preview, err := run(in)
	check(err)
	if !preview.DryRun || len(preview.PlanHash) != 64 || preview.Revision != 0 || preview.LayoutJobID != "" {
		t.Fatal("invalid preview")
	}
	bad = in
	bad.DryRun = false
	bad.PlanHash = strings.Repeat("0", 64)
	if _, err = run(bad); !errors.Is(err, bulletins.ErrPrecondition) {
		t.Fatal("plan mismatch", err)
	}
	var exists bool
	check(db.QueryRow(`SELECT EXISTS (SELECT FROM hhc_web.online_bulletin_document WHERE issue_id=$1)`, id).Scan(&exists))
	if exists != failed {
		t.Fatal("preview created document")
	}
	check(db.QueryRow(`SELECT EXISTS (SELECT FROM hhc_web.online_bulletin_revision WHERE issue_id=$1)`, id).Scan(&exists))
	if exists {
		t.Fatal("preview created revision")
	}
	in.PlanHash, in.DryRun = preview.PlanHash, false
	bad = in
	bad.Provenance = append([]onlinebulletins.HistoryOrigin(nil), in.Provenance...)
	bad.Provenance[0].Box.X += .01
	if _, err = run(bad); !errors.Is(err, bulletins.ErrPrecondition) {
		t.Fatal("changed provenance accepted", err)
	}
	// Simultaneous submissions must converge on exactly one receipt and job.
	type attempt struct {
		value onlinebulletins.HistoryDraftResult
		err   error
	}
	results := make(chan attempt, 2)
	start := make(chan struct{})
	for range 2 {
		go func() { <-start; value, err := run(in); results <- attempt{value, err} }()
	}
	close(start)
	a, b := <-results, <-results
	check(a.err)
	check(b.err)
	saved, replay := a.value, b.value
	if saved.Replay {
		saved, replay = replay, saved
	}
	if saved.Version != 2 || saved.Revision != 1 || saved.Replay || saved.LayoutJobID == "" || saved.DocumentID == "" || saved.DryRun {
		t.Fatal("expected private revision and layout")
	}
	saved.Replay = true
	if replay != saved {
		t.Fatal("receipt changed")
	}
	bad = in
	bad.DryRun, bad.PlanHash = true, ""
	if _, err = run(bad); !errors.Is(err, bulletins.ErrConflict) {
		t.Fatal("existing local accepted", err)
	}
	var private bool
	check(db.QueryRow(`SELECT d.local_revision=1 AND d.base_revision=1 AND d.published_revision IS NULL
 AND d.incoming_revision IS NULL AND d.version=2 AND d.draft_status='reviewRequired'
 AND j.status='queued' AND j.source_revision=1 AND j.id=$2 AND h.provenance=$3::jsonb
 AND NOT EXISTS(SELECT FROM hhc_web.outbox_event WHERE aggregate_id=d.issue_id AND event_type='bulletin.notification.submit')
 FROM hhc_web.online_bulletin_document d JOIN hhc_web.bulletin_history_import h ON h.document_id=d.id
 JOIN hhc_web.online_bulletin_layout_job j ON j.id=h.layout_job_id WHERE d.id=$1`, saved.DocumentID, saved.LayoutJobID, mustJSON(in.Provenance)).Scan(&private))
	if !private {
		t.Fatal("import side effects")
	}
	if failed {
		check(db.QueryRow(`SELECT status='failed' AND superseded AND attempts=1 AND last_error_code='recognition_failed' FROM hhc_web.online_bulletin_extraction_job WHERE id=$1`, in.FailedJobID).Scan(&exists))
		if !exists {
			t.Fatal("failed evidence missing")
		}
	}

	job, err := repo.ClaimOnlineBulletinLayout(ctx, now, time.Minute, 3)
	check(err)
	if job == nil || job.ID != saved.LayoutJobID || job.DocumentID != saved.DocumentID || job.Revision != 1 || job.Automatic || job.Document.SourceAssetChecksum != src.SHA {
		t.Fatal("missing or automatic private layout")
	}
	q := onlinebulletins.QueueExtractionInput{CanonicalVersion: in.CanonicalVersion, HistorySource: &src, SourceChecksum: src.SHA, SourceAssetID: src.AssetID}
	if failed {
		q.Retry = true
		q.OnlineVersion = 1
		q.HistoryFailedJobID = in.FailedJobID
	}
	if _, err = repo.QueueOnlineBulletinExtraction(ctx, id, q, actor, now); !errors.Is(err, bulletins.ErrConflict) {
		t.Fatal("late extraction accepted", err)
	}
	after, err := run(in)
	check(err)
	if after != saved {
		t.Fatal("layout claim changed import receipt")
	}
}

// Use the worker's repository contract with synthetic geometry and recognition
// results. No external recognition service or production asset is involved.
func historicalExtractorCandidate(job onlinebulletins.ExtractionJob, src onlinebulletins.HistoryExtractionSource) onlinebulletins.DocumentCandidate {
	candidate := extractionCandidate(job)
	candidate.Document.TemplateSnapshot = job.TemplateSnapshot
	candidate.Document.LayoutManifest.RendererVersion = "v13"
	candidate.Document.LayoutManifest.RendererArtifactSha256 = onlinebulletins.RendererV13SHA256
	candidate.Evidence.Pages = []onlinebulletins.GeometryPage{{
		Number: 1, Texts: []onlinebulletins.GeometryText{{Text: fmt.Sprintf("%d期 %s", src.Number, src.Date)}},
	}}
	candidate.Recognition = &onlinebulletins.RecognitionEvidence{
		ProtocolSHA256: onlinebulletins.RecognitionProtocolSHA256(),
		Deployment:     onlinebulletins.RecognitionDeployment,
		ModelVersion:   onlinebulletins.RecognitionModelVersion,
		SourceSHA256:   job.SourceAssetChecksum,
	}
	for i := range candidate.Document.Pages {
		candidate.Recognition.Pages = append(candidate.Recognition.Pages, onlinebulletins.RecognitionPageEvidence{
			Page: i + 1, InputSHA256: strings.Repeat("b", 64), SemanticSHA256: strings.Repeat("c", 64),
			Usage: onlinebulletins.RecognitionUsage{Model: onlinebulletins.RecognitionModelName, Requests: 2},
		})
	}
	return candidate
}

func TestImportHistoryDraftFromExtractor(t *testing.T) {
	for _, mode := range []string{"direct", "retry", "edited"} {
		t.Run(mode, func(t *testing.T) {
			repo, id, in, now := seedHistoryImport(t, false)
			ctx, actor := bulletinAuditContext(), postgresBulletinAuditActor
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			run := func(input onlinebulletins.HistoryDraftInput) (onlinebulletins.HistoryDraftResult, error) {
				return repo.ImportHistoryDraft(ctx, id, input, actor, now)
			}
			src := in.Source
			stage, err := repo.QueueOnlineBulletinExtraction(ctx, id, onlinebulletins.QueueExtractionInput{
				CanonicalVersion: in.CanonicalVersion, HistorySource: &src, SourceChecksum: src.SHA, SourceAssetID: src.AssetID,
			}, actor, now)
			check(err)
			job, err := repo.ClaimOnlineBulletinExtraction(ctx, now, time.Minute, 3)
			check(err)
			if job == nil || job.ID != stage.Job.ID {
				t.Fatal("missing extraction lease")
			}
			candidate := historicalExtractorCandidate(*job, src)
			check(repo.CompleteOnlineBulletinExtraction(ctx, *job, candidate, nil, now))
			claim := func() *onlinebulletins.LayoutJob {
				t.Helper()
				layout, err := repo.ClaimOnlineBulletinLayout(ctx, now, time.Minute, 3)
				check(err)
				if layout == nil || layout.DocumentID != job.DocumentID || layout.Automatic {
					t.Fatal("missing private layout")
				}
				return layout
			}
			layout := claim()
			if mode == "retry" {
				check(repo.FailOnlineBulletinLayout(ctx, *layout, "layout_timeout", []onlinebulletins.ReviewIssue{{Code: "layout_validation_failed", Blocking: true}}, now, 1))
				state, err := repo.OnlineBulletinState(ctx, id, "general", "zh-Hant")
				check(err)
				_, err = repo.RestoreOnlineBulletin(ctx, id, "general", "zh-Hant", onlinebulletins.RestoreInput{OnlineVersion: state.Version, CanonicalVersion: state.CanonicalVersion, Revision: state.Local.Revision}, actor, now)
				check(err)
				layout = claim()
			}
			check(repo.CompleteOnlineBulletinLayout(ctx, *layout, historicalMeasuredLayout(t, *layout), now))
			prior, err := repo.OnlineBulletinState(ctx, id, "general", "zh-Hant")
			check(err)
			if prior.Local == nil || prior.Local.Revision != layout.Revision+1 {
				t.Fatal("missing extracted draft")
			}
			pin := onlinebulletins.HistoryExtractorDraft{
				DocumentID: job.DocumentID, Version: prior.Version, BaseRevision: 1,
				LocalRevision: prior.Local.Revision, ExtractionJobID: job.ID, LayoutJobID: layout.ID,
			}
			in.ExtractorDraft = &pin
			// Neither a different lease nor a different operator may claim this draft.
			for _, mutate := range []func(*onlinebulletins.HistoryExtractorDraft){
				func(d *onlinebulletins.HistoryExtractorDraft) { d.Version++ },
				func(d *onlinebulletins.HistoryExtractorDraft) { d.LocalRevision++ },
				func(d *onlinebulletins.HistoryExtractorDraft) { d.DocumentID = platform.NewID() },
				func(d *onlinebulletins.HistoryExtractorDraft) { d.ExtractionJobID = platform.NewID() },
				func(d *onlinebulletins.HistoryExtractorDraft) { d.LayoutJobID = platform.NewID() },
			} {
				bad, stale := in, pin
				mutate(&stale)
				bad.ExtractorDraft = &stale
				if _, err := run(bad); !errors.Is(err, bulletins.ErrConflict) {
					t.Fatal("accepted unpinned extraction", err)
				}
			}
			other := platform.NewID()
			if _, err := repo.ImportHistoryDraft(auditclient.WithProvenance(context.Background(), other, platform.NewID()), id, in, other, now); !errors.Is(err, bulletins.ErrConflict) {
				t.Fatal("accepted other editor", err)
			}
			// Snapshot all pre-existing revisions, not just the current page count.
			original := func() string {
				t.Helper()
				var data string
				check(repo.db.QueryRow(`SELECT jsonb_agg(to_jsonb(r) ORDER BY revision)::text FROM hhc_web.online_bulletin_revision r WHERE document_id=$1 AND revision<=$2`, pin.DocumentID, pin.LocalRevision).Scan(&data))
				return data
			}
			before := original()
			preview, err := run(in)
			check(err)
			if !preview.DryRun || preview.LayoutJobID != "" || preview.Revision != pin.LocalRevision || preview.Version != pin.Version || preview.DocumentID != pin.DocumentID || len(preview.PlanHash) != 64 {
				t.Fatal("invalid preview")
			}
			in.DryRun, in.PlanHash = false, preview.PlanHash
			var pristine bool
			check(repo.db.QueryRow(`SELECT d.version=$2 AND d.local_revision=$3 AND d.base_revision=1 AND NOT j.superseded
 AND NOT EXISTS (SELECT FROM hhc_web.bulletin_history_import WHERE document_id=d.id)
 AND NOT EXISTS (SELECT FROM hhc_web.online_bulletin_revision WHERE document_id=d.id AND revision>$3)
 FROM hhc_web.online_bulletin_document d JOIN hhc_web.online_bulletin_extraction_job j ON j.document_id=d.id
 WHERE d.id=$1 AND j.id=$4`, pin.DocumentID, pin.Version, pin.LocalRevision, pin.ExtractionJobID).Scan(&pristine))
			if !pristine || before != original() {
				t.Fatal("preview changed extraction")
			}
			bad, stale := in, pin
			stale.LayoutJobID = platform.NewID()
			bad.ExtractorDraft = &stale
			if _, err := run(bad); !errors.Is(err, bulletins.ErrPrecondition) {
				t.Fatal("plan did not bind the original layout", err)
			}
			if mode == "edited" {
				components := prior.Local.Document.Components
				components[1].BodySection.Blocks[0].Sentences[0].Spans[0].Text = "改"
				_, err = repo.SaveOnlineBulletinDraft(ctx, id, "general", "zh-Hant", onlinebulletins.SaveDraftInput{
					CanonicalVersion: in.CanonicalVersion, OnlineVersion: prior.Version, Components: components,
				}, actor, now)
				check(err)
				edited := claim()
				check(repo.CompleteOnlineBulletinLayout(ctx, *edited, historicalMeasuredLayout(t, *edited), now))
				if _, err = run(in); !errors.Is(err, bulletins.ErrConflict) {
					t.Fatal("overwrote a concurrent edit", err)
				}
				current, err := repo.OnlineBulletinState(ctx, id, "general", "zh-Hant")
				check(err)
				pin.LocalRevision, pin.Version, pin.LayoutJobID = current.Local.Revision, current.Version, edited.ID
				in.DryRun, in.PlanHash = true, ""
				if _, err = run(in); !errors.Is(err, bulletins.ErrConflict) {
					t.Fatal("editor revision treated as extraction", err)
				}
				return
			}
			saved, err := run(in)
			check(err)
			if saved.Replay || saved.Revision != pin.LocalRevision+1 || saved.Version != pin.Version+1 || saved.DocumentID != pin.DocumentID || saved.LayoutJobID == "" {
				t.Fatal("incorrect replacement receipt")
			}
			saved.Replay = true
			replay, err := run(in)
			check(err)
			if replay != saved || before != original() {
				t.Fatal("replay changed original revisions or receipt")
			}
			var preserved bool
			check(repo.db.QueryRow(`SELECT d.base_revision=h.revision AND d.local_revision=h.revision AND d.version=h.document_version
 AND d.published_revision IS NULL AND d.incoming_revision IS NULL AND h.extractor_draft=$2::jsonb AND h.failed_job_id IS NULL
 AND j.status='review_ready' AND j.superseded AND j.result_revision=1 AND j.snapshot_sha256 IS NOT NULL
 AND l.status='ready' AND l.result_revision=$3
 AND (SELECT count(*) FROM hhc_web.online_bulletin_layout_job WHERE document_id=d.id AND status='queued')=1
 AND NOT EXISTS(SELECT FROM hhc_web.outbox_event WHERE aggregate_id=d.issue_id AND event_type='bulletin.notification.submit')
 FROM hhc_web.online_bulletin_document d JOIN hhc_web.bulletin_history_import h ON h.document_id=d.id
 JOIN hhc_web.online_bulletin_extraction_job j ON j.document_id=d.id AND j.id=$4
 JOIN hhc_web.online_bulletin_layout_job l ON l.document_id=d.id AND l.id=$5
 WHERE d.id=$1`, pin.DocumentID, mustJSON(pin), pin.LocalRevision, pin.ExtractionJobID, pin.LayoutJobID).Scan(&preserved))
			if !preserved {
				t.Fatal("lost extraction proof or private import invariants")
			}
			replacement := claim()
			if replacement.ID != saved.LayoutJobID || replacement.Revision != saved.Revision {
				t.Fatal("wrong layout source")
			}
			check(repo.CompleteOnlineBulletinLayout(ctx, *replacement, historicalMeasuredLayout(t, *replacement), now))
			current, err := repo.OnlineBulletinState(ctx, id, "general", "zh-Hant")
			check(err)
			review := onlinebulletins.HistoryReleaseInput{Action: "review", CanonicalVersion: current.CanonicalVersion, SourceChecksum: src.SHA, DryRun: true, Review: evidenceInput(current)}
			_, err = repo.HistoryRelease(ctx, id, current.Version, review, actor, now)
			check(err)
			replay, err = run(in)
			check(err)
			if replay != saved || before != original() {
				t.Fatal("completed layout changed import or original revisions")
			}
			// The receipt must still reconstruct the original plan, not just identify valid jobs.
			_, err = repo.db.Exec(`UPDATE hhc_web.bulletin_history_import SET document_version=document_version+1, extractor_draft=jsonb_set(extractor_draft,'{version}',to_jsonb(document_version)) WHERE document_id=$1`, pin.DocumentID)
			check(err)
			if _, err = repo.HistoryRelease(ctx, id, current.Version, review, actor, now); !errors.Is(err, bulletins.ErrConflict) {
				t.Fatal("accepted changed extraction version", err)
			}
			if _, err = run(in); !errors.Is(err, bulletins.ErrConflict) {
				t.Fatal("replayed a changed extraction receipt", err)
			}
		})
	}
}

func TestPriorHistoryReceipt(t *testing.T) {
	repo, id, in, now := seedHistoryImport(t, false)
	ctx, actor := bulletinAuditContext(), postgresBulletinAuditActor
	run := func(x onlinebulletins.HistoryDraftInput) (onlinebulletins.HistoryDraftResult, error) {
		return repo.ImportHistoryDraft(ctx, id, x, actor, now)
	}
	md := onlinebulletins.CanonicalMetadata{Title: "Synthetic", Date: in.Source.Date, IssueNumber: in.Source.Number}
	d, current, err := onlinebulletins.BuildHistoryDraft(id, in, md)
	if err != nil {
		t.Fatal(err)
	}
	back := d.LayoutManifest.Pages[len(d.LayoutManifest.Pages)-1]
	back.Slots[0].Box = onlinebulletins.Box{X: .15, Y: .06, Width: .78, Height: .016}
	old, err := onlinebulletins.HistoryImportChecksum(in, md, d)
	if err != nil || old == current {
		t.Fatal("expected a different historical layout", err)
	}
	in.DryRun, in.PlanHash = false, old
	if _, err = run(in); !errors.Is(err, bulletins.ErrPrecondition) {
		t.Fatal("old plan cannot start a new import", err)
	}
	newPlan := in
	newPlan.PlanHash = current
	saved, err := run(newPlan)
	if err != nil || saved.Replay {
		t.Fatal("new import", err)
	}
	// Model an existing receipt created under the earlier layout defaults.
	if _, err = repo.db.Exec("UPDATE hhc_web.bulletin_history_import SET plan_checksum=$1 WHERE document_id=$2", old, saved.DocumentID); err != nil {
		t.Fatal(err)
	}
	prior, err := run(in)
	if err != nil || !prior.Replay || prior.DocumentID != saved.DocumentID || prior.LayoutJobID != saved.LayoutJobID || prior.PlanHash != old {
		t.Fatal("missing original receipt", err)
	}
	other := platform.NewID()
	if _, err = repo.ImportHistoryDraft(auditclient.WithProvenance(context.Background(), other, platform.NewID()), id, in, other, now); !errors.Is(err, bulletins.ErrPrecondition) {
		t.Fatal("different actor", err)
	}
	in.Provenance[0].Box.X += .01
	if _, err = run(in); !errors.Is(err, bulletins.ErrPrecondition) {
		t.Fatal("changed source locations", err)
	}
}
