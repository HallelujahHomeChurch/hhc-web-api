package httpapi

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/assetclient"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/bulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins/historyfixture"
)

type historyImportRepository struct {
	apiRepository
	input  onlinebulletins.HistoryDraftInput
	actor  string
	replay bool
}

func (r *historyImportRepository) ImportHistoryDraft(_ context.Context, id string, input onlinebulletins.HistoryDraftInput, actor string, _ time.Time) (onlinebulletins.HistoryDraftResult, error) {
	r.input, r.actor = input, actor
	out := onlinebulletins.HistoryDraftResult{DryRun: input.DryRun, PlanHash: strings.Repeat("e", 64), Replay: r.replay}
	if !out.DryRun {
		out.DocumentID = id
		out.LayoutJobID = "018f47d2-e5d1-4f3f-8f18-6c8e32621f75"
		out.Revision, out.Version = 1, 2
	}
	if d := input.ExtractorDraft; d != nil {
		out.DocumentID, out.Version, out.Revision = d.DocumentID, d.Version, d.LocalRevision
		if !out.DryRun {
			out.Version++
			out.Revision++
		}
	}
	return out, nil
}

func TestHistoryDraftImport(t *testing.T) {
	src := onlinebulletins.HistoryExtractionSource{Number: 1500, Date: "2022-02-20", AssetID: strings.Repeat("b", 32), SHA: strings.Repeat("a", 64)}
	input := historyfixture.Input(src, 5)
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	preview := string(raw)
	input.DryRun = false
	input.PlanHash = strings.Repeat("e", 64)
	raw, err = json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	commit := string(raw)
	failed := `"historyFailedJobId":"018f47d2-e5d1-4f3f-8f18-6c8e32621f77",`
	extractor := `"historyExtractorDraft":{"documentId":"018f47d2-e5d1-4f3f-8f18-6c8e32621f76","version":7,"baseRevision":1,"localRevision":3,"extractionJobId":"018f47d2-e5d1-4f3f-8f18-6c8e32621f77","layoutJobId":"018f47d2-e5d1-4f3f-8f18-6c8e32621f78"},`
	draftPreview, draftCommit := "{"+extractor+preview[1:], "{"+extractor+commit[1:]
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"preview", preview, 200}, {"commit", commit, 202}, {"replay", commit, 200},
		{"failed", "{" + failed + preview[1:], 200},
		{"failed wrong version", "{" + failed + preview[1:], 400},
		{"extractor preview", draftPreview, 200}, {"extractor commit", draftCommit, 202}, {"extractor replay", draftCommit, 200},
		{"extractor mixed", "{" + failed + draftPreview[1:], 400},
		{"extractor missing", strings.Replace(draftPreview, `"baseRevision":1,`, "", 1), 400},
		{"extractor duplicate", strings.Replace(draftPreview, `"version":7`, `"version":7,"version":7`, 1), 400},
		{"extractor unknown", strings.Replace(draftPreview, `"version":7`, `"version":7,"private":true`, 1), 400},
		{"extractor invalid base", strings.Replace(draftPreview, `"baseRevision":1`, `"baseRevision":2`, 1), 400},
		{"null extractor", `{"historyExtractorDraft":null,` + preview[1:], 400},
		{"zero version", draftPreview, 400}, {"canonical version", draftCommit, 400},
		{"query", preview, 400}, {"locale", preview, 404}, {"wrong version", preview, 400}, {"no match", preview, 428},
		{"draft", preview, 409}, {"unscanned", preview, 404}, {"read only", preview, 403},
		{"hash", strings.Replace(preview, src.SHA, strings.Repeat("d", 64), 1), 409},
		{"asset", strings.Replace(preview, src.AssetID, strings.Repeat("f", 32), 1), 409},
		{"missing mode", strings.Replace(commit, `"dryRun":false,`, "", 1), 400},
		{"plan required", strings.Replace(preview, `"dryRun":true`, `"dryRun":false`, 1), 400},
		{"null mode", strings.Replace(commit, `"dryRun":false`, `"dryRun":null`, 1), 400},
		{"alias", strings.Replace(preview, "dryRun", "DryRun", 1), 400},
		{"duplicate", `{"dryRun":false,` + preview[1:], 400},
		{"nested duplicate", strings.Replace(preview, `"start":0`, `"start":1,"start":0`, 1), 400},
		{"missing column", strings.Replace(preview, `,"column":0`, "", 1), 400},
		{"publish", `{"autoPublish":true,` + preview[1:], 400},
		{"notify", `{"notifySubscribers":true,` + preview[1:], 400},
		{"trailing", preview + "{}", 400}, {"too large", preview + strings.Repeat(" ", 4<<20), 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issue := bulletinIssue()
			issue.ID, issue.Version, issue.IssueNumber, issue.IssueDate, issue.Status = "018f47d2-e5d1-4f3f-8f18-6c8e32621f73", 5, &src.Number, src.Date, "published"
			issue.Versions = []bulletins.Version{{Series: "general", Locale: "zh-Hant", PDFAssetID: src.AssetID, Status: "published"}}
			if tc.name == "draft" {
				issue.Versions[0].Status = "draft"
			}
			repo := &historyImportRepository{apiRepository: apiRepository{issue: issue}, replay: strings.HasSuffix(tc.name, "replay")}
			uploads := &apiUploads{completed: assetclient.Asset{ID: src.AssetID, OwnerID: issue.ID, OwnerService: "hhc-web-api", OwnerType: "bulletin_issue", Namespace: "cms.weekly.pdf", Purpose: "weekly_bulletin", Locale: "zh-Hant", Visibility: "private", UploadStatus: "completed", ScanStatus: "clean", ProcessingStatus: "not_required", DetectedMIMEType: "application/pdf", ChecksumSHA256: src.SHA}}
			if tc.name == "unscanned" {
				uploads.completed.ScanStatus = "pending"
			}
			handler := NewWithContent(bulletins.NewService(repo, time.Now), nil, nil, uploads, "api-gateway", "", true).WithAuditOutbox(&bulletinAuditOutbox{}, time.Now).Routes()
			path := "/api/admin/bulletins/" + issue.ID + "/online/general/zh-Hant/history-imports"
			if tc.name == "locale" {
				path = strings.Replace(path, "zh-Hant", "zh-Hans", 1)
			}
			if tc.name == "query" {
				path += "?autoPublish=true"
			}
			req := httptest.NewRequest("POST", path, strings.NewReader(tc.body))
			if tc.name != "no match" {
				req.Header.Set("If-Match", `"0"`)
			}
			if tc.name == "failed" || tc.name == "wrong version" {
				req.Header.Set("If-Match", `"1"`)
			}
			if strings.HasPrefix(tc.name, "extractor ") {
				req.Header.Set("If-Match", `"7"`)
			} else if tc.name == "canonical version" {
				req.Header.Set("If-Match", `"5"`)
			}
			scope := "cms:bulletins:write"
			if tc.name == "read only" {
				scope = "cms:bulletins:read"
			}
			trustedBulletinAudit(req, scope)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			if w.Code != tc.status {
				t.Fatalf("got %v want %v: %s", w.Code, tc.status, w.Body.String())
			}
			if (repo.actor != "") != (tc.status < 300) {
				t.Fatalf("unexpected repository dispatch")
			}
			if tc.status < 300 {
				if repo.input.Source != src || repo.actor != req.Header.Get("X-HHC-User-ID") || repo.input.DryRun != (tc.body != commit && tc.body != draftCommit) {
					t.Fatal("invalid source, mode or editor")
				}
				if w.Header().Get("Cache-Control") != "private, no-store" || strings.Contains(w.Body.String(), "例文") {
					t.Fatal("private response")
				}
				if tc.body == draftPreview || tc.body == draftCommit {
					var response struct {
						Data onlinebulletins.HistoryDraftResult `json:"data"`
					}
					if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
						t.Fatal(err)
					}
					pin, got := repo.input.ExtractorDraft, response.Data
					if pin == nil || got.DocumentID != pin.DocumentID || got.Replay != repo.replay || got.DryRun != repo.input.DryRun {
						t.Fatal("wrong draft receipt")
					}
					if got.DryRun {
						if got.Version != 7 || got.Revision != 3 || w.Header().Get("ETag") != `"7"` || got.LayoutJobID != "" {
							t.Fatal("wrong preview")
						}
					} else if got.Version != 8 || got.Revision != 4 || w.Header().Get("ETag") != `"8"` || got.LayoutJobID == "" || got.LayoutJobID == pin.LayoutJobID {
						t.Fatal("wrong revision")
					}
				}
				if tc.body == commit && w.Header().Get("ETag") != `"2"` {
					t.Fatal("missing revision tag")
				}
			}
		})
	}
}

