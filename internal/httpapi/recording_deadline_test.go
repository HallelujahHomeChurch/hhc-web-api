package httpapi

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/operationsclient"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/recordings"
)

func TestMemberRecordingDeadlineCoversAuthorization(t *testing.T) {
	for _, route := range []struct{ method, path string }{
		{"GET", "/api/member/recordings"},
		{"GET", "/api/member/recordings/live"},
		{"GET", "/api/member/broadcasts"},
		{"GET", "/api/member/recordings/id/watch"},
		{"GET", "/api/member/videos/id/watch"},
		{"POST", "/api/member/recordings/id/playback"},
		{"POST", "/api/member/recordings/id/live/playback"},
	} {
		t.Run(route.path, func(t *testing.T) {
			var seen context.Context
			check := lineEntitlementsFunc(func(ctx context.Context, _ string, _ []string) ([]operationsclient.EntitlementDecision, error) {
				seen = ctx
				return nil, context.DeadlineExceeded
			})
			h := NewWithContent(nil, nil, nil, nil, "api-gateway", "", true).WithRecordings(recordings.NewService(nil, "", nil, time.Now)).WithBulletinEntitlements(check).Routes()
			req := httptest.NewRequest(route.method, route.path, nil)
			trusted(req, "")
			w := httptest.NewRecorder()
			start := time.Now()
			h.ServeHTTP(w, req)
			if seen == nil || w.Code != 503 {
				t.Fatalf("entitlement failure not propagated: %d", w.Code)
			}
			deadline, ok := seen.Deadline()
			if !ok || deadline.Before(start.Add(12*time.Second)) || deadline.After(time.Now().Add(12*time.Second)) || seen.Err() != context.Canceled {
				t.Errorf("expected scoped 12s deadline and cleanup, got %v err=%v", deadline, seen.Err())
			}
		})
	}
}

type deadlineStudioRepository struct {
	recordings.Repository
	recordings.StudioScheduleRepository
	seen context.Context
}

func (r *deadlineStudioRepository) GetStudioBroadcast(ctx context.Context, _ string) (recordings.StudioBroadcast, error) {
	r.seen = ctx
	return recordings.StudioBroadcast{}, context.DeadlineExceeded
}

func TestStudioDeadlinePreservesEarlierParent(t *testing.T) {
	repo := new(deadlineStudioRepository)
	h := NewWithContent(nil, nil, nil, nil, "api-gateway", "", true).WithRecordings(recordings.NewService(repo, "", nil, time.Now)).Routes()
	for _, limit := range []time.Duration{time.Minute, time.Second} {
		ctx, cancel := context.WithTimeout(t.Context(), limit)
		defer cancel()
		req := httptest.NewRequestWithContext(ctx, "GET", "/api/admin/broadcasts/00000000-0000-4000-8000-000000000001/studio", nil)
		trusted(req, "cms:recordings:read")
		w := httptest.NewRecorder()
		repo.seen = nil
		h.ServeHTTP(w, req)
		if repo.seen == nil || w.Code != 503 || w.Header().Get("Retry-After") != "5" {
			t.Fatalf("unexpected studio result: %d %s", w.Code, w.Body)
		}
		got, ok := repo.seen.Deadline()
		parent, _ := ctx.Deadline()
		if !ok || got.After(parent) || got.After(time.Now().Add(12*time.Second)) || ctx.Err() != nil {
			t.Fatalf("studio deadline %v, parent %v", got, parent)
		}
	}
}
