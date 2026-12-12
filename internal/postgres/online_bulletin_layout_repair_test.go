package postgres

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/bulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
)

func TestLayoutRepairPersistsOnceAndIsFencedByCurrentAutomaticAuthority(t *testing.T) {
	for _, scenario := range []string{"resume", "rejected", "revoked-after-claim", "legacy-release", "cancelled", "lease"} {
		t.Run(scenario, func(t *testing.T) {
			db := accessDB(t)
			ctx, now := context.Background(), time.Now().UTC()
			repo, source := seedAutomaticUpdate(t, db, now)
			update, err := repo.ClaimOnlineBulletinUpdate(ctx, now, time.Minute, 3)
			if err != nil || update == nil {
				t.Fatal(err)
			}
			proof := verifiedUpdateForTest(t, update.Input)
			for _, a := range proof.Attempts {
				if err = repo.SaveOnlineBulletinUpdateAttempt(ctx, *update, a, now); err != nil {
					t.Fatal(err)
				}
			}
			if err = repo.CompleteOnlineBulletinUpdate(ctx, *update, proof, now); err != nil {
				t.Fatal(err)
			}
			layout, err := repo.ClaimOnlineBulletinLayout(ctx, now, time.Minute, 3)
			if err != nil || layout == nil || !layout.Automatic {
				t.Fatal("lost exact update authority", err)
			}
			issues := []onlinebulletins.ReviewIssue{{Code: "layout_validation_failed", ComponentID: "body", BlockID: "body-text", SourcePage: 2, Blocking: true}}
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				plan := onlinebulletins.LayoutRepairPlan{Styles: []onlinebulletins.LayoutStyleDecision{{BlockID: "body-text", FontSize: 14, LineHeight: 20}}}
				json.NewEncoder(w).Encode(map[string]any{"status": "completed", "model": onlinebulletins.RecognitionModelName, "usage": map[string]any{"input_tokens": 100, "output_tokens": 100}, "output": []any{map[string]any{"type": "message", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": string(updateTestJSON(t, plan))}}}}})
			}))
			t.Cleanup(server.Close)
			client, err := onlinebulletins.NewAzureExtractor(server.URL, "test", "test", "", server.Client())
			if err != nil {
				t.Fatal(err)
			}
			repair, err := client.PlanLayoutRepair(ctx, *layout, issues)
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "cancelled" {
				if _, err = db.Exec(`UPDATE hhc_web.bulletin_version SET auto_publish=false WHERE issue_id=$1`, source.Canonical.IssueID); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "lease" {
				now = now.Add(2 * time.Minute)
			}
			err = repo.SaveOnlineBulletinLayoutRepair(ctx, *layout, repair, now)
			if scenario == "cancelled" || scenario == "lease" {
				if err == nil {
					t.Fatal("stale/cancelled repair persisted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err = repo.SaveOnlineBulletinLayoutRepair(ctx, *layout, repair, now); err != nil {
				t.Fatal("non-idempotent repair checkpoint", err)
			}
			if scenario == "legacy-release" {
				if err = repo.FailOnlineBulletinLayout(ctx, *layout, "layout_validation_failed", issues, now, 1); err != nil {
					t.Fatal(err)
				}
				issue := source.Canonical.IssueID
				repo.WithExplicitOnlinePublication(true).WithAutomaticBulletinExtraction(true)
				tx, err := db.BeginTx(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback()
				if err = repo.changeBulletinIntent(bulletinAuditContext(), tx, issue, "general", "zh-Hant", "authorized", "automatic_authorized", postgresBulletinAuditActor, now, ""); err != nil {
					t.Fatal(err)
				}
				if _, err = tx.ExecContext(ctx, `UPDATE hhc_web.online_bulletin_extraction_job e SET publication_intent_id=v.online_intent_id,publication_intent_epoch=v.online_intent_epoch FROM hhc_web.bulletin_version v WHERE e.id=$1 AND e.issue_id=v.issue_id AND e.content_locale=v.locale`, source.ID); err != nil {
					t.Fatal(err)
				}
				if err = tx.Commit(); err != nil {
					t.Fatal(err)
				}
				if wake, err := repo.NextOnlineBulletinWork(ctx); err != nil || wake.IsZero() {
					t.Fatal("failed intent lost wake", err)
				}
				if changed, err := repo.AutoPublishNextRecognition(ctx, now); err != nil || !changed {
					t.Fatal("failed intent not reconciled", err)
				}
				outcome, err := repo.BulletinPublicationOutcome(ctx, issue)
				if err != nil || outcome.NextAction != "resume" {
					t.Fatal("legacy repair not resumable", outcome, err)
				}
				var version int64
				if err = db.QueryRow("SELECT version FROM hhc_web.bulletin_issue WHERE id=$1", issue).Scan(&version); err != nil {
					t.Fatal(err)
				}
				for range 2 {
					if _, err = repo.UpdateBulletinPublication(bulletinAuditContext(), issue, version, bulletins.PublicationUpdateInput{Action: "resume", CommandToken: outcome.CommandToken}, "legacy-layout-recovery", postgresBulletinAuditActor, now); err != nil {
						t.Fatal("resume", err)
					}
				}
				next, err := repo.ClaimOnlineBulletinLayout(ctx, now, time.Minute, 3)
				if err != nil || next == nil || next.ID != layout.ID || next.Attempts != 1 || !next.Automatic {
					t.Fatal("failed to reuse the authorized revision", err)
				}
				if err = repo.CompleteOnlineBulletinLayout(ctx, *next, measuredLayout(t, *next), now); err != nil {
					t.Fatal(err)
				}
				var clean bool
				if err = db.QueryRow("SELECT review_issues='[]' AND last_error_code='' AND status='ready' FROM hhc_web.online_bulletin_layout_job WHERE id=$1", next.ID).Scan(&clean); err != nil || !clean {
					t.Fatal("successful retry retained obsolete diagnosis", err)
				}
				return
			}
			if scenario == "rejected" {
				layout.RepairSteps = []onlinebulletins.LayoutRepairStep{{Attempt: 1, Issues: issues}}
				if err = repo.FailOnlineBulletinLayout(ctx, *layout, "layout_repair_rejected", issues, now, 3); err != nil {
					t.Fatal(err)
				}
			}
			reclaimed, err := repo.ClaimOnlineBulletinLayout(ctx, now.Add(61*time.Second), time.Minute, 3)
			if err != nil || reclaimed == nil || reclaimed.Repair == nil {
				t.Fatal("repair would be paid twice", err)
			}
			if scenario == "rejected" && !slices.Equal(reclaimed.RejectedIssues, issues) {
				t.Fatal("lost native retry diagnosis")
			}
			if scenario == "rejected" && (len(reclaimed.RepairSteps) != 1 || !slices.Equal(reclaimed.RepairSteps[0].Issues, issues)) {
				t.Fatal("lost previous applied repair")
			}
			if scenario == "revoked-after-claim" {
				if _, err = db.Exec(`UPDATE hhc_web.bulletin_version SET auto_publish=false WHERE issue_id=$1`, source.Canonical.IssueID); err != nil {
					t.Fatal(err)
				}
				if err = repo.CompleteOnlineBulletinLayout(ctx, *reclaimed, measuredLayout(t, *reclaimed), now.Add(62*time.Second)); err != nil {
					t.Fatal(err)
				}
				var fenced bool
				if err = db.QueryRow(`SELECT l.status='superseded' AND l.result_revision IS NULL AND d.local_revision=l.source_revision FROM hhc_web.online_bulletin_layout_job l JOIN hhc_web.online_bulletin_document d ON d.id=l.document_id WHERE l.id=$1`, layout.ID).Scan(&fenced); err != nil || !fenced {
					t.Fatal("withdrawn work wrote a new draft", err)
				}
			}
			if _, err = onlinebulletins.ApplyLayoutRepairEvidence(*reclaimed, issues, *reclaimed.Repair); err != nil {
				t.Fatal("repair checkpoint lost its binding", err)
			}
		})
	}
}
