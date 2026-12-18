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
		wantRoute := ""
		if r.URL.Path == "/priv/v1/recognition/responses" {
			wantRoute = "terra-v2"
		}
		if r.Header.Get("X-AI-Recognition-Route") != wantRoute {
			t.Error("wrong recognition route", r.URL.Path)
		}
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
		legacyKey := "AZURE_OPENAI_API_KEY"
		if owner == "ASSISTANT" {
			legacyKey = "STAFF_ASSISTANT_AZURE_API_KEY"
		}
		env[legacyKey] = "fixture"
		if _, err := (*Client)(nil).OptIn(get, work); err == nil {
			t.Error("mixed provider credentials allowed", work)
		}
		delete(env, legacyKey)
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

func TestReviewLostResponseRetainsLedgerIdentity(t *testing.T) {
	ids := make(chan string, 4)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ids <- r.Header.Get("X-Request-ID")
		http.Error(w, "unknown", 502)
	}))
	defer srv.Close()
	p := privateRoute{client: srv.Client(), endpoint: srv.URL, token: strings.Repeat("fixture", 8)}
	for _, job := range []string{"conversion/a", "conversion/a", "conversion/a", "conversion/b"} {
		pass := 0
		if len(ids) == 2 {
			pass = 1
		}
		ctx := WithReviewPass(WithReviewJob(t.Context(), job), pass)
		if _, err := p.do(ctx, []byte(payload), 1024); err == nil {
			t.Fatal("accepted ambiguous result")
		}
	}
	first, retry, second, other := <-ids, <-ids, <-ids, <-ids
	if first != retry || first == second || first == other || uuid.MustParse(first).Version() != 4 {
		t.Fatal("unsafe ledger identities")
	}
}

func TestReclaimedPageSharesItsOriginalPassIDs(t *testing.T) {
	seen := map[string]bool{}
	for _, job := range []string{"recognition/a/1", "recognition/a/2", "recognition/b/1", "layout/a", "classify/a"} {
		for pass := range 4 {
			id := func() string { return privateRequestID(WithReviewPass(WithReviewJob(t.Context(), job), pass)) }
			first := id()
			if seen[first] || first != id() {
				t.Fatal("lost or duplicate pass identity")
			}
			seen[first] = true
		}
	}
}
