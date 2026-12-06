package recordings

import (
	"context"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/assetclient"
	"time"
)

// CardProgress is a read-only projection, never a playback ownership claim.
type CardProgress struct {
	MediaVersion    string  `json:"mediaVersion"`
	PositionSeconds float64 `json:"positionSeconds"`
	Completed       bool    `json:"completed"`
}

// CardPlayback binds optional account history to the current eligible VOD version.
type CardPlayback struct {
	Liked        bool
	MediaVersion string
	Progress     *CardProgress
}

type cardProgressRepository interface {
	GetCardProgress(context.Context, string, []string, time.Time) (map[string]CardPlayback, error)
}

func (s *Service) GetCardProgress(ctx context.Context, user string, ids []string) (map[string]CardPlayback, error) {
	if !validLiveUUID(user) || len(ids) > 100 {
		return nil, ErrInvalid
	}
	for _, id := range ids {
		if !validLiveUUID(id) {
			return nil, ErrInvalid
		}
	}
	if len(ids) == 0 {
		return map[string]CardPlayback{}, nil
	}
	repo, ok := s.repo.(cardProgressRepository)
	if !ok {
		return nil, assetclient.ErrUnavailable
	}
	return repo.GetCardProgress(ctx, user, ids, s.now())
}

// CardViews only accepts the visible results already authorized by List or ListPage.
func (s *Service) CardViews(ctx context.Context, values []Recording) (map[string]int64, error) {
	repo, ok := s.repo.(interface {
		CardViews(context.Context, []string) (map[string]int64, error)
	})
	if !ok || len(values) == 0 {
		return nil, nil
	}
	ids := make([]string, len(values))
	for i, v := range values {
		ids[i] = v.ID
	}
	return repo.CardViews(ctx, ids)
}
