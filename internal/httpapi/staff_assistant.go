package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/staffassistant"
)

type Assistant interface {
	Suggest(context.Context, string, []string) (staffassistant.Intent, error)
}

func (h *Handler) WithStaffAssistant(service Assistant) *Handler {
	h.assistant = service
	return h
}

type ConsoleAssistant interface {
	SuggestConsole(context.Context, string, []string) (staffassistant.ConsoleSuggestion, error)
}

func (h *Handler) WithConsoleAssistant(service ConsoleAssistant) *Handler {
	h.consoleAssistant = service
	return h
}
func (h *Handler) suggestConsole(w http.ResponseWriter, r *http.Request) {
	if h.consoleAssistant == nil {
		writeError(w, 503, "unavailable", "Assistant is disabled.")
		return
	}
	serveSuggestion(w, r, h.consoleAssistant.SuggestConsole)
}

func (h *Handler) suggestRegistration(w http.ResponseWriter, r *http.Request) {
	if h.assistant == nil {
		writeError(w, 503, "unavailable", "Assistant is disabled.")
		return
	}
	serveSuggestion(w, r, h.assistant.Suggest)
}

func serveSuggestion[T any](w http.ResponseWriter, r *http.Request, suggest func(context.Context, string, []string) (T, error)) {
	var codes []string
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 512))
	if err != nil || kind != "application/json" || r.URL.ForceQuery || r.URL.RawQuery != "" || json.Unmarshal(raw, &codes) != nil {
		writeError(w, 400, "unsupported", "Expected approved task terms.")
		return
	}
	i, err := suggest(r.Context(), actor(r), codes)
	switch err {
	case nil:
		writeData(w, 200, i, nil)
	case staffassistant.ErrInvalid:
		writeError(w, 400, "unsupported", "Please select a task.")
	case staffassistant.ErrLimit:
		writeError(w, 429, "limited", "Assistant limit reached.")
	default:
		writeError(w, 503, "unavailable", "Assistant unavailable.")
	}
}
