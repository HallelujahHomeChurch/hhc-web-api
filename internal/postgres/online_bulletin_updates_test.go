package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/platform"
)

func seedAutomaticUpdate(t *testing.T, db *sql.DB, now time.Time, findings ...onlinebulletins.ReviewIssue) (*Repository, onlinebulletins.ExtractionJob) {
	t.Helper()
	return seedAutomaticUpdateWithRenderer(t, db, now, "v11", onlinebulletins.RendererV11SHA256, findings...)
}

func seedAutomaticUpdateWithRenderer(t *testing.T, db *sql.DB, now time.Time, version, digest string, findings ...onlinebulletins.ReviewIssue) (*Repository, onlinebulletins.ExtractionJob) {
	t.Helper()
	id := seedOnlineExtraction(t, db, now)
	if _, err := db.Exec(`UPDATE hhc_web.bulletin_version SET auto_publish=true,auto_publish_request='autopilot-test' WHERE issue_id=(SELECT issue_id FROM hhc_web.online_bulletin_extraction_job WHERE id=$1)`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE hhc_web.online_bulletin_extraction_job SET extractor_version=$2,auto_publish=true,authorizer_id=$3,authorizer_request_id='autopilot-test',template_snapshot_json=$4 WHERE id=$1`, id, onlinebulletins.RecognitionExtractorVersion(), postgresBulletinAuditActor, updateTestJSON(t, onlinebulletins.ConversionTemplateSettings())); err != nil {
		t.Fatal(err)
	}
	repo := New(db).WithAudit(NewAuditOutbox(db)).WithLLMBulletinExtraction(true)
	job, err := repo.ClaimOnlineBulletinExtraction(context.Background(), now, onlinebulletins.RecognitionJobTimeout, 3)
	if err != nil || job == nil {
		t.Fatal("claim", err)
	}
	candidate := extractionCandidate(*job)
	candidate.Document.TemplateSnapshot = job.TemplateSnapshot
	candidate.Document.LayoutManifest.RendererVersion, candidate.Document.LayoutManifest.RendererArtifactSha256 = version, digest
	candidate.Evidence.Pages = []onlinebulletins.GeometryPage{{Number: 1, Texts: []onlinebulletins.GeometryText{{Text: "987654期 2099-12-30"}}}}
	for i := 2; i <= 4; i++ {
		candidate.Evidence.Pages = append(candidate.Evidence.Pages, onlinebulletins.GeometryPage{Number: i})
	}
	candidate.Recognition = &onlinebulletins.RecognitionEvidence{ProtocolSHA256: onlinebulletins.RecognitionProtocolSHA256(), Deployment: onlinebulletins.RecognitionDeployment, ModelVersion: onlinebulletins.RecognitionModelVersion, SourceSHA256: job.SourceAssetChecksum}
	for p := 1; p <= 4; p++ {
		candidate.Recognition.Pages = append(candidate.Recognition.Pages, onlinebulletins.RecognitionPageEvidence{Page: p, InputSHA256: strings.Repeat("b", 64), SemanticSHA256: strings.Repeat("c", 64), Usage: onlinebulletins.RecognitionUsage{Model: onlinebulletins.RecognitionModelName, Requests: 2}})
	}
	if err = repo.CompleteOnlineBulletinExtraction(context.Background(), *job, candidate, append([]onlinebulletins.ReviewIssue{{Code: "layout_validation_required", Blocking: true}}, findings...), now); err != nil {
		t.Fatal("complete extraction", err)
	}
	return repo, *job
}

func updateTestJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func verifiedUpdateForTest(t *testing.T, input onlinebulletins.UpdateInput) onlinebulletins.UpdateEvidence {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		plan := onlinebulletins.UpdatePlan{MetadataChoice: "source", Readiness: "ready", ChangeKind: "layout", Summary: "核對完成", Choices: []onlinebulletins.UpdateChoice{}, Mappings: []onlinebulletins.SemanticMappingDecision{}}
		json.NewEncoder(w).Encode(map[string]any{"status": "completed", "model": onlinebulletins.RecognitionModelName, "usage": map[string]any{"input_tokens": 100, "output_tokens": 100}, "output": []any{map[string]any{"type": "message", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": string(updateTestJSON(t, plan))}}}}})
	}))
	t.Cleanup(server.Close)
	client, err := onlinebulletins.NewAzureExtractor(server.URL, "test", "test", "", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := client.PlanVerifiedUpdate(context.Background(), input, nil)
	if err != nil {
		t.Fatal(err)
	}
	return evidence
}

func TestAutomaticUpdateAdoptsVerifiedSourceAndQueuesFreshLayoutExactlyOnce(t *testing.T) {
	db := accessDB(t)
	ctx, now := context.Background(), time.Now().UTC()
	repo, source := seedAutomaticUpdate(t, db, now)
	job, err := repo.ClaimOnlineBulletinUpdate(ctx, now, 4*time.Minute, 2)
	if err != nil || job == nil || job.ExtractionJobID != source.ID {
		t.Fatal("claim update", err)
	}
	if layout, err := repo.ClaimOnlineBulletinLayout(ctx, now, time.Minute, 3); err != nil || layout != nil {
		t.Fatal("layout spent before source acceptance", err)
	}
	evidence := verifiedUpdateForTest(t, job.Input)
	for _, attempt := range evidence.Attempts {
		if err = repo.SaveOnlineBulletinUpdateAttempt(ctx, *job, attempt, now); err != nil {
			t.Fatal(err)
		}
	}
	if err = repo.CompleteOnlineBulletinUpdate(ctx, *job, evidence, now); err != nil {
		t.Fatal("complete", err)
	}
	if err = repo.CompleteOnlineBulletinUpdate(ctx, *job, evidence, now); err != nil {
		t.Fatal("idempotent", err)
	}
	layout, err := repo.ClaimOnlineBulletinLayout(ctx, now, time.Minute, 3)
	if err != nil || layout == nil || layout.Revision <= job.SourceRevision || layout.Document.SourceAssetChecksum != source.SourceAssetChecksum {
		t.Fatal("fresh layout missing", err)
	}
	var incoming sql.NullInt64
	var local, base, count int64
	if err = db.QueryRow(`SELECT d.local_revision,d.base_revision,d.incoming_revision,(SELECT count(*) FROM hhc_web.online_bulletin_layout_job WHERE document_id=d.id) FROM hhc_web.online_bulletin_document d WHERE d.id=$1`, source.DocumentID).Scan(&local, &base, &incoming, &count); err != nil || incoming.Valid || base != job.SourceRevision || local != layout.Revision || count != 1 {
		t.Fatal("adoption state", local, base, incoming, count, err)
	}
}

func TestAutomaticUpdateLeaseAndSourceFencesRejectStaleDecision(t *testing.T) {
	for _, change := range []string{"asset", "metadata", "local", "cancelled", "lease", "forged", "missing-checkpoint", "snapshot"} {
		t.Run(change, func(t *testing.T) {
			db := accessDB(t)
			ctx, now := context.Background(), time.Now().UTC()
			repo, source := seedAutomaticUpdate(t, db, now)
			job, err := repo.ClaimOnlineBulletinUpdate(ctx, now, 4*time.Minute, 2)
			if err != nil || job == nil {
				t.Fatal(err)
			}
			evidence := verifiedUpdateForTest(t, job.Input)
			if change != "missing-checkpoint" {
				for _, a := range evidence.Attempts {
					if err = repo.SaveOnlineBulletinUpdateAttempt(ctx, *job, a, now); err != nil {
						t.Fatal(err)
					}
				}
			}
			switch change {
			case "asset":
				_, err = db.Exec(`UPDATE hhc_web.bulletin_version SET pdf_asset_id='new-identical-bytes' WHERE issue_id=$1`, source.Canonical.IssueID)
			case "metadata":
				_, err = db.Exec(`UPDATE hhc_web.bulletin_issue SET issue_date=issue_date+1,version=version+1 WHERE id=$1`, source.Canonical.IssueID)
			case "local":
				_, err = db.Exec(`UPDATE hhc_web.online_bulletin_document SET version=version+1 WHERE id=$1`, source.DocumentID)
			case "cancelled":
				_, err = db.Exec(`UPDATE hhc_web.online_bulletin_extraction_job SET auto_publish=false WHERE id=$1`, source.ID)
			case "lease":
				now = now.Add(5 * time.Minute)
			case "forged":
				evidence.Plan.Summary = "forged"
			case "snapshot":
				job.SourceRevision++
			}
			if err != nil {
				t.Fatal(err)
			}
			if err = repo.CompleteOnlineBulletinUpdate(ctx, *job, evidence, now); err == nil {
				t.Fatal("stale/unverified completion accepted", change)
			}
			var count int
			if err = db.QueryRow(`SELECT count(*) FROM hhc_web.online_bulletin_layout_job WHERE document_id=$1`, source.DocumentID).Scan(&count); err != nil || count != 0 {
				t.Fatal("unsafe layout queued", count, err)
			}
		})
	}
}

func TestAutomaticUpdatePersistsAndResumesIndependentEvidenceWithinAttemptBudget(t *testing.T) {
	db := accessDB(t)
	ctx, now := context.Background(), time.Now().UTC()
	repo, _ := seedAutomaticUpdate(t, db, now)
	first, err := repo.ClaimOnlineBulletinUpdate(ctx, now, time.Minute, 2)
	if err != nil || first == nil {
		t.Fatal(err)
	}
	evidence := verifiedUpdateForTest(t, first.Input)
	if err = repo.SaveOnlineBulletinUpdateAttempt(ctx, *first, evidence.Attempts[0], now); err != nil {
		t.Fatal(err)
	}
	second, err := repo.ClaimOnlineBulletinUpdate(ctx, now.Add(61*time.Second), time.Minute, 2)
	if err != nil || second == nil || second.LeaseToken == first.LeaseToken || len(second.SavedAttempts) != 1 {
		t.Fatal("lost independent checkpoint", err)
	}
	if err = repo.SaveOnlineBulletinUpdateAttempt(ctx, *first, evidence.Attempts[1], now.Add(62*time.Second)); !errors.Is(err, onlinebulletins.ErrExtractionLease) {
		t.Fatal("ABA lease accepted", err)
	}
	if err = repo.FailOnlineBulletinUpdate(ctx, *second, "provider_failed", now.Add(62*time.Second), 2); err != nil {
		t.Fatal(err)
	}
	if third, err := repo.ClaimOnlineBulletinUpdate(ctx, now.Add(5*time.Minute), time.Minute, 2); err != nil || third != nil {
		t.Fatal("unbounded retry", err)
	}
}

func TestAutomaticUpdateAdoptsExistingIncomingWithoutManualComparison(t *testing.T) {
	db := accessDB(t)
	ctx, now := context.Background(), time.Now().UTC()
	repo, source := seedAutomaticUpdate(t, db, now)
	first, err := repo.ClaimOnlineBulletinUpdate(ctx, now, time.Minute, 2)
	if err != nil || first == nil {
		t.Fatal(err)
	}
	evidence := verifiedUpdateForTest(t, first.Input)
	for _, a := range evidence.Attempts {
		if err = repo.SaveOnlineBulletinUpdateAttempt(ctx, *first, a, now); err != nil {
			t.Fatal(err)
		}
	}
	if err = repo.CompleteOnlineBulletinUpdate(ctx, *first, evidence, now); err != nil {
		t.Fatal(err)
	}
	layout, err := repo.ClaimOnlineBulletinLayout(ctx, now, time.Minute, 3)
	if err != nil || layout == nil {
		t.Fatal(err)
	}
	if err = repo.CompleteOnlineBulletinLayout(ctx, *layout, measuredLayout(t, *layout), now); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`UPDATE hhc_web.bulletin_version SET pdf_asset_id='new-same-bytes' WHERE issue_id=$1`, source.Canonical.IssueID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`UPDATE hhc_web.online_bulletin_extraction_job SET superseded=true WHERE id=$1`, source.ID); err != nil {
		t.Fatal(err)
	}
	id := platform.NewID()
	if _, err = db.Exec(`INSERT INTO hhc_web.online_bulletin_extraction_job(id,document_id,issue_id,series,content_locale,source_asset_id,source_asset_checksum,template_version,extractor_version,available_at,auto_publish,authorizer_id,authorizer_request_id,template_snapshot_json) SELECT $2,document_id,issue_id,series,content_locale,'new-same-bytes',source_asset_checksum,template_version,extractor_version,$3,true,authorizer_id,authorizer_request_id,template_snapshot_json FROM hhc_web.online_bulletin_extraction_job WHERE id=$1`, source.ID, id, now); err != nil {
		t.Fatal(err)
	}
	second, err := repo.ClaimOnlineBulletinExtraction(ctx, now, onlinebulletins.RecognitionJobTimeout, 3)
	if err != nil || second == nil || second.ID != id {
		t.Fatal(err)
	}
	candidate := extractionCandidate(*second)
	candidate.Document.TemplateSnapshot = second.TemplateSnapshot
	candidate.Document.LayoutManifest.RendererVersion, candidate.Document.LayoutManifest.RendererArtifactSha256 = "v11", onlinebulletins.RendererV11SHA256
	candidate.Recognition = &onlinebulletins.RecognitionEvidence{ProtocolSHA256: onlinebulletins.RecognitionProtocolSHA256(), Deployment: onlinebulletins.RecognitionDeployment, ModelVersion: onlinebulletins.RecognitionModelVersion, SourceSHA256: second.SourceAssetChecksum}
	for p := 1; p <= 4; p++ {
		candidate.Recognition.Pages = append(candidate.Recognition.Pages, onlinebulletins.RecognitionPageEvidence{Page: p, InputSHA256: strings.Repeat("b", 64), SemanticSHA256: strings.Repeat("c", 64), Usage: onlinebulletins.RecognitionUsage{Model: onlinebulletins.RecognitionModelName, Requests: 2}})
	}
	candidate.Evidence.Pages = first.Input.Evidence.Pages
	if err = repo.CompleteOnlineBulletinExtraction(ctx, *second, candidate, []onlinebulletins.ReviewIssue{{Code: "layout_validation_required", Blocking: true}}, now); err != nil {
		t.Fatal(err)
	}
	update, err := repo.ClaimOnlineBulletinUpdate(ctx, now, time.Minute, 2)
	if err != nil || update == nil || update.Input.Local == nil || update.Input.Base == nil || update.ExtractionJobID != id {
		t.Fatal("incoming not automatically planned", err)
	}
	evidence = verifiedUpdateForTest(t, update.Input)
	for _, a := range evidence.Attempts {
		if err = repo.SaveOnlineBulletinUpdateAttempt(ctx, *update, a, now); err != nil {
			t.Fatal(err)
		}
	}
	if err = repo.CompleteOnlineBulletinUpdate(ctx, *update, evidence, now); err != nil {
		t.Fatal(err)
	}
	state, err := repo.OnlineBulletinState(ctx, source.Canonical.IssueID, "general", "zh-Hant")
	if err != nil || state.IncomingRevision != nil || state.Local == nil || state.BaseRevision == nil || *state.BaseRevision != update.SourceRevision || state.Local.Revision <= update.SourceRevision {
		t.Fatal("manual comparison remained", err)
	}
}

func TestRetiredRecognitionCannotSpendSemanticOrLayoutRepairLease(t *testing.T) {
	for _, phase := range []string{"queued", "planning", "layout"} {
		t.Run(phase, func(t *testing.T) {
			db := accessDB(t)
			ctx, now := context.Background(), time.Now().UTC()
			repo, source := seedAutomaticUpdate(t, db, now)
			var update *onlinebulletins.UpdateJob
			var err error
			if phase != "queued" {
				update, err = repo.ClaimOnlineBulletinUpdate(ctx, now, time.Minute, 3)
				if err != nil || update == nil {
					t.Fatal("claim", err)
				}
			}
			if phase == "layout" {
				proof := verifiedUpdateForTest(t, update.Input)
				for _, attempt := range proof.Attempts {
					if err = repo.SaveOnlineBulletinUpdateAttempt(ctx, *update, attempt, now); err != nil {
						t.Fatal(err)
					}
				}
				if err = repo.CompleteOnlineBulletinUpdate(ctx, *update, proof, now); err != nil {
					t.Fatal(err)
				}
			}
			if _, err = db.Exec(`UPDATE hhc_web.online_bulletin_extraction_job SET extractor_version='azure-bulletin-v1-dc009902615182b4' WHERE id=$1`, source.ID); err != nil {
				t.Fatal(err)
			}
			if phase == "layout" {
				layout, err := repo.ClaimOnlineBulletinLayout(ctx, now, time.Minute, 3)
				if err != nil || layout == nil || layout.Automatic {
					t.Fatal("obsolete source authorized AI layout repair", layout, err)
				}
				if err = repo.CompleteOnlineBulletinLayout(ctx, *layout, measuredLayout(t, *layout), now); err != nil {
					t.Fatal("manual measurement unavailable", err)
				}
				return
			}
			if old, err := repo.ClaimOnlineBulletinUpdate(ctx, now, time.Minute, 3); err != nil || old != nil {
				t.Fatal("retired proof acquired another lease", err)
			}
			if phase == "planning" {
				var preserved bool
				if err = db.QueryRow(`SELECT status='planning' AND lease_token=$2 FROM hhc_web.online_bulletin_update_job WHERE id=$1`, update.ID, update.LeaseToken).Scan(&preserved); err != nil || !preserved {
					t.Fatal("live semantic lease stolen", err)
				}
				if old, err := repo.ClaimOnlineBulletinUpdate(ctx, now.Add(61*time.Second), time.Minute, 3); err != nil || old != nil {
					t.Fatal("expired retired semantic proof replayed", err)
				}
			}
			var fenced bool
			if err = db.QueryRow(`SELECT status='superseded' AND last_error_code='extractor_update_required' AND lease_token IS NULL FROM hhc_web.online_bulletin_update_job WHERE extraction_job_id=$1`, source.ID).Scan(&fenced); err != nil || !fenced {
				t.Fatal("retired update not explicitly fenced", err)
			}
		})
	}
}

func TestAutomaticUpdateAttemptReservation(t *testing.T) {
	for _, cutoff := range []int{0, 1} {
		t.Run(fmt.Sprintf("pass-%d", cutoff), func(t *testing.T) {
			db := accessDB(t)
			ctx, now := t.Context(), time.Now().UTC()
			repo, _ := seedAutomaticUpdate(t, db, now)
			job, err := repo.ClaimOnlineBulletinUpdate(ctx, now, time.Minute, 3)
			if err != nil || job == nil || len(job.SavedAttempts) != 0 {
				t.Fatal("unsent claim", job, err)
			}
			evidence := verifiedUpdateForTest(t, job.Input)
			marker := onlinebulletins.UpdateAttempt{InputSHA256: evidence.InputSHA256, ProtocolSHA256: evidence.ProtocolSHA256, ErrorCode: onlinebulletins.UpdateAttemptPending}
			if cutoff == 1 {
				if err = repo.SaveReservedOnlineBulletinUpdateAttempt(ctx, *job, 0, marker, now); err != nil {
					t.Fatal(err)
				}
				if err = repo.SaveReservedOnlineBulletinUpdateAttempt(ctx, *job, 0, evidence.Attempts[0], now); err != nil {
					t.Fatal(err)
				}
			}
			outcomes := make(chan error, 2)
			for range 2 {
				go func() { outcomes <- repo.SaveReservedOnlineBulletinUpdateAttempt(ctx, *job, cutoff, marker, now) }()
			}
			claims := 0
			for range 2 {
				if e := <-outcomes; e == nil {
					claims++
				} else if !errors.Is(e, onlinebulletins.ErrExtractionLease) {
					t.Fatal(e)
				}
			}
			if claims != 1 {
				t.Fatal("duplicate reservation", claims)
			}
			later := now.Add(61 * time.Second)
			fresh, err := repo.ClaimOnlineBulletinUpdate(ctx, later, time.Minute, 3)
			if err != nil || fresh == nil || fresh.LeaseToken == job.LeaseToken || len(fresh.SavedAttempts) != cutoff+1 || fresh.SavedAttempts[cutoff].ErrorCode != onlinebulletins.UpdateAttemptPending {
				t.Fatal("lost unknown pass", fresh, err)
			}
			if err = repo.SaveReservedOnlineBulletinUpdateAttempt(ctx, *fresh, cutoff, marker, later); !errors.Is(err, onlinebulletins.ErrExtractionLease) {
				t.Fatal("unknown re-reserved", err)
			}
			if err = repo.SaveReservedOnlineBulletinUpdateAttempt(ctx, *job, cutoff, evidence.Attempts[cutoff], now); !errors.Is(err, onlinebulletins.ErrExtractionLease) {
				t.Fatal("stale receipt", err)
			}
			if err = repo.FailOnlineBulletinUpdate(ctx, *fresh, "provider_unavailable", later, 3); err != nil {
				t.Fatal(err)
			}
			if next, err := repo.ClaimOnlineBulletinUpdate(ctx, later.Add(2*time.Minute), time.Minute, 3); err != nil || next != nil {
				t.Fatal("unknown auto-retried", next, err)
			}
			var status string
			var confirmed, history int
			if err = db.QueryRow(`SELECT status,jsonb_array_length(checkpoint_json),jsonb_array_length(attempt_history_json) FROM hhc_web.online_bulletin_update_job WHERE id=$1`, job.ID).Scan(&status, &confirmed, &history); err != nil || status != "failed" || confirmed != cutoff || history != cutoff+1 {
				t.Fatal(status, confirmed, history, err)
			}
		})
	}
}

func TestIncompleteSourceRecheck(t *testing.T) {
	for _, scenario := range []string{"localized", "repaired", "unchanged", "still-incomplete", "disagreement", "revoked", "edited", "source-review"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, now, db := t.Context(), time.Now().UTC(), accessDB(t)
			var issues []onlinebulletins.ReviewIssue
			if scenario == "source-review" {
				issues = append(issues, onlinebulletins.ReviewIssue{Code: "unknown_font_role", Blocking: true, ComponentID: "body"})
			}
			repo, source := seedAutomaticUpdate(t, db, now, issues...)
			repo.WithAutomaticBulletinExtraction(true)
			reject := func(job *onlinebulletins.UpdateJob) {
				t.Helper()
				for i, attempt := range verifiedUpdateForTest(t, job.Input).Attempts {
					if i == 0 || scenario != "disagreement" {
						attempt.Plan.Readiness = "incomplete"
						if scenario == "localized" {
							attempt.Plan.MissingPages = []int{1}
						}
					}
					if err := repo.SaveOnlineBulletinUpdateAttempt(ctx, *job, attempt, now); err != nil {
						t.Fatal(err)
					}
				}
				if scenario == "revoked" {
					if _, err := db.Exec(`UPDATE hhc_web.bulletin_version SET auto_publish=false WHERE issue_id=$1`, source.Canonical.IssueID); err != nil {
						t.Fatal(err)
					}
				}
				if err := repo.FailOnlineBulletinUpdate(ctx, *job, "source_not_ready", now, 3); err != nil {
					t.Fatal(err)
				}
				if err := repo.FailOnlineBulletinUpdate(ctx, *job, "source_not_ready", now, 3); !errors.Is(err, onlinebulletins.ErrExtractionLease) {
					t.Fatal("duplicate completion", err)
				}
			}
			first, err := repo.ClaimOnlineBulletinUpdate(ctx, now, time.Minute, 3)
			if err != nil || first == nil {
				t.Fatal("first", err)
			}
			reject(first)
			retry, err := repo.ClaimOnlineBulletinExtraction(ctx, now, time.Minute, 3)
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "disagreement" || scenario == "revoked" || scenario == "source-review" {
				if retry != nil {
					t.Fatal("unsafe retry")
				}
				return
			}
			if retry == nil || retry.RecheckOf != first.ID || retry.SourceAssetChecksum != source.SourceAssetChecksum {
				t.Fatal("missing bound retry")
			}
			if scenario == "localized" {
				if retry.RecheckMask != 3 {
					t.Fatalf("expected pages 1+2, got %d", retry.RecheckMask)
				}
				return
			}
			if cached, _, err := repo.LoadReusableRecognition(ctx, *retry, "v11", now); err != nil || cached != nil {
				t.Fatal("reused rejected snapshot", err)
			}
			if scenario == "edited" {
				if _, err = db.Exec(`UPDATE hhc_web.online_bulletin_document SET version=version+1 WHERE id=$1`, source.DocumentID); err != nil {
					t.Fatal(err)
				}
			}
			var raw []byte
			if err = db.QueryRow(`SELECT snapshot_json FROM hhc_web.online_bulletin_extraction_job WHERE id=$1 AND superseded`, source.ID).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var snapshot onlineExtractionSnapshot
			if err = json.Unmarshal(raw, &snapshot); err != nil {
				t.Fatal(err)
			}
			if scenario != "unchanged" {
				snapshot.Candidate.Document.Components[1].BodySection.Title.Sentences[0].Spans[0].Text = "充"
			}
			if err = repo.CompleteOnlineBulletinExtraction(ctx, *retry, snapshot.Candidate, snapshot.Issues, now); err != nil {
				t.Fatal("fresh extraction", err)
			}
			next, err := repo.ClaimOnlineBulletinUpdate(ctx, now, time.Minute, 3)
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "repaired" || scenario == "still-incomplete" {
				if next == nil || next.ExtractionJobID != retry.ID || len(next.SavedAttempts) != 0 {
					t.Fatal("missing independent review")
				}
				if scenario == "repaired" {
					evidence := verifiedUpdateForTest(t, next.Input)
					for _, attempt := range evidence.Attempts {
						if err = repo.SaveOnlineBulletinUpdateAttempt(ctx, *next, attempt, now); err != nil {
							t.Fatal(err)
						}
					}
					if err = repo.CompleteOnlineBulletinUpdate(ctx, *next, evidence, now); err != nil {
						t.Fatal(err)
					}
					layout, err := repo.ClaimOnlineBulletinLayout(ctx, now, time.Minute, 3)
					if err != nil || layout == nil || layout.Document.Components[1].BodySection.Title.Sentences[0].Spans[0].Text != "充" {
						t.Fatal("missing corrected layout", err)
					}
					return
				}
				reject(next)
			} else if next != nil {
				t.Fatal("unchanged or edited candidate retried")
			}
			outcome, err := repo.BulletinPublicationOutcome(ctx, source.Canonical.IssueID)
			if err != nil || outcome.NextAction != "review" {
				t.Fatal("expected review", outcome.NextAction, err)
			}
			if third, err := repo.ClaimOnlineBulletinExtraction(ctx, now.Add(time.Hour), time.Minute, 3); err != nil || third != nil {
				t.Fatal("unbounded recheck", err)
			}
		})
	}
}
