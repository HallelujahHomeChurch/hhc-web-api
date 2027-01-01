package postgres

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/auditclient"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/bulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/platform"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/publication"
)

func TestStageHistoricalRecognition(t *testing.T) {
	t.Run("stale", func(t *testing.T) { stageHistoryFixture(t, true, false, false) })
	t.Run("private", func(t *testing.T) { stageHistoryFixture(t, false, false, false) })
	t.Run("retry", func(t *testing.T) { stageHistoryFixture(t, false, true, false) })
	t.Run("timeout retry", func(t *testing.T) { stageHistoryFixture(t, false, true, true, "timeout") })
	t.Run("failure after retry", func(t *testing.T) { stageHistoryFixture(t, false, true, true) })
	t.Run("obsolete protocol", func(t *testing.T) { stageHistoryFixture(t, false, false, false, "obsolete") })
	t.Run("obsolete mislabeled", func(t *testing.T) { stageHistoryFixture(t, false, false, false, "mislabeled") })
}

func stageHistoryFixture(t *testing.T, stale, retry, failAgain bool, obsolete ...string) {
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
	if len(obsolete) > 0 && obsolete[0] != "timeout" {
		checkExec := func(query string, args ...any) { _, e := db.Exec(query, args...); check(e) }
		checkExec(`UPDATE hhc_web.online_bulletin_extraction_job SET extractor_version='azure-bulletin-v1-e660843c5b343f9f' WHERE id=$1`, staged.Job.ID)
		claimed, err := repo.ClaimOnlineBulletinExtraction(ctx, now, time.Minute, 3)
		check(err)
		if claimed != nil {
			t.Fatal("old historical job acquired processing lease")
		}
		var code string
		check(db.QueryRow(`SELECT last_error_code FROM hhc_web.online_bulletin_extraction_job WHERE id=$1`, staged.Job.ID).Scan(&code))
		if code != "extractor_update_required" {
			t.Errorf("old unchanged source classified %q", code)
		}
		if obsolete[0] == "mislabeled" {
			checkExec(`UPDATE hhc_web.online_bulletin_extraction_job SET last_error_code='history_source_changed' WHERE id=$1`, staged.Job.ID)
		}
		state, err := repo.OnlineBulletinState(ctx, id, "general", "zh-Hant")
		check(err)
		if state.Extraction == nil || !state.Extraction.HistoryRetryEligible {
			t.Error("unchanged historical source not recoverable")
		}
		retryInput := input
		retryInput.OnlineVersion, retryInput.Retry, retryInput.HistoryFailedJobID = staged.Version, true, staged.Job.ID
		other := platform.NewID()
		if _, err = repo.QueueOnlineBulletinExtraction(auditclient.WithProvenance(context.Background(), other, platform.NewID()), id, retryInput, other, now); !errors.Is(err, bulletins.ErrConflict) {
			t.Fatalf("wrong actor: %v", err)
		}
		result, err := repo.QueueOnlineBulletinExtraction(ctx, id, retryInput, actor, now)
		if err != nil || result.Job.ID == staged.Job.ID {
			t.Errorf("explicit same-source retry failed: %v", err)
			return
		}
		var current bool
		check(db.QueryRow(`SELECT extractor_version=$2 AND status='queued' AND NOT auto_publish AND authorizer_id=$3 AND NOT superseded FROM hhc_web.online_bulletin_extraction_job WHERE id=$1`, result.Job.ID, onlinebulletins.RecognitionExtractorVersion(), actor).Scan(&current))
		if !current {
			t.Fatal("retry lost current private authority")
		}
		return
	}
	job, err := repo.ClaimOnlineBulletinExtraction(ctx, now, time.Minute, 3)
	check(err)
	if job == nil || job.ID != staged.Job.ID || job.ExtractorVersion != onlinebulletins.RecognitionExtractorVersion() || job.SourceAssetChecksum != src.SHA {
		t.Fatal("no private recognition lease")
	}
	retryInput := input
	retryInput.OnlineVersion, retryInput.Retry, retryInput.HistoryFailedJobID = staged.Version, true, job.ID
	if retry {
		assertEligible := func(want bool) {
			t.Helper()
			state, err := repo.OnlineBulletinState(ctx, id, "general", "zh-Hant")
			check(err)
			if state.Extraction == nil || state.Extraction.HistoryRetryEligible != want || state.PDFStatus != "published" || state.Version != 1 || state.Local != nil || state.PublishedRevision != nil || (want && state.DraftStatus != "extractionFailed") {
				t.Fatal("incorrect historical retry eligibility")
			}
		}
		if !errors.Is(queue(retryInput), bulletins.ErrConflict) {
			t.Fatal("accepted parsing job")
		}
		code, originalAttempts := "recognition_failed", 1
		timedOut := len(obsolete) > 0 && obsolete[0] == "timeout"
		if timedOut {
			code, originalAttempts = "extraction_timeout", 3
			page, result := progressPage(t, *job, 1, 4, nil)
			persistProgressCheckpoint(t, repo, *job, page, result)
			failure := onlinebulletins.RecognitionCheckpoint{Page: 2, Phase: "verification", ErrorCode: code, Canonical: job.Canonical.Metadata, InputSHA256: strings.Repeat("b", 64), ProtocolSHA256: onlinebulletins.RecognitionProtocolSHA256(), Deployment: onlinebulletins.RecognitionDeployment, ModelVersion: onlinebulletins.RecognitionModelVersion, Usage: onlinebulletins.RecognitionUsage{Requests: 1}}
			check(repo.SaveRecognitionCheckpoint(ctx, *job, failure, now))
			for attempt := 1; attempt < 3; attempt++ {
				check(repo.FailOnlineBulletinExtraction(ctx, *job, code, now, 3))
				now = now.Add(11 * time.Second)
				job, err = repo.ClaimOnlineBulletinExtraction(ctx, now, time.Minute, 3)
				check(err)
				if job == nil || job.ID != staged.Job.ID {
					t.Fatal("lost original bounded retry")
				}
				if _, err = repo.LoadRecognitionCheckpoint(ctx, *job, failure, now); !errors.Is(err, context.DeadlineExceeded) {
					t.Fatal("ambiguous attempt replayed", err)
				}
			}
		}
		check(repo.FailOnlineBulletinExtraction(ctx, *job, code, now, 3))
		assertEligible(true)
		other := platform.NewID()
		if _, err = repo.QueueOnlineBulletinExtraction(auditclient.WithProvenance(context.Background(), other, platform.NewID()), id, retryInput, other, now); !errors.Is(err, bulletins.ErrConflict) {
			t.Fatalf("wrong actor: %v", err)
		}
		bad := retryInput
		bad.HistoryFailedJobID = platform.NewID()
		if !errors.Is(queue(bad), bulletins.ErrConflict) {
			t.Fatal("accepted unrelated job")
		}
		bad = retryInput
		bad.HistorySource = &wrong
		bad.SourceChecksum = wrong.SHA
		if !errors.Is(queue(bad), bulletins.ErrPrecondition) {
			t.Fatal("accepted changed checksum")
		}
		bad = retryInput
		bad.CanonicalVersion--
		if !errors.Is(queue(bad), bulletins.ErrPrecondition) {
			t.Fatal("accepted stale issue")
		}
		bad = retryInput
		bad.HistorySource = nil
		if !errors.Is(queue(bad), bulletins.ErrInvalid) {
			t.Fatal("accepted ordinary retry with historical job")
		}
		_, err = db.Exec(`UPDATE hhc_web.online_bulletin_extraction_job SET last_error_code='history_source_changed' WHERE id=$1`, job.ID)
		check(err)
		assertEligible(false)
		if !errors.Is(queue(retryInput), bulletins.ErrConflict) {
			t.Fatal("accepted terminal source failure")
		}
		_, err = db.Exec(`UPDATE hhc_web.online_bulletin_extraction_job SET last_error_code=$2 WHERE id=$1`, job.ID, code)
		check(err)

		type response struct {
			result onlinebulletins.QueuedExtraction
			err    error
		}
		results := make(chan response, 2)
		for range 2 {
			go func() {
				item, err := repo.QueueOnlineBulletinExtraction(auditclient.WithProvenance(context.Background(), actor, platform.NewID()), id, retryInput, actor, now)
				results <- response{item, err}
			}()
		}
		a, b := <-results, <-results
		check(a.err)
		check(b.err)
		if a.result.Job.ID == job.ID || a.result.Job.ID != b.result.Job.ID || a.result.Job.Status != "queued" || a.result.Version != 1 || a.result.DocumentID != staged.DocumentID {
			t.Fatal("retry did not converge")
		}
		assertEligible(false)
		check(db.QueryRow(`SELECT j.status='failed' AND j.superseded AND j.attempts=$3 AND j.last_error_code=$4
 AND (SELECT count(*) FROM hhc_web.online_bulletin_extraction_job WHERE document_id=j.document_id)=2
 AND (SELECT count(*) FROM hhc_web.outbox_event WHERE event_type='bulletin.online.wake' AND aggregate_id=$2)=1
 AND (SELECT count(*) FROM hhc_web.outbox_event WHERE event_type='audit.append' AND payload_json->>'action'='cms.bulletin.online.extract' AND payload_json->>'resourceId'=j.document_id::text)=2
 AND EXISTS (SELECT FROM hhc_web.online_bulletin_extraction_job n WHERE n.id=$2 AND n.authorizer_id=j.authorizer_id AND n.history_issue_version=j.history_issue_version AND NOT n.auto_publish AND n.publication_intent_id IS NULL)
 FROM hhc_web.online_bulletin_extraction_job j WHERE j.id=$1`, job.ID, a.result.Job.ID, originalAttempts, code).Scan(&private))
		if !private {
			t.Fatal("lost history, audit, wake or private intent")
		}
		job, err = repo.ClaimOnlineBulletinExtraction(ctx, now, time.Minute, 3)
		check(err)
		if job == nil || job.ID != a.result.Job.ID {
			t.Fatal("no replacement lease")
		}
		if timedOut {
			var prefix int
			check(db.QueryRow(`SELECT count(*) FROM hhc_web.online_bulletin_recognition_checkpoint WHERE job_id=$1`, job.ID).Scan(&prefix))
			page, _ := progressPage(t, *job, 1, 4, nil)
			key := onlinebulletins.RecognitionCheckpoint{Page: 1, Phase: "verified", Canonical: job.Canonical.Metadata, InputSHA256: fmt.Sprintf("%x", sha256.Sum256(mustJSON(page))), ProtocolSHA256: onlinebulletins.RecognitionProtocolSHA256(), Deployment: onlinebulletins.RecognitionDeployment, ModelVersion: onlinebulletins.RecognitionModelVersion}
			saved, err := repo.LoadRecognitionCheckpoint(ctx, *job, key, now)
			if prefix != 1 || err != nil || saved == nil || saved.Phase != "verified" {
				t.Fatal("lost historical verified prefix", prefix, err)
			}
		}
		if failAgain {
			check(repo.FailOnlineBulletinExtraction(ctx, *job, "recognition_failed", now, 3))
			assertEligible(false)
			bad = retryInput
			bad.HistoryFailedJobID = job.ID
			if !errors.Is(queue(bad), bulletins.ErrConflict) {
				t.Fatal("accepted second retry")
			}
			replay, err := repo.QueueOnlineBulletinExtraction(ctx, id, retryInput, actor, now)
			check(err)
			if replay.Job.ID != job.ID || replay.Job.Status != "failed" {
				t.Fatal("lost replay identity")
			}
			return
		}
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
		if !private || !errors.Is(queue(input), bulletins.ErrConflict) || !errors.Is(queue(retryInput), bulletins.ErrConflict) {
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
