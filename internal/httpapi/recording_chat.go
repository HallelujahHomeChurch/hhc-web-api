package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/recordings"
)

func (h *Handler) memberPostChatMessage(w http.ResponseWriter, r *http.Request) {
	var input recordings.ChatInput
	if !broadcastDecode(w, r, &input, 4096) {
		return
	}
	receipt, created, err := h.recordings.PostChatMessage(r.Context(), r.PathValue("id"), actor(r), input)
	switch {
	case errors.Is(err, recordings.ErrChatClosed):
		writeError(w, 409, "chat_closed", "Chat is closed.")
	case errors.Is(err, recordings.ErrChatMuted):
		writeError(w, 403, "chat_muted", "Messaging is disabled for this member.")
	case errors.Is(err, recordings.ErrChatRate):
		w.Header().Set("Retry-After", strconv.Itoa(int(recordings.ChatSendInterval/time.Second)))
		writeError(w, 429, "chat_rate_limited", "Try again shortly.")
	case err != nil:
		interactionError(w, err)
	case created:
		writeData(w, 201, receipt, nil)
	default:
		writeData(w, 200, receipt, nil)
	}
}

// Bound each authorization lease. Reconnection traverses the Gateway and
// rechecks account admission, entitlement and legal acknowledgement.
func (h *Handler) memberChatEvents(w http.ResponseWriter, r *http.Request) {
	room, user := r.PathValue("id"), actor(r)
	after := int64(-1)
	if raw := r.Header.Get("Last-Event-ID"); raw != "" {
		prefix, seq, ok := strings.Cut(raw, ":")
		n, err := strconv.ParseInt(seq, 10, 64)
		if !ok || err != nil || n <= 0 || prefix != room {
			writeError(w, 409, "invalid_chat_cursor", "Refresh this room.")
			return
		}
		after = n
	}
	wake, cancel, err := h.recordings.OpenChat(room, user)
	if err != nil {
		interactionError(w, err)
		return
	}
	defer cancel()
	ctx, stop := context.WithTimeout(r.Context(), 25*time.Second)
	defer stop()
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	control := http.NewResponseController(w)
	started := false
	for ctx.Err() == nil {
		events, err := h.recordings.ReadChat(ctx, room, user, after, !started && after > 0)
		if err != nil {
			if !started {
				interactionError(w, err)
			}
			return
		}
		if !started {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("X-Accel-Buffering", "no")
			started = true
		}
		if after < 0 {
			after = 0
		}
		if len(events) == 0 {
			if _, err = io.WriteString(w, ": ready\n\n"); err != nil {
				return
			}
		}
		if len(events) > 0 && h.watermarkIdentities != nil {
			var ids []string
			seen := make(map[string]bool)
			for _, event := range events {
				if !seen[event.AuthorID] {
					seen[event.AuthorID] = true
					ids = append(ids, event.AuthorID)
				}
			}
			profiles, _ := h.commentAuthors.resolve(ctx, h.watermarkIdentities, ids)
			for i, event := range events {
				profile := profiles[event.AuthorID]
				events[i].DisplayName = profile.DisplayName
				events[i].AvatarURL = profile.AvatarURL
			}
		}
		for _, e := range events {
			data, err := json.Marshal(e)
			if err != nil {
				return
			}
			if _, err = fmt.Fprintf(w, "id: %s:%d\ndata: %s\n\n", room, e.Sequence, data); err != nil {
				return
			}
			if control.Flush() != nil {
				return
			}
			after = e.Sequence
		}
		if control.Flush() != nil {
			return
		}
		if len(events) == 100 {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-wake:
		}
	}
}
