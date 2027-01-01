package postgres

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/auditclient"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/bulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/platform"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/publication"
)

func TestScannedUploadSchedulesPDFBeforeRecognitionAndReplayIsIdempotent(t *testing.T) {
	db := accessDB(t)
	now := time.Now().UTC()
	repo, source := seedOnlineLayout(t, db, now)
	repo.WithAutomaticBulletinExtraction(true).WithLLMBulletinExtraction(true).WithExplicitOnlinePublication(true)
	ctx := bulletinAuditContext()
	issue, err := repo.PutVersion(ctx, source.Canonical.IssueID, 1, bulletins.PutVersionInput{Series: "general", Locale: "zh-Hant", Title: "Weekly", Subtitle: "Sunday", PDFAssetID: "independent-source", PDFFileName: "weekly.pdf", AutoPublish: true}, postgresBulletinAuditActor, now)
	if err != nil {
		t.Fatal(err)
	}
	event := claimUploadRequest(t, repo, issue.ID, now)
	for range 2 {
		if err = repo.CompleteOnlineExtractionRequest(context.Background(), event, source.SourceAssetChecksum, now); err != nil {
			t.Fatal(err)
		}
	}
	var workflows, epochs int
	if err = db.QueryRow("SELECT (SELECT count(*) FROM hhc_web.publication_workflow WHERE resource_id=$1 AND workflow_type='bulletin_publish'),(SELECT count(*) FROM hhc_web.online_bulletin_publication_intent WHERE issue_id=$1)", issue.ID).Scan(&workflows, &epochs); err != nil || workflows != 1 || epochs != 1 {
		t.Fatal(workflows, epochs, err)
	}
}

