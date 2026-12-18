package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/assetclient"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/bulletins"
)

type preserveReadingRepository struct {
	apiRepository
	published bulletins.PublishInput
	receipt   bulletins.UploadCompletionCommand
}

func (r *preserveReadingRepository) StartPublishSelection(_ context.Context, _ string, input bulletins.PublishInput, _ int64, _ string, _ time.Time) (bulletins.Workflow, error) {
	r.published = input
	return bulletins.Workflow{}, nil
}

func (r *preserveReadingRepository) ReplayBulletinUploadCompletion(_ context.Context, _, _ string, command bulletins.UploadCompletionCommand) (bulletins.Issue, bool, error) {
	if r.receipt.Key == "" {
		return bulletins.Issue{}, false, nil
	}
	if command != r.receipt {
		return bulletins.Issue{}, false, bulletins.ErrConflict
	}
	return r.issue, true, nil
}

func TestPreserveHistoricalReading(t *testing.T) {
	const issueID = "018f47d2-e5d1-4f3f-8f18-6c8e32621f73"
	sha := strings.Repeat("a", 64)
	for _, tc := range []struct {
		name              string
		complete, publish int
	}{
		{"ok", 200, 202}, {"not general", 400, 400}, {"missing series", 400, 400}, {"not Hans", 400, 400},
		{"notify", 400, 400}, {"automatic", 400, 400}, {"source", 400, 400}, {"online", 400, 400}, {"online version", 400, 400},
		{"modern", 409, 409}, {"no number", 409, 409}, {"zero", 409, 409}, {"stale", 412, 412},
		{"no key", 400, 0}, {"wrong checksum", 409, 0}, {"bad checksum", 400, 0}, {"not completed", 409, 0},
		{"mime", 409, 0}, {"visibility", 409, 0}, {"purpose", 409, 0}, {"infected", 409, 0}, {"owner", 403, 0},
		{"internal digest", 400, 400}, {"legacy", 200, 0}, {"legacy mismatch", 200, 0}, {"forged attachment", 400, 0}, {"file name", 400, 0}, {"asset name", 409, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			number := 1738
			issue := bulletinIssue()
			issue.ID, issue.IssueNumber, issue.Version, issue.Status = issueID, &number, 3, "published"
			asset := assetclient.Asset{ID: "asset-1", OriginalFileName: "1738-zh-Hans.pdf", Namespace: "cms.weekly.pdf", Purpose: "weekly_bulletin", Visibility: "private", OwnerService: "hhc-web-api", OwnerType: "bulletin_issue", OwnerID: issueID, Locale: "zh-Hans", ChecksumSHA256: sha, UploadStatus: "completed", ScanStatus: "pending", DetectedMIMEType: "application/pdf"}
			fields := map[string]any{"series": "general", "locale": "zh-Hans", "preserveHistoricalReading": true}
			key := "completion-1"
			checksum := sha
			switch tc.name {
			case "not general":
				fields["series"] = "children"
			case "missing series":
				delete(fields, "series")
			case "not Hans":
				fields["locale"] = "zh-Hant"
			case "notify":
				fields["notifySubscribers"] = true
			case "automatic":
				fields["autoPublish"] = true
			case "source":
				fields["historySource"] = historySource{number, issue.IssueDate, sha}
			case "online":
				fields["onlinePublication"] = "pdf_only"
			case "online version":
				fields["onlineVersion"] = 0
			case "modern":
				number = 1739
			case "no number":
				issue.IssueNumber = nil
			case "zero":
				number = 0
			case "stale":
				issue.Version++
			case "no key":
				key = ""
			case "wrong checksum":
				asset.ChecksumSHA256 = strings.Repeat("b", 64)
			case "bad checksum":
				checksum = strings.Repeat("A", 64)
			case "not completed":
				asset.UploadStatus = "pending"
			case "mime":
				asset.DetectedMIMEType = "text/plain"
			case "visibility":
				asset.Visibility = "public"
			case "purpose":
				asset.Purpose = "other"
			case "infected":
				asset.ScanStatus = "infected"
			case "asset name":
				asset.OriginalFileName = "wrong.pdf"
			case "owner":
				asset.OwnerID = "other"
			case "internal digest":
				fields["historyPDFSHA256"] = sha
			case "forged attachment":
				delete(fields, "preserveHistoricalReading")
				fields["verifiedAttachmentSHA256"] = sha
			case "legacy mismatch":
				asset.ChecksumSHA256 = strings.Repeat("b", 64)
				fallthrough
			case "legacy":
				delete(fields, "preserveHistoricalReading")
			}
			repo := &preserveReadingRepository{apiRepository: apiRepository{issue: issue}}
			uploads := &apiUploads{completed: asset}
			handler := testHandlerWithUploads(repo, uploads)
			run := func(route, scope string, want int) {
				t.Helper()
				raw, err := json.Marshal(fields)
				if err != nil {
					t.Fatal(err)
				}
				req := httptest.NewRequest("POST", "/api/admin/bulletins/"+issueID+route, bytes.NewReader(raw))
				trusted(req, "cms:bulletins:"+scope)
				req.Header.Set("If-Match", `"3"`)
				if key != "" && scope == "write" {
					req.Header.Set("Idempotency-Key", key)
				}
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, req)
				if w.Code != want {
					t.Fatalf("%s status %d want %d body %s", route, w.Code, want, w.Body.String())
				}
			}
			if tc.publish != 0 {
				run("/publish", "publish", tc.publish)
				if (tc.publish == 202) != repo.published.PreserveHistoricalReading {
					t.Fatal("unexpected publication dispatch")
				}
			}
			fields["title"], fields["subtitle"], fields["fileName"] = "Weekly", "", "1738-zh-Hans.pdf"
			fields["sizeBytes"], fields["mimeType"], fields["checksumSha256"] = 128, "application/pdf", checksum
			if tc.name == "file name" {
				fields["fileName"] = "weekly.pdf"
			}
			const path = "/assets/asset-1/complete"
			run(path, "write", tc.complete)
			if tc.complete != 200 {
				if uploads.serviceGrantCalls != 0 || repo.put.PDFAssetID != "" {
					t.Fatal("unsafe attachment")
				}
				if (tc.complete == 400 || tc.complete == 412 || tc.name == "modern" || tc.name == "no number" || tc.name == "zero") && uploads.completeCalls != 0 {
					t.Fatal("invalid request reached asset completion")
				}
				return
			}
			legacy := sha256.Sum256([]byte(`{"Version":3,"AssetID":"asset-1","Input":{"series":"general","locale":"zh-Hans","title":"Weekly","subtitle":"","fileName":"1738-zh-Hans.pdf","mimeType":"application/pdf","sizeBytes":128,"checksumSha256":"` + sha + `"}}`))
			command := repo.put.CompletionCommand
			if tc.name == "legacy" || tc.name == "legacy mismatch" {
				want := sha
				if tc.name == "legacy mismatch" {
					want = ""
				}
				if repo.put.VerifiedAttachmentSHA256 != want {
					t.Fatal("incorrect verified attachment checksum")
				}
				if command.InputHash != legacy || repo.put.HistoryPDFSHA256 != "" || repo.put.PreserveHistoricalReading {
					t.Fatal("legacy digest changed")
				}
				return
			}
			if !repo.put.PreserveHistoricalReading || repo.put.HistoryPDFSHA256 != asset.ChecksumSHA256 || command.Key != key || command.InputHash == legacy {
				t.Fatal("unbound preservation")
			}
			repo.receipt = command
			run(path, "write", 200)
			fields["preserveHistoricalReading"] = false
			run(path, "write", 409)
			if uploads.completeCalls != 1 || uploads.serviceGrantCalls != 1 {
				t.Fatal("replayed asset mutation")
			}
		})
	}
}
