package airesponses

import (
	"github.com/google/uuid"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestPrivateRoutes(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "POST" || r.Header.Get("api-key") != "" || r.Header.Get("x-policy-id") != "" || uuid.Validate(r.Header.Get("X-Request-ID")) != nil {
			t.Error("cross-provider headers")
		}
		caller := map[string]string{"translation": "CMS", "summary": "CMS", "recognition": "PDF", "classification": "PDF", "assistant": "ASSISTANT"}[strings.Split(r.URL.Path, "/")[3]]
		if caller == "" || r.Header.Get("Authorization") != "Bearer "+strings.Repeat(caller, 12) {
			t.Error("scope")
		}
		w.Header().Set("X-AI-Provider", "azure")
		w.Header().Set("X-AI-Model", "fixture")
		w.Write([]byte(`{"status":"completed"}`))
	}))
	defer srv.Close()
	env := map[string]string{"HHC_AI_URL": "https://hhc-ai-api.internal"}
	get := func(k string) string { return env[k] }
	for _, work := range []string{"TRANSLATION", "SUMMARY", "ASSISTANT", "CLASSIFICATION", "RECOGNITION"} {
		owner := privateOwner[work]
		key := "HHC_AI_" + owner + "_TOKEN"
		env[key] = strings.Repeat(owner, 12)
		c, err := (*Client)(nil).OptIn(get, work)
		if err != nil {
			t.Fatal(err)
		}
		c.remote.client = srv.Client()
		c.remote.endpoint = strings.Replace(c.remote.endpoint, env["HHC_AI_URL"], srv.URL, 1)
		got, err := c.Do(t.Context(), []byte(payload), 1024)
		if err != nil || got.Provider != "azure-openai" || got.Model != "fixture" {
			t.Fatal(got, err)
		}
		env["HHC_AI_URL"] = "https://outside.invalid"
		if _, err = c.OptIn(get, work); err == nil {
			t.Fatal("external origin")
		}
		env["HHC_AI_URL"] = "https://hhc-ai-api.internal"
		delete(env, key)
		if _, err = c.OptIn(get, work); err == nil {
			t.Fatal("missing token allowed")
		}
	}
	if calls.Load() != 5 {
		t.Fatal(calls.Load())
	}
}
