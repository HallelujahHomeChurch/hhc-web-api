package staffassistant

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/airesponses"
)

func TestConsoleCatalog(t *testing.T) {
	for topic := range topics {
		_, keys, err := consoleCandidates([]string{topic, "how"})
		if err != nil || keys[0] != topic+".guide" {
			t.Fatal(topic)
		}
	}
	for _, bad := range [][]string{nil, {"news", "news"}, {"news", "users"}, {"count"}, {"register"}, {"news", "post"}, {"users", "test-agent"}, {"users", "https://invalid.invalid"}, {"users", "count", "count"}} {
		if _, _, err := consoleCandidates(bad); err != ErrInvalid {
			t.Fatal(bad)
		}
	}
}
func TestConsoleReadOnlySuggestion(t *testing.T) {
	attempts := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Input string
			Tools any
			Store *bool
		}
		if json.NewDecoder(r.Body).Decode(&input) != nil || input.Input != "消息與聲明 草稿 多少" || input.Tools != nil || input.Store == nil || *input.Store {
			t.Error("prompt boundary")
		}
		key := r.Header.Get("api-key")
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": `{"key":"` + key + `"}`}}}}})
	}))
	defer server.Close()
	svc := SuggestionService{Reserve: func(context.Context, string) error { attempts++; return nil }, Audit: func(e Event) {
		if e.Action != "console_task" {
			t.Error(e.Action)
		}
	}}
	for _, key := range []string{"news.drafts", "users.total", "news.publish", "unknown", "news.drafts\",\"url\":\"/"} {
		svc.Client = airesponses.Azure(server.URL, "fixture", key, "policy", server.Client())
		got, err := svc.SuggestConsole(t.Context(), "synthetic", []string{"news", "draft", "count"})
		if key == "news.drafts" {
			if err != nil || got != (ConsoleSuggestion{1, key}) {
				t.Fatalf("got %v %v", got, err)
			}
		} else if err != ErrInvalid {
			t.Fatal("untrusted result", err)
		}
	}
	_, err := svc.SuggestConsole(t.Context(), "synthetic", []string{"unknown"})
	if err != ErrInvalid || attempts != 5 {
		t.Error("invalid consumed quota")
	}
}

func TestConsoleOperations(t *testing.T) {
	if len(operationKinds) != len(topics) {
		t.Fatal("missing console topics")
	}
	for topic, kinds := range operationKinds {
		for _, kind := range kinds {
			words, keys, err := consoleCandidates([]string{"agent", topic, kind})
			if err != nil || len(keys) != 1 || keys[0] != topic+"."+kind || len(words) != 2 || words[1] == "" {
				t.Fatal(topic, kind, err)
			}
		}
	}
	for _, codes := range [][]string{{"agent", "news", "op_publish", "op_update"}, {"agent", "news", "op_create", "delivery"}, {"agent", "news", "op_create", "vehicle"}, {"agent", "bookings", "op_approve", "venue", "vehicle"}, {"agent", "news"}, {"agent", "news", "op_publish", "users"}, {"agent", "news", "op_publish", "op_publish"}, {"agent", "news", "https://invalid.invalid"}, {"agent", "roles", "op_publish"}, {"agent", "users", "op_remove"}, {"op_create", "news"}, {"news", "agent", "op_create"}} {
		if _, _, err := consoleCandidates(codes); err != ErrInvalid {
			t.Fatalf("unsupported input %v", codes)
		}
	}
	_, options, err := consoleCandidates([]string{"agent", "news", "draft", "edit"})
	if err != nil || len(options) != 2 || options[0] != "news.op_create" || options[1] != "news.op_update" {
		t.Fatal("draft options", options, err)
	}
	_, keys, err := consoleCandidates([]string{"agent", "news", "op_create", "draft"})
	if err != nil || len(keys) != 1 || keys[0] != "news.op_create" {
		t.Fatalf("wrong candidates %v %v", keys, err)
	}
}

func TestConsoleOperationInference(t *testing.T) {
	answer := "news.op_create"
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Input string
			Store *bool
			Tools any
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.Input != "消息與聲明 新增 草稿" || body.Store == nil || *body.Store || body.Tools != nil {
			t.Error("only controlled terms may reach inference")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": `{"key":"` + answer + `"}`}}}}})
	}))
	defer server.Close()
	calls := 0
	svc := SuggestionService{Client: airesponses.Azure(server.URL, "fixture", "mock", "policy", server.Client()), Reserve: func(context.Context, string) error { calls++; return nil }, Audit: func(Event) {}}
	codes := []string{"agent", "news", "op_create", "draft"}
	got, err := svc.SuggestConsole(t.Context(), "synthetic", codes)
	if err != nil || got.Task != answer {
		t.Fatalf("valid operation %v %v", got, err)
	}
	for _, key := range []string{"news.op_publish", "users.op_create", "unknown"} {
		answer = key
		if _, err := svc.SuggestConsole(t.Context(), "synthetic", codes); err != ErrInvalid {
			t.Fatal("mismatch accepted", key)
		}
	}
	if _, err := svc.SuggestConsole(t.Context(), "synthetic", []string{"agent", "news", "op_create", "raw text"}); err != ErrInvalid || calls != 4 {
		t.Fatal("invalid input reached provider")
	}
}
