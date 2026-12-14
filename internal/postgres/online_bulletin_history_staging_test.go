package postgres

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/bulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/platform"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/publication"
)

func TestStageHistoricalRecognition(t *testing.T) {
	t.Run("stale", func(t *testing.T) { stageHistoryFixture(t, true) })
	t.Run("private", func(t *testing.T) { stageHistoryFixture(t, false) })
}

func stageHistoryFixture(t *testing.T, stale bool) {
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
	if !stale {
		src.Number, src.Date = 1369, "2017-11-08"
	}
	issue, err := repo.CreateIssue(ctx, src.Number, src.Date, actor, platform.NewID(), now)
	check(err)
	id := issue.ID
	t.Cleanup(func() {
		for _, q := range []string{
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
	input := onlinebulletins.QueueExtractionInput{CanonicalVersion: issue.Version, SourceChecksum: src.SHA, SourceAssetID: src.AssetID, HistorySource: &src}
	queue := func(in onlinebulletins.QueueExtractionInput) error {
		_, err := repo.QueueOnlineBulletinExtraction(ctx, id, in, actor, now)
		return err
	}
	if !errors.Is(queue(input), bulletins.ErrPrecondition) {
		t.Fatal("accepted unpublished")
	}
	proof := &bulletins.VerifiedHistoryPDF{AssetID: src.AssetID, SHA: src.SHA, Number: src.Number, Date: src.Date}
	_, err = repo.StartPublishSelection(ctx, id, bulletins.PublishInput{Series: "general", Locale: "zh-Hant", VerifiedHistory: proof}, issue.Version, actor, now)
	check(err)
	var e publication.Event
	e.AggregateID = id
	check(db.QueryRow(`UPDATE hhc_web.outbox_event SET status='processing',attempts=1,claimed_until=$2 WHERE aggregate_id=$1 AND event_type='bulletin.publish.ensure_asset' AND status='pending' RETURNING id::text,event_type,payload_json,aggregate_version,attempts,claimed_until`, id, now.Add(time.Minute)).Scan(&e.ID, &e.EventType, &e.Payload, &e.AggregateVersion, &e.Attempts, &e.ClaimedUntil))
	check(repo.CompletePublish(context.Background(), e, "", "", now))
	issue, err = repo.GetIssue(ctx, id)
	check(err)
	if !errors.Is(queue(input), bulletins.ErrPrecondition) {
		t.Fatal("accepted stale version")
	}
	input.CanonicalVersion = issue.Version
	normal := input
	normal.HistorySource = nil
	if !errors.Is(queue(normal), bulletins.ErrNotFound) {
		t.Fatal("ordinary floor bypass")
	}
	if _, err = repo.QueueOnlineBulletinExtraction(context.Background(), id, input, actor, now); !errors.Is(err, bulletins.ErrAuditUnavailable) {
		t.Fatal("accepted missing audit")
	}
	altered := input
	altered.AutoPublish = true
	if !errors.Is(queue(altered), bulletins.ErrInvalid) {
		t.Fatal("accepted automatic publication")
	}
	wrong := src
	wrong.SHA = strings.Repeat("c", 64)
	altered = input
	altered.SourceChecksum = wrong.SHA
	altered.HistorySource = &wrong
	if !errors.Is(queue(altered), bulletins.ErrPrecondition) {
		t.Fatal("accepted incorrect published hash")
	}
	_, err = db.Exec(`UPDATE hhc_web.bulletin_version SET auto_publish=true WHERE issue_id=$1`, id)
	check(err)
	if !errors.Is(queue(input), bulletins.ErrPrecondition) {
		t.Fatal("adopted automatic production")
	}
	_, err = db.Exec(`UPDATE hhc_web.bulletin_version SET auto_publish=false WHERE issue_id=$1`, id)
	check(err)
	staged, err := repo.QueueOnlineBulletinExtraction(ctx, id, input, actor, now)
	check(err)
	if staged.Version != 1 || staged.Job.Status != "queued" || !errors.Is(queue(input), bulletins.ErrConflict) {
		t.Fatal("unsafe duplicate")
	}
	var private bool
	check(db.QueryRow(`SELECT NOT j.auto_publish AND j.authorizer_id=$2 AND j.history_issue_version=$3 AND j.publication_intent_id IS NULL AND NOT v.auto_publish AND NOT v.auto_notify AND v.status='published' AND v.pdf_asset_id=$4 FROM hhc_web.online_bulletin_extraction_job j JOIN hhc_web.bulletin_version v ON j.issue_id=v.issue_id WHERE j.id=$1`, staged.Job.ID, actor, issue.Version, src.AssetID).Scan(&private))
	if !private {
		t.Fatal("unexpected publication side effects")
	}
	job, err := repo.ClaimOnlineBulletinExtraction(ctx, now, time.Minute, 3)
	check(err)
	if job == nil || job.ID != staged.Job.ID || job.ExtractorVersion != onlinebulletins.RecognitionExtractorVersion() || job.SourceAssetChecksum != src.SHA {
		t.Fatal("no private recognition lease")
	}
	candidate := extractionCandidate(*job)
	if !errors.Is(repo.CompleteOnlineBulletinExtraction(ctx, *job, candidate, nil, now), onlinebulletins.ErrExtractionJob) {
		t.Fatal("accepted unverified candidate")
	}
	candidate.Document.TemplateSnapshot = job.TemplateSnapshot
	candidate.Document.LayoutManifest.RendererVersion, candidate.Document.LayoutManifest.RendererArtifactSha256 = "v11", onlinebulletins.RendererV11SHA256
	candidate.Evidence.Pages = []onlinebulletins.GeometryPage{{Number: 1, Texts: []onlinebulletins.GeometryText{{Text: "1369期 2017-11-08"}}}}
	candidate.Recognition = &onlinebulletins.RecognitionEvidence{ProtocolSHA256: onlinebulletins.RecognitionProtocolSHA256(), Deployment: onlinebulletins.RecognitionDeployment, ModelVersion: onlinebulletins.RecognitionModelVersion, SourceSHA256: job.SourceAssetChecksum}
	for p := 1; p <= 4; p++ {
		candidate.Recognition.Pages = append(candidate.Recognition.Pages, onlinebulletins.RecognitionPageEvidence{Page: p, InputSHA256: strings.Repeat("b", 64), SemanticSHA256: strings.Repeat("c", 64), Usage: onlinebulletins.RecognitionUsage{Model: onlinebulletins.RecognitionModelName, Requests: 2}})
	}

	if !stale {
		check(repo.CompleteOnlineBulletinExtraction(ctx, *job, candidate, nil, now))
		check(db.QueryRow(`SELECT d.local_revision=1 AND d.published_revision IS NULL AND d.incoming_revision IS NULL AND NOT EXISTS (SELECT FROM hhc_web.online_bulletin_update_job WHERE document_id=d.id) FROM hhc_web.online_bulletin_document d WHERE d.id=$1`, staged.DocumentID).Scan(&private))
		if !private || !errors.Is(queue(input), bulletins.ErrConflict) {
			t.Fatal("draft not preserved")
		}
		return
	}
	_, err = db.Exec(`UPDATE hhc_web.bulletin_issue SET version=version+1 WHERE id=$1`, id)
	check(err)
	if !errors.Is(repo.CompleteOnlineBulletinExtraction(ctx, *job, candidate, nil, now), onlinebulletins.ErrExtractionLease) {
		t.Fatal("accepted stale result")
	}
	job, err = repo.ClaimOnlineBulletinExtraction(ctx, now.Add(time.Minute*2), time.Minute, 3)
	check(err)
	if job != nil {
		t.Fatal("claimed stale source")
	}
	var code string
	check(db.QueryRow(`SELECT last_error_code FROM hhc_web.online_bulletin_extraction_job WHERE id=$1 AND status='failed'`, staged.Job.ID).Scan(&code))
	if code != "history_source_changed" {
		t.Fatal("missing source rejection")
	}
}
