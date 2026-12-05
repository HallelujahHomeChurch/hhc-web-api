package assetclient

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSourceProgressFallbackDoesNotBypassBindingFailures(t *testing.T) {
	for _, tc := range []struct {
		status  int
		message string
		want    error
	}{
		{400, "invalid input", ErrInvalid}, {403, "operation is not allowed", ErrForbidden}, {404, "not found", ErrNotFound}, {500, "unavailable", ErrUnavailable},
	} {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.WriteHeader(tc.status)
				fmt.Fprintf(w, `{"error":{"code":"AST_INVALID_REQUEST","message":%q}}`, tc.message)
			}))
			defer server.Close()
			_, err := New(server.URL, "hhc-web-api", "").RecordingLifecycleWithSources(context.Background(), nil, []RecordingSourceLifecycleBinding{{RecordingID: "recording", SourceID: "source"}})
			if !errors.Is(err, tc.want) || calls != 1 {
				t.Fatalf("failure bypassed: calls=%d err=%v", calls, err)
			}
		})
	}
}

func TestLegacyRecordingIDsResponsePreservesUnknownCleanup(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int
		body string
		want error
	}{
		{"strict old producer", 400, `{"error":{"code":"AST_INVALID_REQUEST","message":"invalid request body"}}`, nil},
		{"old producer ignores IDs", 200, `{"items":[],"policy":{"revision":1,"retentionDays":30}}`, nil},
		{"association failure", 403, `{"error":{"code":"AST_FORBIDDEN","message":"forbidden"}}`, ErrForbidden},
		{"explicit empty response is incomplete", 200, `{"items":[],"recordingItems":[]}`, ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/priv/recordings/lifecycle" || r.Header.Get("X-HHC-Recording-Retention") != "1" {
					t.Error("unexpected lifecycle request")
				}
				w.WriteHeader(tc.code)
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			snapshot, err := New(server.URL, "hhc-web-api", "").RecordingRetentionStates(context.Background(), []string{"recording"})
			if !errors.Is(err, tc.want) || len(snapshot.RecordingItems) != 0 {
				t.Fatal(snapshot, err)
			}
		})
	}
}