// Use the same verified semantic and measured-layout fixture as qualified
// recovery. Both publication paths still execute their normal commit routines.
func TestIndependentReleaseOrderAndNotification(t *testing.T) {
	for _, order := range []string{"ambiguous_body_heading", "unknown_font_role", "retry-pdf-with-review", "retry-pdf-old-review", "pdf-first", "online-first", "concurrent", "cancel-after-claim", "pdf-only-after-online-failure", "retry-pdf-after-online", "online-after-pdf-failure", "manual-online-first", "recovery-first"} {
		for _, notify := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/notify=%t", order, notify), func(t *testing.T) {
				var findings []onlinebulletins.ReviewIssue
				if order == "ambiguous_body_heading" || order == "unknown_font_role" {
					findings = []onlinebulletins.ReviewIssue{{Code: order, ComponentID: "body", Blocking: true}}
				} else if order == "retry-pdf-with-review" || order == "retry-pdf-old-review" {
					findings = []onlinebulletins.ReviewIssue{{Code: "ambiguous_body_heading", ComponentID: "body", Blocking: true}}
				}
				repo, source, state, now := prepareRecoverableBulletin(t, findings...)
				issue := state.IssueID
				ctx := auditclient.WithProvenance(context.Background(), postgresBulletinAuditActor, "autopilot-test")
				tx, err := repo.db.BeginTx(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback()
				if _, err = tx.Exec(`DELETE FROM hhc_web.bulletin_published_version WHERE issue_id=$1`, issue); err != nil {
					t.Fatal(err)
				}
				if _, err = tx.Exec(`UPDATE hhc_web.bulletin_version SET status='draft',auto_publish=true,auto_notify=$2,verified_pdf_asset_id=pdf_asset_id WHERE issue_id=$1`, issue, notify); err != nil {
					t.Fatal(err)
				}
				if err = repo.changeBulletinIntent(ctx, tx, issue, "general", "zh-Hant", "authorized", "automatic_authorized", postgresBulletinAuditActor, now, ""); err != nil {
					t.Fatal(err)
				}
				if _, err = tx.Exec(`UPDATE hhc_web.online_bulletin_extraction_job e SET publication_intent_id=v.online_intent_id,publication_intent_epoch=v.online_intent_epoch FROM hhc_web.bulletin_version v WHERE e.id=$1 AND e.issue_id=v.issue_id`, source.ID); err != nil {
					t.Fatal(err)
				}
				if err = tx.Commit(); err != nil {
					t.Fatal(err)
				}
				if progressed, err := repo.AutoPublishNextRecognition(ctx, now); err != nil || !progressed {
					t.Fatal("schedule PDF", progressed, err)
				}
				var event publication.Event
				event.EventType, event.AggregateID = "bulletin.publish.ensure_asset", issue
				if err = repo.db.QueryRow(`UPDATE hhc_web.outbox_event SET status='processing',attempts=1,claimed_until=$2 WHERE aggregate_id=$1 AND event_type='bulletin.publish.ensure_asset' RETURNING id::text,payload_json,aggregate_version,attempts,claimed_until`, issue, now.Add(time.Minute)).Scan(&event.ID, &event.Payload, &event.AggregateVersion, &event.Attempts, &event.ClaimedUntil); err != nil {
					t.Fatal(err)
				}
				pdf := func() error { return repo.CompletePublish(ctx, event, "", "", now) }
				online := func() error {
					ok, err := repo.AutoPublishNextRecognition(ctx, now)
					if err == nil && !ok {
						return fmt.Errorf("online did not progress")
					}
					return err
				}
				counts := func(pdf, online, g0 int) {
					t.Helper()
					var a, b, c int
					if err := repo.db.QueryRow(`SELECT (SELECT count(*) FROM hhc_web.bulletin_published_version WHERE issue_id=$1),(SELECT count(*) FROM hhc_web.online_bulletin_publication p JOIN hhc_web.online_bulletin_document d ON d.id=p.document_id WHERE d.issue_id=$1),(SELECT count(*) FROM hhc_web.outbox_event WHERE aggregate_id=$1 AND event_type='bulletin.notification.submit')`, issue).Scan(&a, &b, &c); err != nil || a != pdf || b != online || c != g0 {
						t.Fatalf("got PDF %d online %d g0 %d, want %d/%d/%d: %v", a, b, c, pdf, online, g0, err)
					}
				}
				n := 0
				if notify {
					n = 1
				}
				switch order {
				case "ambiguous_body_heading", "unknown_font_role":
					if err = pdf(); err != nil {
						t.Fatal(err)
					}
					progressed, publishErr := repo.AutoPublishNextRecognition(ctx, now)
					if publishErr != nil {
						t.Fatal(publishErr)
					}
					var pubs int
					if err = repo.db.QueryRow(`SELECT count(*) FROM hhc_web.online_bulletin_publication WHERE document_id=$1`, state.DocumentID).Scan(&pubs); err != nil {
						t.Fatal(err)
					}
					if len(state.Local.ReviewIssues) != 1 || state.Local.ReviewIssues[0].Code != order || !state.Local.ReviewIssues[0].Blocking || pubs != 0 || progressed {
						t.Errorf("human block lost: local=%v pubs=%d progressed=%t", state.Local.ReviewIssues, pubs, progressed)
					}
					if pubs != 0 {
						return
					}
					counts(1, 0, n)
					current, err := repo.OnlineBulletinState(ctx, issue, "general", "zh-Hant")
					if err != nil {
						t.Fatal(err)
					}
					outcome, err := repo.BulletinPublicationOutcome(ctx, issue)
					if err != nil || outcome.Status != "needs_attention" || outcome.NextAction != "review" {
						t.Fatalf("review not visible: %+v %v", outcome, err)
					}
					manualCtx := auditclient.WithProvenance(context.Background(), postgresBulletinAuditActor, "explicit-human-review")
					confirm := onlinebulletins.ConfirmInput{CanonicalVersion: current.CanonicalVersion, OnlineVersion: current.Version, Revision: current.Local.Revision, LayoutValidationHash: current.Local.Document.LayoutManifest.LayoutValidationHash, PageCount: len(current.Local.Document.Pages), AcceptedIssues: []onlinebulletins.ReviewIssue{}}
					if _, err = repo.ConfirmOnlineBulletin(manualCtx, issue, "general", "zh-Hant", confirm, postgresBulletinAuditActor, now); !errors.Is(err, bulletins.ErrConflict) {
						t.Fatal("empty acceptance bypassed review", err)
					}
					if _, err = repo.RecoverOnlineBulletinPublication(manualCtx, issue, onlinebulletins.RecoveryInput{CanonicalVersion: current.CanonicalVersion, OnlineVersion: current.Version, Revision: current.Local.Revision, LayoutValidationHash: confirm.LayoutValidationHash}, "review-recovery", postgresBulletinAuditActor, now); err == nil {
						t.Fatal("qualified recovery bypassed review")
					}
					confirm.AcceptedIssues = current.Local.ReviewIssues
					confirmed, err := repo.ConfirmOnlineBulletin(manualCtx, issue, "general", "zh-Hant", confirm, postgresBulletinAuditActor, now)
					if err != nil {
						t.Fatal("explicit review failed", err)
					}
					if _, err = repo.PublishOnlineBulletin(manualCtx, issue, "general", "zh-Hant", onlinebulletins.PublishInput{CanonicalVersion: current.CanonicalVersion, OnlineVersion: confirmed.Version, Revision: confirm.Revision}, postgresBulletinAuditActor, now); err != nil {
						t.Fatal("manual publish after review", err)
					}
					counts(1, 1, n)
					return
				case "cancel-after-claim":
					tx, err := repo.db.BeginTx(ctx, nil)
					if err != nil {
						t.Fatal(err)
					}
					defer tx.Rollback()
					if err = repo.setAutomaticBulletinIntentReason(ctx, tx, issue, "general", "zh-Hant", false, false, postgresBulletinAuditActor, now, "explicit_draft"); err != nil {
						t.Fatal(err)
					}
					if err = tx.Commit(); err != nil {
						t.Fatal(err)
					}
					if err = pdf(); !errors.Is(err, publication.ErrStalePublication) {
						t.Fatal("revoked claim", err)
					}
					counts(0, 0, 0)
					return
				case "pdf-only-after-online-failure":
					tx, err := repo.db.BeginTx(ctx, nil)
					if err != nil {
						t.Fatal(err)
					}
					defer tx.Rollback()
					if err = repo.recordBulletinJobFailure(ctx, tx, source.ID, now); err != nil {
						t.Fatal(err)
					}
					if err = tx.Commit(); err != nil {
						t.Fatal(err)
					}
					if err = pdf(); err != nil {
						t.Fatal(err)
					}
					counts(1, 0, n)
					return
				case "pdf-first":
					if err = pdf(); err != nil {
						t.Fatal(err)
					}
					counts(1, 0, n)
					if err = online(); err != nil {
						t.Fatal(err)
					}
				case "online-first":
					if err = online(); err != nil {
						t.Fatal(err)
					}
					counts(0, 1, 0)
					if err = pdf(); err != nil {
						t.Fatal(err)
					}
				case "manual-online-first", "recovery-first":
					current, err := repo.OnlineBulletinState(ctx, issue, "general", "zh-Hant")
					if err != nil {
						t.Fatal(err)
					}
					revision := current.Local.Revision
					proof := current.Local.Document.LayoutManifest.LayoutValidationHash
					if order == "recovery-first" {
						_, err = repo.RecoverOnlineBulletinPublication(ctx, issue, onlinebulletins.RecoveryInput{CanonicalVersion: current.CanonicalVersion, OnlineVersion: current.Version, Revision: revision, LayoutValidationHash: proof}, "recover-independent-"+issue, postgresBulletinAuditActor, now)
					} else {
						var confirmed onlinebulletins.ConfirmedRevision
						confirmed, err = repo.ConfirmOnlineBulletin(ctx, issue, "general", "zh-Hant", onlinebulletins.ConfirmInput{CanonicalVersion: current.CanonicalVersion, OnlineVersion: current.Version, Revision: revision, PageCount: len(current.Local.Document.Pages), LayoutValidationHash: proof, AcceptedIssues: []onlinebulletins.ReviewIssue{}}, postgresBulletinAuditActor, now)
						if err == nil {
							_, err = repo.PublishOnlineBulletin(ctx, issue, "general", "zh-Hant", onlinebulletins.PublishInput{CanonicalVersion: current.CanonicalVersion, OnlineVersion: confirmed.Version, Revision: revision}, postgresBulletinAuditActor, now)
						}
					}
					if err != nil {
						t.Fatal(err)
					}
					counts(0, 1, 0)
					if err = pdf(); err != nil {
						t.Fatal(err)
					}
				case "online-after-pdf-failure":
					if err = repo.FailPublish(ctx, event, source.SourceAssetID, "", "temporary_failure", now); err != nil {
						t.Fatal(err)
					}
					if err = online(); err != nil {
						t.Fatal(err)
					}
					counts(0, 1, 0)
					return
				case "retry-pdf-after-online", "retry-pdf-with-review", "retry-pdf-old-review":
					review := order != "retry-pdf-after-online"
					if !review {
						if err = online(); err != nil {
							t.Fatal(err)
						}
					}
					if err = repo.FailPublish(ctx, event, source.SourceAssetID, "", "temporary_failure", now); err != nil {
						t.Fatal(err)
					}
					if review {
						counts(0, 0, 0)
					} else {
						counts(0, 1, 0)
					}
					if order == "retry-pdf-old-review" {
						if _, err = repo.db.Exec(`UPDATE hhc_web.online_bulletin_extraction_job SET extractor_version='azure-bulletin-v1-aaaaaaaaaaaaaaaa' WHERE id=$1`, source.ID); err != nil {
							t.Fatal(err)
						}
					}
					retryActor := platform.NewID()
					retryCtx := auditclient.WithProvenance(context.Background(), retryActor, "retry-independent-pdf")
					var intent string
					if err = repo.db.QueryRow(`SELECT online_intent_id::text FROM hhc_web.bulletin_version WHERE issue_id=$1 AND series='general' AND locale='zh-Hant'`, issue).Scan(&intent); err != nil {
						t.Fatal(err)
					}
					failedEvent := event
					repo.WithAutomaticBulletinExtraction(true)
					state, err := repo.BulletinPublicationOutcome(retryCtx, issue)
					if err != nil || state.NextAction != "resume" {
						t.Fatal("retry state", state, err)
					}
					for range 2 {
						if _, err = repo.UpdateBulletinPublication(retryCtx, issue, event.AggregateVersion, bulletins.PublicationUpdateInput{CommandToken: state.CommandToken}, "retry-pdf", retryActor, now); err != nil {
							t.Fatal("retry", err)
						}
					}
					var isolated bool
					if err = repo.db.QueryRow(`SELECT v.online_intent_id=$2 AND e.publication_intent_id=$2 AND e.authorizer_request_id=v.auto_publish_request
						AND (SELECT count(*) FROM hhc_web.publication_workflow WHERE resource_id=v.issue_id AND workflow_type='bulletin_publish')=2
						AND EXISTS(SELECT 1 FROM hhc_web.publication_workflow w WHERE w.id=b.pdf_workflow_id AND w.created_by=$3)
						FROM hhc_web.bulletin_version v JOIN hhc_web.bulletin_independent_release b ON b.intent_id=v.online_intent_id
						JOIN hhc_web.online_bulletin_extraction_job e ON e.id=$4 WHERE v.issue_id=$1 AND v.series='general' AND v.locale='zh-Hant'`, issue, intent, retryActor, source.ID).Scan(&isolated); err != nil || !isolated {
						t.Fatal("PDF retry changed online authorization or duplicated workflow", err)
					}
					if err = repo.CompletePublish(ctx, failedEvent, "", "", now); !errors.Is(err, publication.ErrStalePublication) {
						t.Fatal("late old PDF response", err)
					}
					if err = repo.db.QueryRow(`UPDATE hhc_web.outbox_event SET status='processing',attempts=1,claimed_until=$2 WHERE aggregate_id=$1 AND event_type='bulletin.publish.ensure_asset' AND status='pending' RETURNING id::text,payload_json,aggregate_version,attempts,claimed_until`, issue, now.Add(time.Minute)).Scan(&event.ID, &event.Payload, &event.AggregateVersion, &event.Attempts, &event.ClaimedUntil); err != nil {
						t.Fatal(err)
					}
					if err = pdf(); err != nil {
						t.Fatal(err)
					}
					var retained bool
					if err = repo.db.QueryRow(`SELECT v.online_intent_id=$2 AND e.publication_intent_id=$2 AND EXISTS(SELECT FROM hhc_web.publication_workflow w WHERE w.id=b.pdf_workflow_id AND w.created_by=$3)
 FROM hhc_web.bulletin_version v JOIN hhc_web.bulletin_independent_release b ON b.intent_id=v.online_intent_id JOIN hhc_web.online_bulletin_extraction_job e ON e.id=$4
 WHERE v.issue_id=$1 AND v.series='general' AND v.locale='zh-Hant'`, issue, intent, retryActor, source.ID).Scan(&retained); err != nil || !retained {
						t.Fatal("PDF retry changed recognition authority", retained, err)
					}
					if !review {
						var completedActor, completedRequest, authorizationActor, authorizationRequest string
						if err = repo.db.QueryRow(`SELECT t.actor_id,t.request_id,h.actor_id,h.request_id FROM hhc_web.online_bulletin_intent_transition t JOIN hhc_web.online_bulletin_publication_intent h ON h.id=t.intent_id WHERE h.id=$1 AND t.status='completed' ORDER BY t.sequence DESC LIMIT 1`, intent).Scan(&completedActor, &completedRequest, &authorizationActor, &authorizationRequest); err != nil {
							t.Fatal(err)
						}
						if completedActor != authorizationActor || completedRequest != authorizationRequest {
							t.Errorf("mixed completion provenance actor=%s request=%s, authorization actor=%s request=%s", completedActor, completedRequest, authorizationActor, authorizationRequest)
						}
					}
					var retryAudit int
					if err = repo.db.QueryRow(`SELECT count(*) FROM hhc_web.outbox_event WHERE event_type='audit.append' AND payload_json->>'actorId'=$1 AND payload_json->>'requestId'='retry-independent-pdf' AND payload_json->>'action' IN ('cms.bulletin.publish','cms.bulletin.update')`, retryActor).Scan(&retryAudit); err != nil || retryAudit != 2 {
						t.Fatal("retry audit missing", retryAudit, err)
					}
					if notify {
						var actual, authorized string
						if err = repo.db.QueryRow(`SELECT e.payload_json->>'actorId',h.actor_id FROM hhc_web.outbox_event e JOIN hhc_web.online_bulletin_publication_intent h ON h.issue_id=e.aggregate_id WHERE e.aggregate_id=$1 AND e.event_type='bulletin.notification.submit' AND h.id=$2`, issue, intent).Scan(&actual, &authorized); err != nil || actual != authorized {
							t.Fatal("notification lost original authorization", actual, authorized, err)
						}
					}
					if review {
						if progressed, err := repo.AutoPublishNextRecognition(ctx, now); progressed || err != nil {
							t.Fatal("PDF retry enabled automatic online publication", progressed, err)
						}
						counts(1, 0, n)
						outcome, err := repo.BulletinPublicationOutcome(ctx, issue)
						if err != nil || outcome.NextAction != "review" {
							t.Fatal("online review lost after PDF recovery", outcome, err)
						}
						return
					}
				case "concurrent":
					// SKIP LOCKED may defer a competing claim. Run the next scheduler tick.
					result := make(chan error, 2)
					go func() { result <- pdf() }()
					go func() { _, err := repo.AutoPublishNextRecognition(ctx, now); result <- err }()
					for range 2 {
						if err = <-result; err != nil {
							t.Fatal(err)
						}
					}
					if _, err = repo.AutoPublishNextRecognition(ctx, now); err != nil {
						t.Fatal(err)
					}
				}
				if err = pdf(); err != nil {
					t.Fatal("PDF replay", err)
				}
				counts(1, 1, n)
				if order == "pdf-first" && notify {
					// Simulate a lost response after claiming the frozen g0 command.
					var id, key string
					var payload []byte
					if err = repo.db.QueryRow(`UPDATE hhc_web.outbox_event SET status='processing',attempts=1,claimed_until=$2 WHERE aggregate_id=$1 AND event_type='bulletin.notification.submit' RETURNING id::text,idempotency_key,payload_json`, issue, now.Add(time.Minute)).Scan(&id, &key, &payload); err != nil {
						t.Fatal(err)
					}
					retryAt := now.Add(5 * time.Second)
					if err = repo.Retry(ctx, id, "synthetic response lost", retryAt, now); err != nil {
						t.Fatal(err)
					}
					var gotKey, status string
					var gotPayload []byte
					var gotRetry time.Time
					if err = repo.db.QueryRow(`SELECT idempotency_key,payload_json,status,next_attempt_at FROM hhc_web.outbox_event WHERE id=$1`, id).Scan(&gotKey, &gotPayload, &status, &gotRetry); err != nil || gotKey != key || !bytes.Equal(gotPayload, payload) || status != "pending" || !gotRetry.Equal(retryAt.Truncate(time.Microsecond)) {
						t.Fatal("notification retry did not preserve the queued command", status, err)
					}
					counts(1, 1, 1)
				}
			})
		}
	}
}

