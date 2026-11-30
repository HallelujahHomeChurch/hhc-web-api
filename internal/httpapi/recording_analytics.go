package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/recordings"
)

func (h *Handler) adminRecordingAnalytics(w http.ResponseWriter, r *http.Request) {
	if !h.broadcastRequest(w, r, true) {
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Only GET is supported.")
		return
	}
	p, ok := r.Context().Value(principalKey{}).(principal)
	if !ok || p.ActorType != "user" {
		writeError(w, http.StatusForbidden, "forbidden", "Human administrator required.")
		return
	}
	if !h.analyticsEnabled(w) {
		return
	}
	request, err := parseRecordingAnalyticsRequest(r.URL.RawQuery)
	if err != nil {
		handleRecordingError(w, err)
		return
	}
	report, err := h.recordings.ListAdminRecordingAnalytics(r.Context(), request)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			recordingAnalyticsUnavailable(w)
			return
		}
		handleRecordingError(w, err)
		return
	}
	writeData(w, http.StatusOK, report, nil)
}

func parseRecordingAnalyticsRequest(raw string) (recordings.RecordingAnalyticsRequest, error) {
	var request recordings.RecordingAnalyticsRequest
	if len(raw) > 1024 {
		return request, recordings.ErrInvalid
	}
	values, err := url.ParseQuery(raw)
	if err != nil {
		return request, recordings.ErrInvalid
	}
	for name, items := range values {
		if len(items) != 1 || items[0] == "" {
			return request, recordings.ErrInvalid
		}
		value := items[0]
		switch name {
		case "origin":
			request.Origin = value
		case "date":
			request.Date = value
		case "from":
			request.From = value
		case "to":
			request.To = value
		case "cursor":
			request.Cursor = value
		case "limit":
			n, err := strconv.Atoi(value)
			if err != nil || strconv.Itoa(n) != value || n < 1 || n > recordings.RecordingAnalyticsMaxLimit {
				return request, recordings.ErrInvalid
			}
			request.Limit = n
		default:
			return request, recordings.ErrInvalid
		}
	}
	return request, nil
}
