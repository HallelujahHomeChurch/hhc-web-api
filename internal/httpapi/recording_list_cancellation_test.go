package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/recordings"
)

type cancellationListRepository struct {
	recordings.Repository
	query func(context.Context) error
}

func (r cancellationListRepository) ListVisible(ctx context.Context, _ time.Time) ([]recordings.Recording, error) {
	return nil, r.query(ctx)
}
func (r cancellationListRepository) ListVisiblePage(ctx context.Context, _ time.Time, _ *time.Time, _ string, _ int, _ string) ([]recordings.Recording, error) {
	return nil, r.query(ctx)
}

func TestMemberListRequestCancellation(t *testing.T) {
	for _, path := range []string{"/api/member/recordings", "/api/member/recordings?limit=12"} {
		for _, tc := range []struct {
			name   string
			cancel bool
			err    error
			status int
		}{
			{"cancelled query", true, context.Canceled, 499},
			{"wrapped cancellation", true, fmt.Errorf("query: %w", context.Canceled), 499},
			{"independent cancellation", false, context.Canceled, 500},
			{"real failure races cancellation", true, errors.New("database failure private detail"), 500},
			{"dependency deadline", false, context.DeadlineExceeded, 503},
			{"request deadline", false, context.DeadlineExceeded, 503},
		} {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				if tc.name == "request deadline" {
					cancel()
					ctx, cancel = context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
				}
				defer cancel()
				repo := cancellationListRepository{query: func(got context.Context) error {
					if got != ctx {
						t.Fatal("request context not propagated")
					}
					if tc.cancel {
						cancel()
						<-got.Done()
					}
					return tc.err
				}}
				h := NewWithContent(nil, nil, nil, nil, "api-gateway", "", true).WithRecordings(recordings.NewService(repo, "", nil, time.Now))
				response := httptest.NewRecorder()
				h.memberListRecordings(response, httptest.NewRequest(http.MethodGet, path, nil).WithContext(ctx))
				if response.Code != tc.status || tc.status == 503 && response.Header().Get("Retry-After") != "5" {
					t.Fatalf("status=%d want=%d body=%s", response.Code, tc.status, response.Body)
				}
				if strings.Contains(response.Body.String(), "private detail") {
					t.Fatal("leaked underlying error")
				}
			})
		}
	}
}

func (r cancellationListRepository) Get(ctx context.Context, id string) (recordings.Recording, error) {
	return recordings.Recording{}, r.query(ctx)
}

func TestMemberPlaybackDeadlineAfterEntitlement(t *testing.T) {
	repo := cancellationListRepository{query: func(ctx context.Context) error {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("missing shared playback deadline")
		}
		return fmt.Errorf("acquiring recording: %w", context.DeadlineExceeded)
	}}
	h := NewWithContent(nil, nil, nil, nil, "api-gateway", "", true).WithRecordings(recordings.NewService(repo, "https://media.invalid", make([]byte, 32), time.Now))
	req := httptest.NewRequest(http.MethodPost, "/api/member/recordings/id/playback", strings.NewReader(`{"playbackScopeId":"scope"}`))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(context.WithValue(req.Context(), principalKey{}, principal{UserID: "member"}))
	w := httptest.NewRecorder()
	recordingOperationDeadline(h.memberRecordingPlayback)(w, req)
	if w.Code != 503 || w.Header().Get("Retry-After") != "5" || !strings.Contains(w.Body.String(), "recordings_unavailable") {
		t.Fatalf("unexpected response %d %s", w.Code, w.Body)
	}
}
