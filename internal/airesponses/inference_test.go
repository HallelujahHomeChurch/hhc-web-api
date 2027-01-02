package airesponses

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

type syntheticTransport func(*http.Request) (*http.Response, error)

func (s syntheticTransport) RoundTrip(r *http.Request) (*http.Response, error) { return s(r) }

func testSettings(t *testing.T, purpose string) map[string]string {
	t.Helper()
	b, err := os.ReadFile("../../infra/private-ai.json")
	var cfg struct{ Origin string }
	if err != nil || json.Unmarshal(b, &cfg) != nil {
		t.Fatal("manifest unavailable")
	}
	return map[string]string{"HHC_AI_URL": cfg.Origin, prefix(purpose) + "_TOKEN": strings.Repeat("a", 64), prefix(purpose) + "_REVISION": "pinned"}
}
func TestInferenceServiceContract(t *testing.T) {
	for _, purpose := range purposes {
		t.Run(purpose, func(t *testing.T) {
			settings := testSettings(t, purpose)
			c, err := New(func(k string) string { return settings[k] }, purpose)
			if err != nil {
				t.Fatal(err)
			}
			job := WithReviewJob(context.Background(), "job")
			id := RequestID(WithReviewPass(job, 1), "page")
			if !validID(id) || id != RequestID(WithReviewPass(job, 1), "page") || id == RequestID(WithReviewPass(job, 2), "page") || RequestID(context.Background(), "page") != "" {
				t.Fatal("bad operation identity")
			}
			calls := 0
			c.inference.client.Transport = syntheticTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != "POST" || r.URL.String() != settings["HHC_AI_URL"]+"/priv/inference/v1" || len(r.Header) != 3 ||
					r.Header.Get("X-HHC-AI-Purpose") != purpose || r.Header.Get("X-HHC-AI-Service-Token") != settings[prefix(purpose)+"_TOKEN"] {
					t.Fatal("wrong request")
				}
				var payload struct {
					V                                    int
					RequestID, Purpose, ExpectedRevision string
					Input                                Input
				}
				want := ""
				if purpose == "evaluation" || purpose == "translation-eval" {
					want = "pinned"
				}
				if json.NewDecoder(r.Body).Decode(&payload) != nil || payload.RequestID != id || payload.V != 1 || payload.Purpose != purpose || payload.ExpectedRevision != want || payload.Input.Text != "data" {
					t.Fatal("invalid payload")
				}
				b, _ := json.Marshal(Inference{V: 1, Output: "ok", Receipts: []Receipt{{V: 1, RequestID: id, Purpose: purpose, Provider: "azure", Model: "model", Revision: "pinned", Route: "primary", AttemptID: OperationID("attempt"), Outcome: "succeeded", Usage: &Usage{InputTokens: 10, OutputTokens: 5, ReasoningTokens: 2}}}})
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(b)))}, nil
			})
			out, err := c.Infer(job, id, Input{Text: "data"}, 20)
			if err != nil || out.Output != "ok" || calls != 1 {
				t.Fatal("unexpected result")
			}
			for _, input := range []Input{{}, {Text: strings.Repeat("😀", 500001)}, {Text: "ok", Images: []string{"https://wrong.invalid"}}, {Text: "ok", ResponseSchema: &Schema{Name: "ok", Schema: json.RawMessage("null")}}} {
				if _, err := c.Infer(job, id, input, 20); err == nil || calls != 1 {
					t.Fatal("invalid input sent")
				}
			}
		})
	}
}
func TestInvalidSettingsAndReceipts(t *testing.T) {
	purpose := "evaluation"
	for key, value := range map[string]string{"HHC_AI_URL": "https://invalid.invalid", "HHC_AI_EVALUATION_TOKEN": "", "HHC_AI_EVALUATION_REVISION": "", "HHC_AI_TRANSLATION_TOKEN": strings.Repeat("a", 64), "AZURE_OPENAI_API_KEY": "disabled", "HHC_AI_PDF_TOKEN": "retired"} {
		settings := testSettings(t, purpose)
		settings[key] = value
		if _, err := New(func(k string) string { return settings[k] }, purpose); err == nil {
			t.Fatal(key)
		}
	}
	id := OperationID("test")
	settings := testSettings(t, purpose)
	c, err := New(func(k string) string { return settings[k] }, purpose)
	if err != nil {
		t.Fatal(err)
	}
	r := Receipt{V: 1, RequestID: id, Purpose: purpose, Provider: "azure", Model: "model", Revision: "pinned", Route: "primary", AttemptID: OperationID("attempt"), Outcome: "succeeded"}
	for _, bad := range []func(*Receipt){func(r *Receipt) { r.Purpose = "summary" }, func(r *Receipt) { r.Revision = "other" }, func(r *Receipt) { r.Usage = &Usage{ReasoningTokens: 1} }, func(r *Receipt) { r.Route = "fallback" }, func(r *Receipt) { r.AttemptID = "invalid" }} {
		copy := r
		bad(&copy)
		if c.inference.validReceipts(id, []Receipt{copy}) {
			t.Fatal("bad receipt accepted")
		}
	}
	if validAccounting([]byte(`{"receipts":[{"usage":{},"cost":null}]}`)) || validAccounting([]byte(`{"receipts":[{"usage":null}]}`)) {
		t.Fatal("missing cost or usage")
	}
	for code, want := range map[int]error{409: ErrReplay, 429: ErrLimited, 503: ErrUnknown, 307: ErrUnavailable} {
		calls := 0
		c.inference.client.Transport = syntheticTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			return &http.Response{StatusCode: code, Header: http.Header{"Location": {"https://invalid.invalid"}}, Body: io.NopCloser(strings.NewReader(`{"receipts":[]}`))}, nil
		})
		if _, err := c.Infer(t.Context(), id, Input{Text: "ok"}, 10); !errors.Is(err, want) || calls != 1 {
			t.Fatalf("unexpected handling of %d", code)
		}
	}
}
