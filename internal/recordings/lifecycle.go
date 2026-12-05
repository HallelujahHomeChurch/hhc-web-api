package recordings

import (
	"context"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/assetclient"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/diagnostics"
)

type LifecycleRepository interface {
	LifecycleBindings(context.Context) ([]assetclient.RecordingLifecycleBinding, error)
	ApplyLifecycle(context.Context, assetclient.RecordingLifecycleSnapshot) error
}

func (s *Service) syncLifecycle(ctx context.Context) error {
	_, err := s.syncLifecycleSnapshot(ctx, nil)
	return err
}

func (s *Service) syncLifecycleSnapshot(ctx context.Context, sources []assetclient.RecordingSourceLifecycleBinding) (assetclient.RecordingLifecycleSnapshot, error) {
	defer diagnostics.StartRequestPhase(ctx, "lifecycle")()
	var empty assetclient.RecordingLifecycleSnapshot
	repo, ok := s.repo.(LifecycleRepository)
	if !ok {
		return empty, nil
	} // Legacy/non-package repositories have no media projection.
	if s.packages == nil {
		return empty, assetclient.ErrUnavailable
	}
	bindings, err := repo.LifecycleBindings(ctx)
	if err != nil {
		return empty, err
	}
	return s.syncLifecycleBindings(ctx, repo, bindings, sources)
}

func (s *Service) syncLifecycleBindings(ctx context.Context, repo LifecycleRepository, bindings []assetclient.RecordingLifecycleBinding, sources []assetclient.RecordingSourceLifecycleBinding) (assetclient.RecordingLifecycleSnapshot, error) {
	var empty assetclient.RecordingLifecycleSnapshot
	if s.packages == nil {
		return empty, assetclient.ErrUnavailable
	}
	v, err := s.packages.RecordingLifecycleWithSources(ctx, bindings, sources)
	if err != nil {
		return empty, err
	}
	if err := validateLifecycleSnapshot(v, bindings, sources, s.now()); err != nil {
		return empty, err
	}

	return v, repo.ApplyLifecycle(ctx, v)
}

func validateLifecycleSnapshot(v assetclient.RecordingLifecycleSnapshot, bindings []assetclient.RecordingLifecycleBinding, sources []assetclient.RecordingSourceLifecycleBinding, now time.Time) error {
	if v.Policy.RetentionDays < 1 || v.Policy.RetentionDays > 365 || v.Policy.Revision < 1 || len(v.Items) != len(bindings) {
		return ErrConflict
	}
	wanted := make(map[string]string, len(bindings))
	for _, b := range bindings {
		wanted[b.PackageID] = b.RecordingID
	}
	for _, p := range v.Items {
		if wanted[p.PackageID] == "" || wanted[p.PackageID] != p.RecordingID || p.SessionID != p.PackageID || p.RetentionRevision < 1 || p.RetentionRevision > v.Policy.Revision {
			return ErrConflict
		}
		delete(wanted, p.PackageID)
		if !p.ProcessingProgress.Valid() {
			return ErrConflict
		}
		switch p.State {
		case "uploading", "freezing", "validating", "failed", "expired":
		case "ready":
			if p.UploadedAt == nil || p.ReadyAt == nil || p.PermanentRetention != (p.MediaExpiresAt == nil) || p.PermanentRetention && p.RetentionVersion < 1 || p.UploadedAt.IsZero() || p.UploadedAt.After(*p.ReadyAt) || p.ReadyAt.After(now) {
				return ErrConflict
			}
			if !p.PermanentRetention && (!p.MediaExpiresAt.After(*p.UploadedAt) || p.MediaExpiresAt.After(now.Add(time.Duration(v.Policy.RetentionDays)*24*time.Hour)) && v.Policy.ActivatedAt != nil) {
				return ErrConflict
			}
			if v.Policy.ActivatedAt != nil && (!p.PermanentRetention && p.RetentionVersion == 0 && !p.MediaExpiresAt.Equal(p.UploadedAt.Add(time.Duration(v.Policy.RetentionDays)*24*time.Hour)) || p.RetentionRevision != v.Policy.Revision) {
				return ErrConflict
			}
		default:
			return ErrConflict
		}
	}
	wantedSources := make(map[string]string, len(sources))
	for _, b := range sources {
		wantedSources[b.SourceID] = b.RecordingID
	}
	// Old producers omit sourceItems. This means unknown progress, not failure.
	if len(v.SourceItems) != 0 && len(v.SourceItems) != len(sources) {
		return ErrConflict
	}
	for _, source := range v.SourceItems {
		if wantedSources[source.SourceID] == "" || wantedSources[source.SourceID] != source.RecordingID || !source.ProcessingProgress.Valid() {
			return ErrConflict
		}
		delete(wantedSources, source.SourceID)
		switch source.State {
		case "uploading", "finalizing", "queued", "processing", "ready", "failed", "expired":
		default:
			return ErrConflict
		}
	}
	return nil
}

