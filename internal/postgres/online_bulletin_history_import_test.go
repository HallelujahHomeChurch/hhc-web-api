package postgres

import (
	"context"
	"errors"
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
func testImportHistoryDraft(t *testing.T, failed bool) {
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
	in := historyfixture.Input(src, issue.Version)
	run := func(input onlinebulletins.HistoryDraftInput) (onlinebulletins.HistoryDraftResult, error) {
		return repo.ImportHistoryDraft(ctx, id, input, actor, now)
	}
	if _, err = repo.ImportHistoryDraft(context.Background(), id, in, actor, now); !errors.Is(err, bulletins.ErrAuditUnavailable) {
		t.Fatal("unaudited preview", err)
	}
	bad := in
	bad.Source.SHA = strings.Repeat("d", 64)
	if _, err = run(bad); !errors.Is(err, bulletins.ErrPrecondition) {
		t.Fatal("wrong PDF", err)
	}
	bad = in
	bad.CanonicalVersion--
	if _, err = run(bad); !errors.Is(err, bulletins.ErrPrecondition) {
		t.Fatal("stale source", err)
	}
	if failed {
		q := onlinebulletins.QueueExtractionInput{CanonicalVersion: issue.Version, HistorySource: &src, SourceChecksum: src.SHA, SourceAssetID: src.AssetID}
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
	q := onlinebulletins.QueueExtractionInput{CanonicalVersion: issue.Version, HistorySource: &src, SourceChecksum: src.SHA, SourceAssetID: src.AssetID}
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
