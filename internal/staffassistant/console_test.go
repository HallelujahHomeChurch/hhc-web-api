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
