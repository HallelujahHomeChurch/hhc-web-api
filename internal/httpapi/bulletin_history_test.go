package httpapi

import (
	"bytes"
	"encoding/json"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/assetclient"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/bulletins"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHistorySourcePublish(t *testing.T) {
	n := 1730
	sha := strings.Repeat("a", 64)
	for _, tc := range []struct {
		name   string
		status int
	}{{"match", 202}, {"original", 202}, {"processing", 409}, {"unscanned", 409}, {"visibility", 409}, {"scan", 409}, {"checksum", 409}, {"date", 409}, {"existing", 409}, {"notify", 400}, {"auto", 400}} {
		t.Run(tc.name, func(t *testing.T) {
			i := bulletinIssue()
			i.IssueNumber = &n
			i.Version = 2
			i.Versions = []bulletins.Version{{Series: "general", Locale: "zh-Hant", PDFAssetID: "asset-1", PDFFileName: "1730.pdf", Status: "draft"}}
			a := assetclient.Asset{ID: "asset-1", Namespace: "cms.weekly.pdf", Purpose: "weekly_bulletin", Visibility: "private", OwnerService: "hhc-web-api", OwnerType: "bulletin_issue", OwnerID: i.ID, Locale: "zh-Hant", ChecksumSHA256: sha, UploadStatus: "completed", ScanStatus: "clean", ProcessingStatus: "ready", DetectedMIMEType: "application/pdf"}
			body := map[string]any{"series": "general", "locale": "zh-Hant", "historySource": historySource{n, i.IssueDate, sha}}
			switch tc.name {
			case "original":
				a.ProcessingStatus = "not_required"
				a.ProcessingReadiness = &assetclient.ProcessingReadiness{Version: 1, State: "ready"}
				a.SafetyEvidence = &assetclient.SafetyEvidence{Kind: "scanned"}
			case "processing":
				a.ProcessingStatus = "pending"
			case "unscanned":
				a.ScanSignature = "trusted-bulletin-watermark-v1"
			case "visibility":
				a.Visibility = "public"
			case "scan":
				a.ScanStatus = "pending"
			case "checksum":
				a.ChecksumSHA256 = strings.Repeat("b", 64)
			case "date":
				i.IssueDate = "2020-01-01"
			case "existing":
				i.Versions = append(i.Versions, i.Versions[0])
			case "notify":
				body["notifySubscribers"] = true
			case "auto":
				body["onlinePublication"] = "continue_automatic"
			}
			raw, _ := json.Marshal(body)
			r := httptest.NewRequest("POST", "/api/admin/bulletins/issue-1/publish", bytes.NewReader(raw))
			trusted(r, "cms:bulletins:publish")
			r.Header.Set("If-Match", `"2"`)
			w := httptest.NewRecorder()
			testHandlerWithUploads(&apiRepository{issue: i}, &apiUploads{completed: a}).ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Fatalf("got %d want %d", w.Code, tc.status)
			}
		})
	}
}