func (r *historyImportRepository) HistoryRelease(_ context.Context, _ string, v int64, in onlinebulletins.HistoryReleaseInput, actor string, _ time.Time) (onlinebulletins.HistoryReleaseResult, error) {
	if v != 3 || actor != bulletinAuditActor {
		return onlinebulletins.HistoryReleaseResult{}, bulletins.ErrInvalid
	}
	return onlinebulletins.HistoryReleaseResult{Action: in.Action, DryRun: in.DryRun, PlanHash: strings.Repeat("a", 64), SourceRevision: 2, TargetRevision: 2}, nil
}
func TestHistoryReleaseBoundary(t *testing.T) {
	const path = "/api/admin/bulletins/018f47d2-e5d1-4f3f-8f18-6c8e32621f73/online/general/zh-Hant/history-releases"
	const scopes = "cms:bulletins:write cms:bulletins:publish"
	body := `{"canonicalVersion":5,"targetVersion":3,"action":"withdraw","dryRun":true,"sourceChecksum":"` + strings.Repeat("a", 64) + `"}`
	handler := NewWithContent(bulletins.NewService(&historyImportRepository{}, time.Now), nil, nil, nil, "api-gateway", "", true).WithAuditOutbox(&bulletinAuditOutbox{}, time.Now).Routes()
	for _, tc := range []struct {
		path, scope, body string
		status            int
	}{
		{path, scopes, body, 200},
		{path, "cms:bulletins:write", body, 403},
		{path, "cms:bulletins:publish", body, 403},
		{path + "?notify=true", scopes, body, 400},
		{strings.Replace(path, "zh-Hant", "zh-Hans", 1), scopes, body, 404},
		{path, scopes, strings.Replace(body, "true", "false", 1), 400},
		{path, scopes, body + "{}", 400},
		{path, scopes, `{"action":"convert",` + body[1:], 400},
		{path, scopes, strings.Replace(body, "true", "null", 1), 400},
		{path, scopes, strings.Repeat(" ", 16384) + body, 400},
	} {
		req := httptest.NewRequest("POST", tc.path, strings.NewReader(tc.body))
		req.Header.Set("If-Match", `"3"`)
		trustedBulletinAudit(req, tc.scope)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != tc.status {
			t.Errorf("response %d, want %d", w.Code, tc.status)
		}
	}
}

