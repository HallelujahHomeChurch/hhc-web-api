package postgres

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/bulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
)

func TestRecognitionCheckpointIsImmutableAndLeaseFenced(t *testing.T) {
	db := accessDB(t)
	now := time.Now().UTC()
	id := seedOnlineExtraction(t, db, now)
	repo := New(db)
	job, err := repo.ClaimOnlineBulletinExtraction(context.Background(), now, time.Minute, 3)
	if err != nil || job == nil || job.ID != id {
		t.Fatal(err)
	}
	checkpoint := onlinebulletins.RecognitionCheckpoint{Canonical: job.Canonical.Metadata, Page: 1, Phase: "verified", InputSHA256: strings.Repeat("b", 64), ProtocolSHA256: strings.Repeat("c", 64), Deployment: "hhc-bulletin-ai", ModelVersion: "2026-10-26", Result: onlinebulletins.RecognitionResult{SemanticSHA256: strings.Repeat("d", 64), Page: 1, Blocks: []onlinebulletins.RecognitionBlock{}, UnassignedIDs: []string{}}, Usage: onlinebulletins.RecognitionUsage{Model: "hhc-bulletin-ai", InputTokens: 100, OutputTokens: 20}}
	first := checkpoint
	first.Phase = "recognition"
	first.Result.SemanticSHA256 = ""
	first.Usage.Requests = 1
	first.TotalUsage = first.Usage
	failed := first
	failed.Page = 2
	failed.Result.Page = 2
	failed.ErrorCode = "recognition_failed"
	if err := repo.SaveRecognitionCheckpoint(t.Context(), *job, failed, now); err != nil {
		t.Fatal(err)
	}
	request := failed
	request.ErrorCode = ""
	if _, err := repo.LoadRecognitionCheckpoint(t.Context(), *job, request, now); !errors.Is(err, onlinebulletins.ErrRecognition) {
		t.Fatal("ambiguous first read may be replayed", err)
	}
	if err := repo.SaveRecognitionCheckpoint(t.Context(), *job, first, now); err != nil {
		t.Fatal(err)
	}
	prior, err := repo.LoadRecognitionCheckpoint(t.Context(), *job, checkpoint, now)
	if err != nil || prior == nil || prior.Phase != "recognition" {
		t.Fatal("lost first pass", err)
	}
	disagreed := first
	disagreed.Phase = "verification"
	disagreed.ErrorCode = "recognition_failed"
	if err := repo.SaveRecognitionCheckpoint(t.Context(), *job, disagreed, now); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.LoadRecognitionCheckpoint(t.Context(), *job, checkpoint, now); !errors.Is(err, onlinebulletins.ErrRecognition) {
		t.Fatal("unsafe restart after verification", err)
	}
	if err := repo.SaveRecognitionCheckpoint(context.Background(), *job, checkpoint, now); err != nil {
		t.Fatal(err)
	}
	saved, err := repo.LoadRecognitionCheckpoint(context.Background(), *job, checkpoint, now)
	if err != nil || saved == nil || saved.Phase != "verified" || saved.Result.Page != 1 || saved.Usage.InputTokens != 100 {
		t.Fatal("checkpoint not resumable", saved, err)
	}
	if err := repo.SaveRecognitionCheckpoint(context.Background(), *job, checkpoint, now); err != nil {
		t.Fatal("identical retry is not idempotent", err)
	}
	changed := checkpoint
	changed.Result.Page = 2
	if err := repo.SaveRecognitionCheckpoint(context.Background(), *job, changed, now); err == nil {
		t.Fatal("checkpoint overwritten")
	}
	changed = checkpoint
	changed.InputSHA256 = strings.Repeat("d", 64)
	if _, err := repo.LoadRecognitionCheckpoint(context.Background(), *job, changed, now); err == nil {
		t.Fatal("checkpoint reused for different input")
	}
	if err := repo.SaveRecognitionCheckpoint(context.Background(), *job, checkpoint, now.Add(2*time.Minute)); !errors.Is(err, onlinebulletins.ErrExtractionLease) {
		t.Fatal("expired lease saved checkpoint", err)
	}
	if _, err := db.Exec(`UPDATE hhc_web.bulletin_version SET pdf_asset_id='replacement' WHERE issue_id=$1`, job.Canonical.IssueID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.LoadRecognitionCheckpoint(context.Background(), *job, checkpoint, now); !errors.Is(err, onlinebulletins.ErrExtractionLease) {
		t.Fatal("replaced source resumed inference", err)
	}
}

func TestRecognitionLeaseBudgetDoesNotExtendLegacyJobs(t *testing.T) {
	for _, modern := range []bool{false, true} {
		t.Run(fmt.Sprint(modern), func(t *testing.T) {
			db := accessDB(t)
			now := time.Now().UTC()
			id := seedOnlineExtraction(t, db, now)
			if modern {
				if _, err := db.Exec(`UPDATE hhc_web.online_bulletin_extraction_job SET extractor_version=$2 WHERE id=$1`, id, onlinebulletins.RecognitionExtractorVersion()); err != nil {
					t.Fatal(err)
				}
			}
			job, err := New(db).ClaimOnlineBulletinExtraction(context.Background(), now, onlinebulletins.RecognitionJobTimeout, 3)
			if err != nil || job == nil {
				t.Fatal(err)
			}
			expected := 120 * time.Second
			if modern {
				expected = onlinebulletins.RecognitionJobTimeout
			}
			if delta := job.LeaseUntil.Sub(now); delta < expected-time.Millisecond || delta > expected+time.Millisecond {
				t.Fatal("wrong scoped lease", modern, delta)
			}
		})
	}
}

func TestRecognitionProducerCreatesNewFrozenJobFromLegacyFailure(t *testing.T) {
	db := accessDB(t)
	ctx := bulletinAuditContext()
	now := time.Now().UTC()
	old := seedOnlineExtraction(t, db, now)
	if _, err := db.Exec(`UPDATE hhc_web.online_bulletin_extraction_job SET status='failed' WHERE id=$1`, old); err != nil {
		t.Fatal(err)
	}
	var issue, document string
	if err := db.QueryRow(`SELECT issue_id::text,document_id::text FROM hhc_web.online_bulletin_extraction_job WHERE id=$1`, old).Scan(&issue, &document); err != nil {
		t.Fatal(err)
	}
	repo := New(db).WithLLMBulletinExtraction(true)
	queued, err := repo.QueueOnlineBulletinExtraction(ctx, issue, onlinebulletins.QueueExtractionInput{CanonicalVersion: 1, OnlineVersion: 1, SourceAssetID: "test-asset", SourceChecksum: strings.Repeat("a", 64), Retry: true}, postgresBulletinAuditActor, now)
	if err != nil || queued.Job.ID == old {
		t.Fatal("legacy failure did not become a fresh recognition job", err)
	}
	job, err := repo.ClaimOnlineBulletinExtraction(ctx, now, onlinebulletins.RecognitionJobTimeout, 3)
	if err != nil || job == nil || job.ExtractorVersion != onlinebulletins.RecognitionExtractorVersion() || job.TemplateSnapshot == nil || *job.TemplateSnapshot != onlinebulletins.ConversionTemplateSettings() || len(job.LearningRules) != 0 {
		t.Fatal("new job did not freeze current recognition input", job, err)
	}
	var authorizer string
	if err := db.QueryRow(`SELECT authorizer_id::text FROM hhc_web.online_bulletin_extraction_job WHERE id=$1`, job.ID).Scan(&authorizer); err != nil || authorizer != postgresBulletinAuditActor {
		t.Fatal("durable publication authorizer lost", err)
	}
}

func TestRecognitionSegmentKeepsWakeAndFailureBudget(t *testing.T) {
	repo, job, _, _ := progressFixture(t)
	ctx := t.Context()
	now := time.Now().UTC()
	for range 4 {
		if err := repo.FailOnlineBulletinExtraction(ctx, job, onlinebulletins.RecognitionYield, now, 1); err != nil {
			t.Fatal(err)
		}
		if err := repo.FailOnlineBulletinExtraction(ctx, job, onlinebulletins.RecognitionYield, now, 1); !errors.Is(err, onlinebulletins.ErrExtractionLease) {
			t.Fatal("old worker yielded twice", err)
		}
		next, err := repo.NextOnlineBulletinWork(ctx)
		if err != nil || !next.After(now) {
			t.Fatal("lost wake", next, err)
		}
		now = next.Add(time.Second)
		resumed, err := repo.ClaimOnlineBulletinExtraction(ctx, now, onlinebulletins.RecognitionJobTimeout, 1)
		if err != nil || resumed == nil || resumed.ID != job.ID || resumed.LeaseToken == job.LeaseToken || resumed.Attempts != 1 {
			t.Fatal("unexpected continuation", resumed, err)
		}
		job = *resumed
	}
	if err := repo.FailOnlineBulletinExtraction(ctx, job, "extraction_timeout", now, 1); err != nil {
		t.Fatal(err)
	}
	if next, err := repo.NextOnlineBulletinWork(ctx); err != nil || !next.IsZero() {
		t.Fatal("real failure limit bypassed", next, err)
	}
}

func TestRecognitionRetryPreservesVerifiedPrefix(t *testing.T) {
	for _, mode := range []string{"draft", "automatic", "verification", "changed", "protocol"} {
		t.Run(mode, func(t *testing.T) {
			repo, job, _, _ := progressFixture(t)
			repo.WithLLMBulletinExtraction(true).WithAutomaticBulletinExtraction(true)
			ctx := bulletinAuditContext()
			now := time.Now().UTC()
			if _, err := repo.db.Exec(`UPDATE hhc_web.online_bulletin_extraction_job SET requested_metadata=$2 WHERE id=$1`, job.ID, mustJSON(job.Canonical.Metadata)); err != nil {
				t.Fatal(err)
			}
			for i := 1; i <= 15; i++ {
				input, result := progressPage(t, job, i, nil)
				input.TotalPages = 20
				persistProgressCheckpoint(t, repo, job, input, result)
			}
			failure := onlinebulletins.RecognitionCheckpoint{Page: 16, Phase: "recognition", ErrorCode: "recognition_failed", Canonical: job.Canonical.Metadata, InputSHA256: strings.Repeat("b", 64), ProtocolSHA256: onlinebulletins.RecognitionProtocolSHA256(), Deployment: onlinebulletins.RecognitionDeployment, ModelVersion: onlinebulletins.RecognitionModelVersion, Usage: onlinebulletins.RecognitionUsage{Requests: 1}}
			if mode == "verification" {
				failure.Phase = "verification"
			}
			if err := repo.SaveRecognitionCheckpoint(ctx, job, failure, now); err != nil {
				t.Fatal(err)
			}
			if err := repo.FailOnlineBulletinExtraction(ctx, job, "recognition_failed", now, 1); err != nil {
				t.Fatal(err)
			}
			expected := 15
			switch mode {
			case "changed":
				if _, err := repo.db.Exec(`UPDATE hhc_web.bulletin_version SET title='changed' WHERE issue_id=$1`, job.Canonical.IssueID); err != nil {
					t.Fatal(err)
				}
				expected = 0
			case "protocol":
				if _, err := repo.db.Exec(`UPDATE hhc_web.online_bulletin_recognition_checkpoint SET protocol_sha256=repeat('d',64) WHERE job_id=$1 AND source_page=3`, job.ID); err != nil {
					t.Fatal(err)
				}
				expected = 2
			}
			input := onlinebulletins.QueueExtractionInput{CanonicalVersion: 1, OnlineVersion: 1, SourceAssetID: job.SourceAssetID, SourceChecksum: job.SourceAssetChecksum, Retry: true, AutoPublish: mode == "automatic"}
			type outcome struct {
				id  string
				err error
			}
			out := make(chan outcome, 2)
			for range 2 {
				go func() {
					q, err := repo.QueueOnlineBulletinExtraction(ctx, job.Canonical.IssueID, input, postgresBulletinAuditActor, now)
					out <- outcome{q.Job.ID, err}
				}()
			}
			a, b := <-out, <-out
			if a.err != nil {
				a, b = b, a
			}
			if a.err != nil || a.id == "" || a.id == job.ID || !errors.Is(b.err, bulletins.ErrPrecondition) {
				t.Fatal("duplicate or missing job", a, b)
			}
			var copied, original int
			if err := repo.db.QueryRow(`SELECT count(*) FILTER(WHERE job_id=$1),count(*) FILTER(WHERE job_id=$2) FROM hhc_web.online_bulletin_recognition_checkpoint WHERE job_id IN ($1,$2)`, a.id, job.ID).Scan(&copied, &original); err != nil || copied != expected || original != 16 {
				t.Fatal(copied, original, err)
			}
			resumed, err := repo.ClaimOnlineBulletinExtraction(ctx, now, onlinebulletins.RecognitionJobTimeout, 3)
			if err != nil || resumed == nil || resumed.ID != a.id {
				t.Fatal("claim retry", err)
			}
			if mode != "changed" {
				first, _ := progressPage(t, job, 1, nil)
				first.TotalPages = 20
				key := failure
				key.Page = 1
				key.InputSHA256 = fmt.Sprintf("%x", sha256.Sum256(mustJSON(first)))
				if c, err := repo.LoadRecognitionCheckpoint(ctx, *resumed, key, now); err != nil || c == nil || c.Phase != "verified" {
					t.Fatal("verified first page unusable", err)
				}
			}
			if c, err := repo.LoadRecognitionCheckpoint(ctx, *resumed, failure, now); err != nil || c != nil {
				t.Fatal("failed page copied", c, err)
			}
		})
	}
}

func TestRecognitionPublicationResumeKeepsPrefixAndOriginalReceipt(t *testing.T) {
	repo, job, _, _ := progressFixture(t)
	repo.WithAudit(NewAuditOutbox(repo.db)).WithLLMBulletinExtraction(true).WithAutomaticBulletinExtraction(true).WithExplicitOnlinePublication(true)
	ctx := bulletinAuditContext()
	now := time.Now().UTC()
	issue := job.Canonical.IssueID
	input, result := progressPage(t, job, 1, nil)
	persistProgressCheckpoint(t, repo, job, input, result)
	failure := onlinebulletins.RecognitionCheckpoint{Page: 2, Phase: "recognition", ErrorCode: "recognition_failed", Canonical: job.Canonical.Metadata, InputSHA256: strings.Repeat("b", 64), ProtocolSHA256: onlinebulletins.RecognitionProtocolSHA256(), Deployment: onlinebulletins.RecognitionDeployment, ModelVersion: onlinebulletins.RecognitionModelVersion, Usage: onlinebulletins.RecognitionUsage{Requests: 1}}
	if err := repo.SaveRecognitionCheckpoint(ctx, job, failure, now); err != nil {
		t.Fatal(err)
	}
	if err := repo.FailOnlineBulletinExtraction(ctx, job, "recognition_failed", now, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.db.Exec(`UPDATE hhc_web.bulletin_version SET auto_publish=true,auto_publish_request='original',verified_pdf_asset_id=pdf_asset_id WHERE issue_id=$1`, issue); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.db.Exec(`UPDATE hhc_web.online_bulletin_extraction_job SET requested_metadata=$2,auto_publish=true,authorizer_id=$3,authorizer_request_id='original' WHERE id=$1`, job.ID, mustJSON(job.Canonical.Metadata), postgresBulletinAuditActor); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		receipt, err := repo.UpdateBulletinPublication(ctx, issue, 1, bulletins.PublicationUpdateInput{}, "resume-page", postgresBulletinAuditActor, now)
		if err != nil || receipt.Outcome.Status != "preparing" {
			t.Fatal(receipt.Outcome, err)
		}
	}
	resumed, err := repo.ClaimOnlineBulletinExtraction(ctx, now, onlinebulletins.RecognitionJobTimeout, 3)
	if err != nil || resumed == nil || resumed.ID == job.ID {
		t.Fatal("expected a fresh recovery job", err)
	}
	var ok bool
	if err := repo.db.QueryRow(`SELECT old.superseded AND old.authorizer_request_id='original' AND j.auto_publish
	 AND j.publication_intent_id=v.online_intent_id AND j.authorizer_request_id=v.auto_publish_request
	 AND (SELECT count(*) FROM hhc_web.online_bulletin_recognition_checkpoint WHERE job_id=j.id)=1
	 AND EXISTS(SELECT 1 FROM hhc_web.online_bulletin_recognition_checkpoint WHERE job_id=j.id AND source_page=1 AND phase='verified')
	 FROM hhc_web.online_bulletin_extraction_job old,hhc_web.online_bulletin_extraction_job j,hhc_web.bulletin_version v
	 WHERE old.id=$1 AND j.id=$2 AND v.issue_id=j.issue_id AND v.locale=j.content_locale AND v.series=j.series`, job.ID, resumed.ID).Scan(&ok); err != nil || !ok {
		t.Fatal("publication authority or checkpoint lost", err)
	}
}
