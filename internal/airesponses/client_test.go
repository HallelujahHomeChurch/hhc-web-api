package airesponses

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/openai/openai-go/v4/option"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

const payload = `{"model":"deployment","store":false,"background":false,"input":"synthetic"}`

func TestRouting(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "ambient")
	t.Setenv("OPENAI_BASE_URL", "https://invalid.invalid/")
	for _, tc := range []struct {
		status   int
		code     string
		switches bool
	}{
		{200, "", false}, {429, "insufficient_quota", true}, {429, "credit_balance_exhausted", true}, {429, "project_spend_limit_exceeded", true}, {429, "api_key_spend_limit_exceeded", true}, {429, "organization_usage_limit_exceeded", true}, {429, "organization_spend_limit_exceeded", true},
		{429, "rate_limit_exceeded", false}, {429, "", false}, {500, "insufficient_quota", false}, {401, "invalid_api_key", false}, {403, "forbidden", false}, {302, "", false},
	} {
		t.Run(http.StatusText(tc.status)+tc.code, func(t *testing.T) {
			calls := 0
			tr := transportFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				data, _ := io.ReadAll(r.Body)
				var req map[string]any
				if json.Unmarshal(data, &req) != nil || req["store"] != false || req["input"] != "synthetic" {
					t.Fatal("payload changed")
				}
				status, body := 200, `{"status":"completed"}`
				if calls == 1 {
					if r.URL.String() != "https://api.openai.com/v1/responses" || r.Header.Get("Authorization") != "Bearer direct" || r.Header.Get("api-key")+r.Header.Get("x-policy-id") != "" || req["model"] != "direct-model" {
						t.Fatal("primary credential or model")
					}
					status = tc.status
					if status != 200 {
						body = `{"error":{"code":"` + tc.code + `"}}`
					}
				} else if r.URL.String() != "https://fixture.openai.azure.com/openai/v1/responses" || r.Header.Get("Authorization") != "" || r.Header.Get("api-key") != "azure" || r.Header.Get("x-policy-id") != "policy" || string(data) != payload {
					t.Fatal("Azure isolation")
				}
				return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}, "Location": {"https://invalid.invalid/"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
			})
			client := &http.Client{Transport: tr}
			c := Azure("https://fixture.openai.azure.com", "deployment", "azure", "policy", client)
			c.primary = service("https://api.openai.com/v1/", client, option.WithAPIKey("direct"))
			c.model = "direct-model"
			r, err := c.Do(t.Context(), []byte(payload), 1024)
			if err != nil || calls != 1 && !tc.switches || tc.switches && (calls != 2 || r.Provider != "azure-openai" || r.Status != 200) || !tc.switches && r.Status != tc.status {
				t.Fatalf("calls=%d status=%d err=%v", calls, r.Status, err)
			}
		})
	}
}

func TestProxyRequiredAndNoDirectBypass(t *testing.T) {
	c := Azure("https://fixture.openai.azure.com", "deployment", "azure", "policy", nil)
	for _, v := range []string{"", "file:///", "https://user@proxy", "http://proxy/x", "https://proxy?q=1", "https://proxy/#x"} {
		if _, err := c.WithPrimary(v, "direct", "direct-model"); err == nil {
			t.Fatal("accepted invalid proxy")
		}
	}
	calls := 0
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "CONNECT" || r.Host != "api.openai.com:443" || r.Header.Get("Authorization")+r.Header.Get("api-key") != "" {
			t.Error("unsafe tunnel")
		}
		w.WriteHeader(403)
	}))
	defer proxy.Close()
	primary, err := c.WithPrimary(proxy.URL, "direct", "direct-model")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = primary.Do(t.Context(), []byte(payload), 1024); err == nil || calls != 1 {
		t.Fatal("expected one proxy refusal", calls, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = primary.Do(ctx, []byte(payload), 1024); err != context.Canceled {
		t.Fatal("cancellation lost")
	}
}

func TestOptInNeedsDedicatedCredentials(t *testing.T) {
	for _, host := range []string{"fixture.openai.azure.com", "fixture.cognitiveservices.azure.com", "fixture.services.ai.azure.com"} {
		c := Azure("https://"+host+"/", "deployment", "key", "policy", nil)
		env := map[string]string{"OPENAI_API_KEY": "unrelated", "CMS_OPENAI_API_KEY": "fixture", "CMS_OPENAI_PROXY_URL": "http://proxy.invalid", "CMS_OPENAI_TRANSLATION_MODEL": "primary"}
		get := func(k string) string { return env[k] }
		if client, err := c.OptIn(get, "SUMMARY"); err != nil || client != c || client.primary != nil {
			t.Fatal("opt in leaked between workloads")
		}
		if client, err := c.OptIn(get, "TRANSLATION"); err != nil || client.primary == nil {
			t.Fatal("missing primary")
		}
		env["CMS_OPENAI_ASSISTANT_MODEL"] = "primary"
		if _, err := c.OptIn(get, "ASSISTANT"); err == nil {
			t.Fatal("assistant reused a CMS key")
		}
	}
}
