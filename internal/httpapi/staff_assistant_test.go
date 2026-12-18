package httpapi

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/staffassistant"
)

type suggestionStub struct{ calls int }

func (s *suggestionStub) Suggest(_ context.Context, actor string, codes []string) (staffassistant.Intent, error) {
	s.calls++
	if actor != "staff" || len(codes) != 1 || codes[0] != "shuttle" {
		return staffassistant.Intent{}, staffassistant.ErrInvalid
	}
	return staffassistant.Intent{V: 1, Action: "clarify", Key: "direction", Scope: "none"}, nil
}
func TestSuggestionScopeAndTransport(t *testing.T) {
	svc := &suggestionStub{}
	h := NewWithContent(nil, nil, nil, nil, "api-gateway", "fixture", false).WithStaffAssistant(svc).Routes()
	const scope = "ai:webui:admin"
	for _, tc := range []struct {
		scope, body string
		code        int
	}{
		{"ai:webui:use", "[]", 403}, {"cms:staff-assistant:use", "[]", 403}, {"cms:pages:write", "[]", 403}, {scope, `{"raw":"not allowed"}`, 400}, {scope, strings.Repeat(" ", 513), 400}, {scope, `["shuttle"]`, 200},
	} {
		r := httptest.NewRequest("POST", "/api/admin/staff-assistant/registration/suggest", strings.NewReader(tc.body))
		for k, v := range map[string]string{"Content-Type": "application/json", "Dapr-Caller-App-Id": "api-gateway", "dapr-api-token": "fixture", "X-HHC-Auth-Provider": "account-api", "X-HHC-User-ID": "staff", "X-HHC-Scopes": tc.scope} {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.code || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Errorf("got %d, want %d", w.Code, tc.code)
		}
	}
	if svc.calls != 1 {
		t.Fatal("request bypassed input or authorization check")
	}
}

func (s *suggestionStub) SuggestConsole(_ context.Context, actor string, codes []string) (staffassistant.ConsoleSuggestion, error) {
	s.calls++
	if actor != "staff" || len(codes) != 1 || codes[0] != "news" {
		return staffassistant.ConsoleSuggestion{}, staffassistant.ErrInvalid
	}
	return staffassistant.ConsoleSuggestion{Version: 1, Task: "news.guide"}, nil
}
func TestConsoleIndependentOfRegistration(t *testing.T) {
	svc := &suggestionStub{}
	h := NewWithContent(nil, nil, nil, nil, "api-gateway", "fixture", false).WithConsoleAssistant(svc).Routes()
	const scope = "ai:webui:admin"
	for _, tc := range []struct {
		path, scope, body string
		code              int
	}{
		{"suggest", "*", `["news"]`, 403},
		{"suggest", "cms:news:read", `["news"]`, 403}, {"suggest", scope, `{"text":"sample"}`, 400}, {"suggest?x=1", scope, `["news"]`, 400}, {"registration/suggest", scope, `["shuttle"]`, 503}, {"suggest", scope, `["news"]`, 200},
	} {
		r := httptest.NewRequest("POST", "/api/admin/staff-assistant/"+tc.path, strings.NewReader(tc.body))
		for k, v := range map[string]string{"Content-Type": "application/json", "Dapr-Caller-App-Id": "api-gateway", "dapr-api-token": "fixture", "X-HHC-Auth-Provider": "account-api", "X-HHC-User-ID": "staff", "X-HHC-Scopes": tc.scope} {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.code || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") || tc.code == 200 && !strings.Contains(w.Body.String(), `"task":"news.guide"`) {
			t.Fatalf("status %d, want %d", w.Code, tc.code)
		}
	}
	if svc.calls != 1 {
		t.Fatal("bypassed console boundary")
	}
}