func (s *Service) GetRetentionPolicy(ctx context.Context) (assetclient.RecordingRetentionPolicy, error) {
	if s.packages == nil {
		return assetclient.RecordingRetentionPolicy{}, assetclient.ErrUnavailable
	}
	return s.packages.GetRecordingRetentionPolicy(ctx)
}
func (s *Service) PreviewRetentionPolicy(ctx context.Context, days int) (assetclient.RecordingRetentionPreview, error) {
	if s.packages == nil {
		return assetclient.RecordingRetentionPreview{}, assetclient.ErrUnavailable
	}
	return s.packages.PreviewRecordingRetentionPolicy(ctx, days)
}
func (s *Service) UpdateRetentionPolicy(ctx context.Context, in assetclient.UpdateRecordingRetentionInput, key string) (assetclient.RecordingRetentionPolicy, error) {
	if s.packages == nil {
		return assetclient.RecordingRetentionPolicy{}, assetclient.ErrUnavailable
	}
	if !ValidOperationKey(key) {
		return assetclient.RecordingRetentionPolicy{}, ErrInvalid
	}
	// Asset commits the configuration, immutable receipt and audit atomically.
	return s.packages.UpdateRecordingRetentionPolicy(ctx, in, key)
}

type RetentionWriter func(context.Context, string, assetclient.SetRecordingRetentionInput) (assetclient.RecordingRetentionState, error)

func (s *Service) SetPermanentRetention(ctx context.Context, id string, expected int64, permanent bool, actor string, canPublish bool) (Recording, error) {
	repo, ok := s.repo.(interface {
		SetPermanentRetention(context.Context, string, int64, bool, string, bool, time.Time, RetentionWriter) (Recording, error)
	})
	if !ok || s.packages == nil {
		return Recording{}, assetclient.ErrUnavailable
	}
	return repo.SetPermanentRetention(ctx, id, expected, permanent, actor, canPublish, s.now(), s.packages.SetRecordingRetention)
}

// Requery the same SQL page after confirmed removals, including its lookahead
// row. Only previously unseen IDs need an owner read on subsequent passes.
func refreshedAdminPage[T any](ctx context.Context, s *Service, list func() ([]T, error), idOf func(T) string) ([]T, error) {
	seen := map[string]bool{}
	for {
		items, err := list()
		if err != nil {
			return nil, err
		}
		ids := make([]string, 0, len(items))
		for _, item := range items {
			id := idOf(item)
			if !seen[id] {
				ids = append(ids, id)
				seen[id] = true
			}
		}
		changed, err := s.refreshRetentionStates(ctx, ids)
		if err != nil {
			return nil, err
		}
		if !changed {
			return items, nil
		}
	}
}

func (s *Service) refreshRetentionStates(ctx context.Context, ids []string) (bool, error) {
	repo, ok := s.repo.(interface {
		ApplyRecordingRetentionStates(context.Context, []assetclient.RecordingRetentionState) (bool, error)
	})
	if !ok || len(ids) == 0 {
		return false, nil
	}
	if s.packages == nil {
		return false, assetclient.ErrUnavailable
	}
	v, err := s.packages.RecordingRetentionStates(ctx, ids)
	if err != nil {
		return false, err
	}
	if len(v.RecordingItems) == 0 {
		return false, nil
	}
	return repo.ApplyRecordingRetentionStates(ctx, v.RecordingItems)
}