func TestSameBytesUploadWithUnknownRecognitionKeepsPDFAndRequiresRecovery(t *testing.T) {
	repo, job, _, _ := progressFixture(t)
	repo.WithAudit(NewAuditOutbox(repo.db)).WithLLMBulletinExtraction(true).WithAutomaticBulletinExtraction(true).WithExplicitOnlinePublication(true)
	ctx, now := bulletinAuditContext(), time.Now().UTC()
	marker := onlinebulletins.RecognitionCheckpoint{Page: 1, Phase: "recognition", ErrorCode: onlinebulletins.RecognitionAttemptPending, Canonical: job.Canonical.Metadata, InputSHA256: fmt.Sprintf("%064x", 1), ProtocolSHA256: onlinebulletins.RecognitionProtocolSHA256(), Deployment: onlinebulletins.RecognitionDeployment, ModelVersion: onlinebulletins.RecognitionModelVersion}
	if err := repo.SaveRecognitionCheckpoint(ctx, job, marker, now); err != nil {
		t.Fatal(err)
	}
	issue, err := repo.PutVersion(ctx, job.Canonical.IssueID, 1, bulletins.PutVersionInput{Series: "general", Locale: "zh-Hant", Title: job.Canonical.Metadata.Title, Subtitle: job.Canonical.Metadata.Subtitle, PDFAssetID: "same-bytes-reuploaded", PDFFileName: "weekly.pdf", AutoPublish: true}, postgresBulletinAuditActor, now)
	if err != nil {
		t.Fatal(err)
	}
	event := claimUploadRequest(t, repo, issue.ID, now)
	if err = repo.CompleteOnlineExtractionRequest(ctx, event, job.SourceAssetChecksum, now); err != nil {
		t.Fatal(err)
	}
	var status string
	var jobs, pdfs int
	if err = repo.db.QueryRow(`SELECT (SELECT status FROM hhc_web.outbox_event WHERE id=$1),(SELECT count(*) FROM hhc_web.online_bulletin_extraction_job WHERE document_id=$2),(SELECT count(*) FROM hhc_web.publication_workflow WHERE resource_id=$3 AND workflow_type='bulletin_publish')`, event.ID, job.DocumentID, issue.ID).Scan(&status, &jobs, &pdfs); err != nil || status != "failed" || jobs != 1 || pdfs != 1 {
		t.Fatal(status, jobs, pdfs, err)
	}
	before, err := repo.GetIssueWithPublicationOutcome(ctx, issue.ID)
	if err != nil || before.PublicationOutcome == nil || before.PublicationOutcome.NextAction != "resume" {
		t.Fatal(before, err)
	}
	resumeCtx := auditclient.WithProvenance(ctx, postgresBulletinAuditActor, "same-source-explicit-recovery")
	if receipt, err := repo.UpdateBulletinPublication(resumeCtx, issue.ID, before.Version, bulletins.PublicationUpdateInput{}, "same-source-retry", postgresBulletinAuditActor, now.Add(time.Second)); err != nil || receipt.Outcome.Status != "preparing" {
		t.Fatal(receipt, err)
	}
	newEvent := claimUploadRequest(t, repo, issue.ID, now.Add(time.Second))
	if err = repo.CompleteOnlineExtractionRequest(ctx, newEvent, job.SourceAssetChecksum, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err = repo.db.QueryRow(`SELECT (SELECT status FROM hhc_web.outbox_event WHERE id=$1),(SELECT count(*) FROM hhc_web.online_bulletin_extraction_job WHERE document_id=$2)`, newEvent.ID, job.DocumentID).Scan(&status, &jobs); err != nil || status != "delivered" || jobs != 2 {
		t.Fatal(status, jobs, err)
	}
}