type delegatedReviewRepo struct {
	historyImportRepository
	state onlinebulletins.AdminState
}

func (d *delegatedReviewRepo) OnlineBulletinState(_ context.Context, id, series, locale string) (onlinebulletins.AdminState, error) {
	if locale != d.state.ContentLocale {
		return onlinebulletins.AdminState{}, bulletins.ErrNotFound
	}
	return d.state, nil
}
func TestDelegatedHistoryReview(t *testing.T) {
	const id = "018f47d2-e5d1-4f3f-8f18-6c8e32621f73"
	number := 1500
	issue := bulletinIssue()
	issue.ID, issue.Version, issue.IssueNumber, issue.Status = id, 5, &number, "published"
	assetID, sha := strings.Repeat("b", 32), strings.Repeat("a", 64)
	issue.Versions = []bulletins.Version{{Series: "general", Locale: "zh-Hant", Status: "published", PDFAssetID: assetID}}
	uploads := &apiUploads{completed: assetclient.Asset{ID: assetID, OwnerID: id, OwnerService: "hhc-web-api", OwnerType: "bulletin_issue", Namespace: "cms.weekly.pdf", Purpose: "weekly_bulletin", Locale: "zh-Hant", Visibility: "private", UploadStatus: "completed", ScanStatus: "clean", ProcessingStatus: "not_required", DetectedMIMEType: "application/pdf", ChecksumSHA256: sha}}
	for _, locale := range []string{"zh-Hant", "zh-Hans"} {
		proof := &onlinebulletins.HistoryReview{Locale: locale, Revision: 2, ContentHash: strings.Repeat("c", 64), LayoutValidationHash: strings.Repeat("d", 64), PageCount: 12, ReviewDigest: strings.Repeat("e", 64)}
		in := onlinebulletins.HistoryReleaseInput{Action: "review", CanonicalVersion: 5, DryRun: true, SourceChecksum: sha, Review: proof}
		if locale == "zh-Hans" {
			in.TargetVersion = 3
		}
		doc := onlinebulletins.Document{Pages: make([]onlinebulletins.Page, 12), LayoutManifest: onlinebulletins.LayoutManifest{ContentHash: proof.ContentHash, LayoutValidationHash: proof.LayoutValidationHash}}
		repo := &delegatedReviewRepo{historyImportRepository: historyImportRepository{apiRepository: apiRepository{issue: issue}}, state: onlinebulletins.AdminState{IssueID: id, ContentLocale: locale, CanonicalVersion: 5, Version: 3, Local: &onlinebulletins.AdminRevision{Document: doc, Revision: 2}}}
		h := NewWithContent(bulletins.NewService(repo, time.Now), nil, nil, uploads, "api-gateway", "", true).WithAuditOutbox(&bulletinAuditOutbox{}, time.Now).Routes()
		send := func(body string, status int) {
			t.Helper()
			req := httptest.NewRequest("POST", "/api/admin/bulletins/"+id+"/online/general/zh-Hant/history-releases", strings.NewReader(body))
			req.Header.Set("If-Match", `"3"`)
			trustedBulletinAudit(req, "cms:bulletins:write cms:bulletins:publish")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != status {
				t.Errorf("%s response %d, want %d", locale, w.Code, status)
			}
		}
		raw, _ := json.Marshal(in)
		body := string(raw)
		send(body, 200)
		send(strings.Replace(body, proof.ContentHash, sha, 1), 409)
		send(strings.Replace(body, proof.ReviewDigest, "missing", 1), 400)
		send(strings.Replace(body, `"pageCount":12`, `"pageCount":12,"pageCount":12`, 1), 400)
		send(strings.Replace(body, `"action":"review"`, `"action":"convert"`, 1), 400)
		repo.state.Local.ReviewIssues = []onlinebulletins.ReviewIssue{{Code: "review"}}
		send(body, 409)
		in.Review = nil
		raw, _ = json.Marshal(in)
		send(string(raw), 400)
	}
}
