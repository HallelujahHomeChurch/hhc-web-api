package staffassistant

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/airesponses"
)

func TestSuggestOnlyApprovedTerms(t *testing.T) {
	calls, reservations := 0, 0
	key := "outstanding"
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		if json.Unmarshal(raw, &body) != nil || body["model"] != "assistant" || body["store"] != false || body["input"] != "部分繳費 幾人" || strings.Contains(string(raw), "test-actor") || body["tools"] != nil {
			t.Error("unexpected input")
		}
		json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": `{"key":"` + key + `"}`}}}}})
	}))
	defer server.Close()
	var audit []Event
	svc := SuggestionService{Client: airesponses.Azure(server.URL, "assistant", "key", "policy", server.Client()), Reserve: func(context.Context, string) error { reservations++; return nil }, Audit: func(e Event) { audit = append(audit, e) }}
	suggest := func(codes ...string) (Intent, error) { return svc.Suggest(t.Context(), "test-actor", codes) }
	for _, codes := range [][]string{nil, {"unknown"}, {"test-actor", "pay"}, {"publish"}, {"passport"}, {"fee", "SQL"}, {"count"}, {"shuttle", "checkin"}, {"fee", "shuttle"}} {
		if _, err := suggest(codes...); err != ErrInvalid {
			t.Fatal("invalid terms accepted")
		}
	}
	if calls != 0 || reservations != 0 {
		t.Fatal("invalid request left service")
	}
	if i, err := suggest("partial", "count"); err != nil || i.Key != "outstanding" {
		t.Fatal("suggestion failed", err)
	}
	for _, key = range []string{"check_in", "annual", "unknown", "shuttle_back", "publish"} {
		if _, err := suggest("partial", "count"); err != ErrInvalid {
			t.Fatal("bad model output")
		}
	}
	svc.Reserve = func(context.Context, string) error { return ErrLimit }
	if _, err := suggest("shuttle"); err != ErrLimit || calls != 6 || audit[len(audit)-1].Outcome != "limited" {
		t.Fatal("quota")
	}
}

func TestDirectionAndInvalidResponses(t *testing.T) {
	for _, code := range []string{"out", "back", ""} {
		terms := []string{"shuttle"}
		if code != "" {
			terms = append(terms, code)
		}
		_, keys, err := candidates(terms)
		if err != nil || len(keys) != 1 || keys[0] != map[string]string{"out": "shuttle_out", "back": "shuttle_back", "": "direction"}[code] {
			t.Fatal("direction")
		}
	}
	for _, text := range []string{`{"status":"incomplete"}`, `{"status":"completed","output":[{"type":"function_call"}]}`, `{"status":"completed","output":[{"type":"message","status":"completed","content":[{"type":"output_text","text":"{\\"key\\":\\"review\\",\\"url\\":\\"/\\"}"}]}]}`} {
		if _, err := parseSuggestion([]byte(text), []string{"review"}); err == nil {
			t.Fatal("unexpected response")
		}
	}
}
