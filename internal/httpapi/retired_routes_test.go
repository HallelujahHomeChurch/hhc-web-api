package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRetiredSuggestionRoutesAreAbsent(t *testing.T) {
	h := NewWithContent(nil, nil, nil, nil, "api-gateway", "fixture", false).Routes()
	for _, suffix := range []string{"suggest", "registration/suggest"} {
		for _, scope := range []string{"", "ai:webui:use", "ai:webui:admin", "cms:pages:write", "*"} {
			r := httptest.NewRequest(http.MethodPost, "/api/admin/staff-assistant/"+suffix, strings.NewReader(`["news"]`))
			if scope != "" {
				for k, v := range map[string]string{"Content-Type": "application/json", "Dapr-Caller-App-Id": "api-gateway", "dapr-api-token": "fixture", "X-HHC-Auth-Provider": "account-api", "X-HHC-User-ID": "staff", "X-HHC-Scopes": scope} {
					r.Header.Set(k, v)
				}
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != http.StatusNotFound && !(scope == "" && w.Code == http.StatusUnauthorized) {
				t.Errorf("retired %s scope %q returned %d", suffix, scope, w.Code)
			}
		}
	}
}
