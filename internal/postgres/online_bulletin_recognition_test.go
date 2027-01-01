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
	checkpoint := onlinebulletins.RecognitionCheckpoint{Canonical: job.Canonical.Metadata, Page: 1, Phase: "verified", InputSHA256: strings.Repeat("b", 64), ProtocolSHA256: onlinebulletins.RecognitionProtocolSHA256(), Deployment: onlinebulletins.RecognitionDeployment, ModelVersion: onlinebulletins.RecognitionModelVersion, Result: onlinebulletins.RecognitionResult{SemanticSHA256: strings.Repeat("d", 64), Page: 1, Blocks: []onlinebulletins.RecognitionBlock{}, UnassignedIDs: []string{}}, Usage: onlinebulletins.RecognitionUsage{Model: "hhc-bulletin-ai", InputTokens: 100, OutputTokens: 20}}
	checkpoint.Usage.Requests = 1
	checkpoint.TotalUsage = checkpoint.Usage
	checkpoint.TotalUsage.Requests = 2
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
	timedOut := failed
	timedOut.Page, timedOut.Result.Page, timedOut.Phase, timedOut.ErrorCode = 3, 3, "verification", "extraction_timeout"
	if err := repo.SaveRecognitionCheckpoint(t.Context(), *job, timedOut, now); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.LoadRecognitionCheckpoint(t.Context(), *job, timedOut, now); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("timeout checkpoint changed failure class", err)
	}
	badProof := checkpoint
	badProof.Page, badProof.Result.Page, badProof.TotalUsage.Requests = 4, 4, 3
	if err := repo.SaveRecognitionCheckpoint(t.Context(), *job, badProof, now); !errors.Is(err, onlinebulletins.ErrExtractionJob) {
		t.Fatal("three-read verified receipt persisted", err)
	}
	old := checkpoint
	old.ProtocolSHA256 = "e660843c5b343f9ffdea65f369f14f59c39785a687448644af9e897eedc60787"
	if err := repo.SaveRecognitionCheckpoint(t.Context(), *job, old, now); !errors.Is(err, onlinebulletins.ErrExtractionJob) {
		t.Fatal("obsolete protocol persisted", err)
	}
	if _, err := repo.LoadRecognitionCheckpoint(t.Context(), *job, old, now); !errors.Is(err, onlinebulletins.ErrExtractionJob) {
		t.Fatal("obsolete protocol loaded", err)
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
				input, result := progressPage(t, job, i, 20, nil)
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
				first, _ := progressPage(t, job, 1, 20, nil)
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
	for _, code := range []string{"recognition_failed", "extraction_timeout", "attempt_limit", onlinebulletins.RecognitionAttemptPending} {
		t.Run(code, func(t *testing.T) {
			repo, job, _, _ := progressFixture(t)
			repo.WithAudit(NewAuditOutbox(repo.db)).WithLLMBulletinExtraction(true).WithAutomaticBulletinExtraction(true).WithExplicitOnlinePublication(true)
			ctx := bulletinAuditContext()
			now := time.Now().UTC()
			issue := job.Canonical.IssueID
			input, result := progressPage(t, job, 1, 4, nil)
			persistProgressCheckpoint(t, repo, job, input, result)
			failure := onlinebulletins.RecognitionCheckpoint{Page: 2, Phase: "verification", ErrorCode: "extraction_timeout", Canonical: job.Canonical.Metadata, InputSHA256: strings.Repeat("b", 64), ProtocolSHA256: onlinebulletins.RecognitionProtocolSHA256(), Deployment: onlinebulletins.RecognitionDeployment, ModelVersion: onlinebulletins.RecognitionModelVersion, Usage: onlinebulletins.RecognitionUsage{Requests: 1}}
			if code == "recognition_failed" {
				failure.ErrorCode = code
			}
			if code == onlinebulletins.RecognitionAttemptPending {
				failure.Phase, failure.ErrorCode, failure.Usage = "recognition", code, onlinebulletins.RecognitionUsage{}
			}
			if err := repo.SaveRecognitionCheckpoint(ctx, job, failure, now); err != nil {
				t.Fatal(err)
			}
			if _, err := repo.db.Exec(`UPDATE hhc_web.bulletin_version SET auto_publish=true,auto_publish_request='original',verified_pdf_asset_id=pdf_asset_id WHERE issue_id=$1`, issue); err != nil {
				t.Fatal(err)
			}
			if _, err := repo.db.Exec(`UPDATE hhc_web.online_bulletin_extraction_job SET requested_metadata=$2,auto_publish=true,authorizer_id=$3,authorizer_request_id='original' WHERE id=$1`, job.ID, mustJSON(job.Canonical.Metadata), postgresBulletinAuditActor); err != nil {
				t.Fatal(err)
			}
			oldID := job.ID
			limit := 1
			if code == "extraction_timeout" {
				limit = 3
			}
			failureCode := code
			if code == onlinebulletins.RecognitionAttemptPending {
				failureCode = "recognition_failed"
			}
			for attempt := 1; attempt <= limit; attempt++ {
				if err := repo.FailOnlineBulletinExtraction(ctx, job, failureCode, now, limit); err != nil {
					t.Fatal(err)
				}
				if attempt < limit {
					now = now.Add(time.Minute + time.Second)
					next, err := repo.ClaimOnlineBulletinExtraction(ctx, now, onlinebulletins.RecognitionJobTimeout, limit)
					if err != nil || next == nil || next.ID != oldID || next.Attempts != attempt+1 {
						t.Fatal("lost original bounded retry", next, err)
					}
					job = *next
					if _, err := repo.LoadRecognitionCheckpoint(ctx, job, failure, now); !errors.Is(err, context.DeadlineExceeded) {
						t.Fatal("ambiguous attempt replayed", err)
					}
				}
			}
			if next, err := repo.ClaimOnlineBulletinExtraction(ctx, now.Add(2*time.Minute), onlinebulletins.RecognitionJobTimeout, limit); err != nil || next != nil {
				t.Fatal("automatically restarted exhausted attempt", next, err)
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
			if err := repo.db.QueryRow(`SELECT old.superseded AND old.authorizer_request_id='original' AND old.attempts=$3 AND j.auto_publish
	 AND j.publication_intent_id=v.online_intent_id AND j.authorizer_request_id=v.auto_publish_request
	 AND (SELECT count(*) FROM hhc_web.online_bulletin_recognition_checkpoint WHERE job_id=j.id)=1
	 AND EXISTS(SELECT 1 FROM hhc_web.online_bulletin_recognition_checkpoint WHERE job_id=j.id AND source_page=1 AND phase='verified')
	 FROM hhc_web.online_bulletin_extraction_job old,hhc_web.online_bulletin_extraction_job j,hhc_web.bulletin_version v
	 WHERE old.id=$1 AND j.id=$2 AND v.issue_id=j.issue_id AND v.locale=j.content_locale AND v.series=j.series`, job.ID, resumed.ID, limit).Scan(&ok); err != nil || !ok {
				t.Fatal("publication authority or checkpoint lost", err)
			}

			if saved, err := repo.LoadRecognitionCheckpoint(ctx, *resumed, failure, now); err != nil || saved != nil {
				t.Fatal("timed-out checkpoint replayed", saved, err)
			}
		})
	}
}

func TestRecognitionAttemptReservation(t *testing.T) {
	repo, job, _, _ := progressFixture(t)
	ctx := t.Context()
	now := time.Now().UTC()
	key := onlinebulletins.RecognitionCheckpoint{Page: 1, Phase: "recognition", Canonical: job.Canonical.Metadata, InputSHA256: strings.Repeat("b", 64), ProtocolSHA256: onlinebulletins.RecognitionProtocolSHA256(), Deployment: onlinebulletins.RecognitionDeployment, ModelVersion: onlinebulletins.RecognitionModelVersion}
	if saved, err := repo.LoadRecognitionCheckpoint(ctx, job, key, now); err != nil || saved != nil {
		t.Fatal("unsent page must be available", saved, err)
	}
	pending := key
	pending.ErrorCode = onlinebulletins.RecognitionAttemptPending
	outcomes := make(chan error, 2)
	for range 2 {
		go func() { outcomes <- repo.SaveRecognitionCheckpoint(ctx, job, pending, now) }()
	}
	var claims int
	for range 2 {
		if err := <-outcomes; err == nil {
			claims++
		} else if !errors.Is(err, onlinebulletins.ErrRecognition) {
			t.Fatal(err)
		}
	}
	if claims != 1 {
		t.Fatalf("same-lease concurrent paid claims=%d", claims)
	}
	if _, err := repo.LoadRecognitionCheckpoint(ctx, job, key, now); !errors.Is(err, onlinebulletins.ErrRecognition) {
		t.Fatalf("unknown attempt resumed: %v", err)
	}
	first := key
	first.Result.Page = 1
	first.Usage = onlinebulletins.RecognitionUsage{Requests: 1, Model: onlinebulletins.RecognitionDeployment}
	first.TotalUsage = first.Usage
	if err := repo.SaveRecognitionCheckpoint(ctx, job, first, now); err != nil {
		t.Fatal(err)
	}
	if saved, err := repo.LoadRecognitionCheckpoint(ctx, job, key, now); err != nil || saved == nil || saved.TotalUsage.Requests != 1 {
		t.Fatal("confirmed first attempt not resumable", saved, err)
	}
	pending.Phase, pending.TotalUsage = "verification", first.TotalUsage
	if err := repo.SaveRecognitionCheckpoint(ctx, job, pending, now); err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveRecognitionCheckpoint(ctx, job, pending, now); !errors.Is(err, onlinebulletins.ErrRecognition) {
		t.Fatal("duplicate verification reservation", err)
	}
	if _, err := repo.LoadRecognitionCheckpoint(ctx, job, key, now); !errors.Is(err, onlinebulletins.ErrRecognition) {
		t.Fatal("unknown verification resumed", err)
	}
	verified := first
	verified.Phase, verified.TotalUsage.Requests = "verified", 2
	verified.Result.SemanticSHA256 = strings.Repeat("d", 64)
	if err := repo.SaveRecognitionCheckpoint(ctx, job, verified, now); err != nil {
		t.Fatal(err)
	}
	if saved, err := repo.LoadRecognitionCheckpoint(ctx, job, key, now); err != nil || saved == nil || saved.Phase != "verified" || saved.TotalUsage.Requests != 2 {
		t.Fatal("confirmed verification not reusable", saved, err)
	}
	if err := repo.SaveRecognitionCheckpoint(ctx, job, pending, now); !errors.Is(err, onlinebulletins.ErrRecognition) {
		t.Fatal("verified page reserved again", err)
	}
	var rows int
	if err := repo.db.QueryRow(`SELECT count(*) FROM hhc_web.online_bulletin_recognition_checkpoint WHERE job_id=$1 AND source_page=1`, job.ID).Scan(&rows); err != nil || rows != 2 {
		t.Fatal("attempt accounting", rows, err)
	}
}

func TestUnconfirmedSourceRequiresExplicitRetry(t *testing.T) {
	for _, stage := range []string{"recognition-active", "recognition-failed", "semantic-active", "semantic-failed"} {
		t.Run(stage, func(t *testing.T) {
			ctx, now := bulletinAuditContext(), time.Now().UTC()
			var repo *Repository
			var job onlinebulletins.ExtractionJob
			if strings.HasPrefix(stage, "recognition") {
				repo, job, _, _ = progressFixture(t)
				repo.WithAudit(NewAuditOutbox(repo.db))
				if _, err := repo.db.Exec(`UPDATE hhc_web.online_bulletin_extraction_job SET requested_metadata=$2,auto_publish=true,authorizer_id=$3,authorizer_request_id='original' WHERE id=$1`, job.ID, mustJSON(job.Canonical.Metadata), postgresBulletinAuditActor); err != nil {
					t.Fatal(err)
				}
				if _, err := repo.db.Exec(`UPDATE hhc_web.bulletin_version SET auto_publish=true,auto_publish_request='original' WHERE issue_id=$1`, job.Canonical.IssueID); err != nil {
					t.Fatal(err)
				}
				first, result := progressPage(t, job, 1, 4, nil)
				persistProgressCheckpoint(t, repo, job, first, result)
				marker := onlinebulletins.RecognitionCheckpoint{Page: 2, Phase: "recognition", ErrorCode: onlinebulletins.RecognitionAttemptPending, Canonical: job.Canonical.Metadata, InputSHA256: strings.Repeat("b", 64), ProtocolSHA256: onlinebulletins.RecognitionProtocolSHA256(), Deployment: onlinebulletins.RecognitionDeployment, ModelVersion: onlinebulletins.RecognitionModelVersion}
				if err := repo.SaveRecognitionCheckpoint(ctx, job, marker, now); err != nil {
					t.Fatal(err)
				}
				if stage == "recognition-failed" {
					if err := repo.FailOnlineBulletinExtraction(ctx, job, "recognition_failed", now, 1); err != nil {
						t.Fatal(err)
					}
				}
			} else {
				repo, job = seedAutomaticUpdate(t, accessDB(t), now)
				u, err := repo.ClaimOnlineBulletinUpdate(ctx, now, time.Minute, 3)
				if err != nil || u == nil {
					t.Fatal(u, err)
				}
				hash, err := onlinebulletins.UpdateInputSHA256(u.Input)
				if err != nil {
					t.Fatal(err)
				}
				marker := onlinebulletins.UpdateAttempt{InputSHA256: hash, ProtocolSHA256: onlinebulletins.UpdateProtocolSHA256(), ErrorCode: onlinebulletins.UpdateAttemptPending}
				if err = repo.SaveReservedOnlineBulletinUpdateAttempt(ctx, *u, 0, marker, now); err != nil {
					t.Fatal(err)
				}
				if stage == "semantic-failed" {
					if err = repo.FailOnlineBulletinUpdate(ctx, *u, "provider_unavailable", now, 3); err != nil {
						t.Fatal(err)
					}
				}
			}
			repo.WithLLMBulletinExtraction(true).WithAutomaticBulletinExtraction(true).WithExplicitOnlinePublication(true)
			var input onlinebulletins.QueueExtractionInput
			input.SourceAssetID, input.SourceChecksum, input.AutoPublish = job.SourceAssetID, job.SourceAssetChecksum, true
			if err := repo.db.QueryRow(`SELECT i.version,d.version FROM hhc_web.bulletin_issue i JOIN hhc_web.online_bulletin_document d ON d.issue_id=i.id WHERE d.id=$1`, job.DocumentID).Scan(&input.CanonicalVersion, &input.OnlineVersion); err != nil {
				t.Fatal(err)
			}
			var original string
			if err := repo.db.QueryRow(`SELECT authorizer_request_id FROM hhc_web.online_bulletin_extraction_job WHERE id=$1`, job.ID).Scan(&original); err != nil {
				t.Fatal(err)
			}
			if result, err := repo.QueueOnlineBulletinExtraction(ctx, job.Canonical.IssueID, input, postgresBulletinAuditActor, now); !errors.Is(err, bulletins.ErrConflict) {
				t.Fatalf("default new authorization repurchases unknown page: %+v %v", result, err)
			}
			var count int
			var retained bool
			if err := repo.db.QueryRow(`SELECT count(*),bool_and(NOT superseded AND authorizer_request_id=$2) FROM hhc_web.online_bulletin_extraction_job WHERE document_id=$1`, job.DocumentID, original).Scan(&count, &retained); err != nil || count != 1 || !retained {
				t.Fatal("original authorization changed", count, retained, err)
			}
			if stage == "recognition-failed" {
				input.AutoPublish = false
				if result, err := repo.QueueOnlineBulletinExtraction(ctx, job.Canonical.IssueID, input, postgresBulletinAuditActor, now); err != nil || result.Job.ID != job.ID {
					t.Fatal("draft request restarted paid work", result, err)
				}
				input.Retry = true
				if result, err := repo.QueueOnlineBulletinExtraction(ctx, job.Canonical.IssueID, input, postgresBulletinAuditActor, now); err != nil || result.Job.ID == job.ID {
					t.Fatal("explicit retry unavailable", result, err)
				} else {
					if err = repo.db.QueryRow(`SELECT count(*) FROM hhc_web.online_bulletin_recognition_checkpoint WHERE job_id=$1 AND phase='verified'`, result.Job.ID).Scan(&count); err != nil || count != 1 {
						t.Fatal("verified prefix lost", count, err)
					}
				}
			}
		})
	}
}
