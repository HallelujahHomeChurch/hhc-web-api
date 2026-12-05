package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/auditclient"
	"github.com/google/uuid"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/assetclient"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/platform"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/recordings"
)

func TestRecordingLifecycleProjectionExtendsBeforeFilteringAndNeverRevivesTerminal(t *testing.T) {
	db := accessDB(t)
	repo := NewRecordingRepository(db)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	v, err := repo.Create(ctx, "retention", platform.NewID(), platform.NewID(), now)
	if err != nil {
		t.Fatal(err)
	}
	recordingCleanup(t, db, v.ID)
	pkg := "0123456789abcdef0123456789abcdef"
	if err := repo.AddPackage(ctx, v.ID, pkg, now); err != nil {
		t.Fatal(err)
	}
	uploaded := now.Add(-40 * 24 * time.Hour)
	ready := uploaded.Add(time.Hour)
	expiry := uploaded.Add(60 * 24 * time.Hour)
	p := assetclient.RecordingPackageStatus{PackageID: pkg, RecordingID: v.ID, State: "ready", UploadedAt: &uploaded, ReadyAt: &ready, MediaExpiresAt: &expiry, RetentionRevision: 2}
	if err := repo.ApplyLifecycle(ctx, assetclient.RecordingLifecycleSnapshot{Items: []assetclient.RecordingPackageStatus{p}}); err != nil {
		t.Fatal(err)
	}
	v, err = repo.Get(ctx, v.ID)
	if err != nil || !v.UploadedAt.Equal(uploaded) || !v.ReadyAt.Equal(ready) || !v.ExpiresAt.Equal(expiry) {
		t.Fatalf("projection: %+v %v", v, err)
	}
	if _, err := db.Exec(`UPDATE hhc_web.member_recording SET status='published' WHERE id=$1`, v.ID); err != nil {
		t.Fatal(err)
	}
	values, err := repo.ListVisible(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range values {
		if item.ID == v.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("extended recording omitted before pagination")
	}
	olderExpiry := uploaded.Add(14 * 24 * time.Hour)
	p.MediaExpiresAt = &olderExpiry
	p.RetentionRevision = 1
	if err := repo.ApplyLifecycle(ctx, assetclient.RecordingLifecycleSnapshot{Items: []assetclient.RecordingPackageStatus{p}}); err != nil {
		t.Fatal(err)
	}
	v, err = repo.Get(ctx, v.ID)
	if err != nil || !v.ExpiresAt.Equal(expiry) {
		t.Fatal("older policy overwrote latest projection")
	}
	p.RetentionRevision = 3
	p.State = "expired"
	if err := repo.ApplyLifecycle(ctx, assetclient.RecordingLifecycleSnapshot{Items: []assetclient.RecordingPackageStatus{p}}); err != nil {
		t.Fatal(err)
	}
	p.State = "ready"
	p.RetentionRevision = 4
	p.MediaExpiresAt = &expiry
	if err := repo.ApplyLifecycle(ctx, assetclient.RecordingLifecycleSnapshot{Items: []assetclient.RecordingPackageStatus{p}}); err != nil {
		t.Fatal(err)
	}
	v, err = repo.Get(ctx, v.ID)
	if err != nil || !v.MediaTerminal || v.Visible(now) {
		t.Fatalf("terminal package revived: %+v %v", v, err)
	}
}

// A repeated authoritative snapshot must not compete for a row lock merely to
// write the same projection again. Changed snapshots still need that lock.
func TestRecordingLifecycleUnchangedSnapshotDoesNotWaitForRow(t *testing.T) {
	for _, terminal := range []bool{false, true} {
		t.Run(map[bool]string{false: "ready", true: "terminal_without_ready"}[terminal], func(t *testing.T) {
			db := accessDB(t)
			repo := NewRecordingRepository(db)
			ctx := context.Background()
			now := time.Now().UTC().Truncate(time.Microsecond)
			value, err := repo.Create(ctx, "no-op projection", platform.NewID(), platform.NewID(), now)
			if err != nil {
				t.Fatal(err)
			}
			recordingCleanup(t, db, value.ID)
			pkg := "0123456789abcdef0123456789abcdef"
			if err = repo.AddPackage(ctx, value.ID, pkg, now); err != nil {
				t.Fatal(err)
			}
			expiry := now.Add(24 * time.Hour)
			item := assetclient.RecordingPackageStatus{PackageID: pkg, RecordingID: value.ID, State: "ready", UploadedAt: &now, ReadyAt: &now, MediaExpiresAt: &expiry, RetentionRevision: 1}
			if terminal {
				item.State = "expired"
				item.ReadyAt = nil
			}
			snapshot := assetclient.RecordingLifecycleSnapshot{Items: []assetclient.RecordingPackageStatus{item}}
			if err = repo.ApplyLifecycle(ctx, snapshot); err != nil {
				t.Fatal(err)
			}
			var before string
			if err = db.QueryRowContext(ctx, `SELECT xmin::text FROM hhc_web.member_recording WHERE id=$1`, value.ID).Scan(&before); err != nil {
				t.Fatal(err)
			}
			blocker, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer blocker.Rollback()
			if _, err = blocker.ExecContext(ctx, `SELECT id FROM hhc_web.member_recording WHERE id=$1 FOR UPDATE`, value.ID); err != nil {
				t.Fatal(err)
			}
			bounded, cancel := context.WithTimeout(ctx, time.Second)
			defer cancel()
			if err = repo.ApplyLifecycle(bounded, snapshot); err != nil {
				t.Fatalf("identical snapshot waited behind row lock: %v", err)
			}
			var after string
			if err = db.QueryRowContext(ctx, `SELECT xmin::text FROM hhc_web.member_recording WHERE id=$1`, value.ID).Scan(&after); err != nil {
				t.Fatal(err)
			}
			if after != before {
				t.Fatal("identical snapshot created a new row version")
			}
			if err = blocker.Rollback(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRecordingLifecycleChangesAndBatchRollback(t *testing.T) {
	db := accessDB(t)
	repo := NewRecordingRepository(db)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	makeItem := func() assetclient.RecordingPackageStatus {
		value, err := repo.Create(ctx, "changed projection", platform.NewID(), platform.NewID(), now)
		if err != nil {
			t.Fatal(err)
		}
		recordingCleanup(t, db, value.ID)
		pkg := strings.ReplaceAll(platform.NewID(), "-", "")
		if err = repo.AddPackage(ctx, value.ID, pkg, now); err != nil {
			t.Fatal(err)
		}
		expiry := now.Add(24 * time.Hour)
		return assetclient.RecordingPackageStatus{PackageID: pkg, RecordingID: value.ID, State: "ready", UploadedAt: &now, ReadyAt: &now, MediaExpiresAt: &expiry, RetentionRevision: 1}
	}
	first, second := makeItem(), makeItem()
	apply := func(items ...assetclient.RecordingPackageStatus) error {
		return repo.ApplyLifecycle(ctx, assetclient.RecordingLifecycleSnapshot{Items: items})
	}
	if err := apply(first, second); err != nil {
		t.Fatal(err)
	}
	// Same revision with genuinely different authoritative values must still write.
	ready, expiry := now.Add(time.Minute), now.Add(48*time.Hour)
	changed := first
	changed.ReadyAt = &ready
	changed.MediaExpiresAt = &expiry
	if err := apply(changed); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Get(ctx, first.RecordingID)
	if err != nil || !got.ReadyAt.Equal(ready) || !got.ExpiresAt.Equal(expiry) {
		t.Fatalf("changed fields not applied: %v", err)
	}
	changed.RetentionRevision = 2
	if err = apply(changed); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"package", "upload", "older_revision"} {
		stale := changed
		badExpiry := expiry.Add(time.Hour)
		stale.MediaExpiresAt = &badExpiry
		switch kind {
		case "package":
			stale.PackageID = strings.Repeat("f", 32)
		case "upload":
			different := now.Add(-time.Hour)
			stale.UploadedAt = &different
		case "older_revision":
			stale.RetentionRevision = 1
		}
		if err = apply(stale); err != nil {
			t.Fatalf("%s fence: %v", kind, err)
		}
		got, err = repo.Get(ctx, first.RecordingID)
		if err != nil || !got.ExpiresAt.Equal(expiry) {
			t.Fatalf("%s fence overwritten", kind)
		}
	}
	// A later item failure must roll back earlier changes in the same batch.
	newerExpiry := now.Add(72 * time.Hour)
	newer := changed
	newer.MediaExpiresAt = &newerExpiry
	invalid := second
	invalid.UploadedAt = nil
	if err = apply(newer, invalid); !errors.Is(err, recordings.ErrConflict) {
		t.Fatalf("invalid batch: %v", err)
	}
	got, err = repo.Get(ctx, first.RecordingID)
	if err != nil || !got.ExpiresAt.Equal(expiry) {
		t.Fatal("failed batch partially committed")
	}
	// Changed data still waits for row authority and cancellation rolls back the batch.
	blocker, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback()
	if _, err = blocker.ExecContext(ctx, `SELECT id FROM hhc_web.member_recording WHERE id=$1 FOR UPDATE`, second.RecordingID); err != nil {
		t.Fatal(err)
	}
	secondChanged := second
	secondChanged.MediaExpiresAt = &newerExpiry
	bounded, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	if err = repo.ApplyLifecycle(bounded, assetclient.RecordingLifecycleSnapshot{Items: []assetclient.RecordingPackageStatus{newer, secondChanged}}); err == nil || bounded.Err() == nil {
		t.Fatalf("changed snapshot bypassed lock/cancellation: %v", err)
	}
	if err = blocker.Rollback(); err != nil {
		t.Fatal(err)
	}
	got, err = repo.Get(ctx, first.RecordingID)
	if err != nil || !got.ExpiresAt.Equal(expiry) {
		t.Fatal("cancelled batch partially committed")
	}
	if err = apply(newer, secondChanged); err != nil {
		t.Fatalf("cleanup prevented retry: %v", err)
	}
}

func TestRecordingLifecycleUnchangedSnapshotDoesNotNeedWriteAdmission(t *testing.T) {
	for _, terminal := range []bool{false, true} {
		t.Run(map[bool]string{false: "ready", true: "terminal"}[terminal], func(t *testing.T) {
			db := accessDB(t)
			repo := NewRecordingRepository(db)
			ctx := context.Background()
			now := time.Now().UTC().Truncate(time.Microsecond)
			value, err := repo.Create(ctx, "unchanged under admission saturation", platform.NewID(), platform.NewID(), now)
			if err != nil {
				t.Fatal(err)
			}
			recordingCleanup(t, db, value.ID)
			pkg := strings.ReplaceAll(platform.NewID(), "-", "")
			if err = repo.AddPackage(ctx, value.ID, pkg, now); err != nil {
				t.Fatal(err)
			}
			expiry := now.Add(24 * time.Hour)
			item := assetclient.RecordingPackageStatus{RecordingID: value.ID, PackageID: pkg, State: "ready", UploadedAt: &now, ReadyAt: &now, MediaExpiresAt: &expiry, RetentionRevision: 1}
			if terminal {
				item.State = "expired"
				item.ReadyAt = nil
			}
			snapshot := assetclient.RecordingLifecycleSnapshot{Items: []assetclient.RecordingPackageStatus{item}}
			if err = repo.ApplyLifecycle(ctx, snapshot); err != nil {
				t.Fatal(err)
			}
			db.SetMaxOpenConns(2)
			_, finish, err := repo.beginRecordingTransaction(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer finish()
			bounded, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
			defer cancel()
			if err = repo.ApplyLifecycle(bounded, snapshot); err != nil {
				t.Fatalf("unchanged authoritative projection consumed write admission: %v", err)
			}
			if !terminal {
				changed := item
				later := expiry.Add(time.Hour)
				changed.MediaExpiresAt = &later
				if err = repo.ApplyLifecycle(ctx, assetclient.RecordingLifecycleSnapshot{Items: []assetclient.RecordingPackageStatus{changed}}); !errors.Is(err, recordings.ErrTransactionCapacity) {
					t.Fatalf("actual change bypassed finite admission: %v", err)
				}
				got, err := repo.Get(ctx, value.ID)
				if err != nil || !got.ExpiresAt.Equal(expiry) {
					t.Fatal("rejected change mutated primary projection")
				}
			}
			canceled, stop := context.WithCancel(ctx)
			stop()
			if err = repo.ApplyLifecycle(canceled, snapshot); !errors.Is(err, context.Canceled) {
				t.Fatalf("cancellation lost: %v", err)
			}
		})
	}
}

func TestPermanentRecordingRetentionFencesStaleProjectionsAndPhysicalCleanup(t *testing.T) {
	db := accessDB(t)
	ctx := context.Background()
	repo := NewRecordingRepository(db)
	now := time.Now().UTC().Truncate(time.Microsecond)
	actor := platform.NewID()
	r, err := repo.Create(ctx, "permanent", actor, platform.NewID(), now)
	if err != nil {
		t.Fatal(err)
	}
	recordingCleanup(t, db, r.ID)
	ownerCalls := 0
	owner := func(_ context.Context, id string, in assetclient.SetRecordingRetentionInput) (assetclient.RecordingRetentionState, error) {
		ownerCalls++
		return assetclient.RecordingRetentionState{RecordingID: id, PermanentRetention: &in.PermanentRetention, RetentionVersion: 1}, nil
	}
	r, err = repo.SetPermanentRetention(ctx, r.ID, r.Version, true, actor, false, now, owner)
	if err != nil || !r.PermanentRetention || r.Version != 2 {
		t.Fatalf("preupload: %+v %v", r, err)
	}
	pkg := "0123456789abcdefb123456789abcdef"
	if err = repo.AddPackage(ctx, r.ID, pkg, now); err != nil {
		t.Fatal(err)
	}
	uploaded := now.Add(-400 * 24 * time.Hour)
	ready := uploaded.Add(time.Hour)
	status := assetclient.RecordingPackageStatus{RecordingID: r.ID, PackageID: pkg, State: "ready", UploadedAt: &uploaded, ReadyAt: &ready, PermanentRetention: true, RetentionVersion: 1, RetentionRevision: 1}
	if err = repo.ApplyLifecycle(ctx, assetclient.RecordingLifecycleSnapshot{Items: []assetclient.RecordingPackageStatus{status}}); err != nil {
		t.Fatal(err)
	}
	r, err = repo.Publish(ctx, r.ID, r.Version, actor, now)
	if err != nil || !r.Visible(now) || r.ExpiresAt != nil {
		t.Fatalf("published: %+v %v", r, err)
	}
	_, err = repo.SetPermanentRetention(ctx, r.ID, r.Version, false, actor, false, now, owner)
	if !errors.Is(err, recordings.ErrForbidden) {
		t.Fatal(err)
	}
	_, err = repo.SetPermanentRetention(ctx, r.ID, r.Version-1, false, actor, true, now, owner)
	if !errors.Is(err, recordings.ErrPrecondition) || ownerCalls != 1 {
		t.Fatal(err, ownerCalls)
	}
	expiry := uploaded.Add(30 * 24 * time.Hour)
	status.PermanentRetention = false
	status.RetentionVersion = 0
	status.MediaExpiresAt = &expiry
	status.State = "expired"
	if err = repo.ApplyLifecycle(ctx, assetclient.RecordingLifecycleSnapshot{Items: []assetclient.RecordingPackageStatus{status}}); err != nil {
		t.Fatal(err)
	}
	r, err = repo.Get(ctx, r.ID)
	if err != nil || !r.Visible(now) {
		t.Fatalf("stale expiry: %+v %v", r, err)
	}
	expiry = now.Add(30 * 24 * time.Hour)
	r, err = repo.SetPermanentRetention(ctx, r.ID, r.Version, false, actor, true, now, func(_ context.Context, id string, in assetclient.SetRecordingRetentionInput) (assetclient.RecordingRetentionState, error) {
		if in.ExpectedRetentionVersion != 1 || in.PackageID != pkg {
			t.Fatalf("unfenced release: %+v", in)
		}
		return assetclient.RecordingRetentionState{RecordingID: id, PermanentRetention: &in.PermanentRetention, MediaExpiresAt: &expiry, RetentionRevision: 1, RetentionVersion: 2}, nil
	})
	if err != nil || r.PermanentRetention || r.ExpiresAt == nil || !r.ExpiresAt.Equal(expiry) {
		t.Fatalf("restored timed: %+v %v", r, err)
	}
	if _, err = db.Exec(`UPDATE hhc_web.member_recording SET media_terminal=true WHERE id=$1`, r.ID); err != nil {
		t.Fatal(err)
	}
	listed := func() bool {
		items, err := repo.ListAdmin(ctx, "upload")
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range items {
			if item.ID == r.ID {
				return true
			}
		}
		return false
	}
	if !listed() {
		t.Fatal("terminal but pending cleanup hidden")
	}
	timed := false
	changed, err := repo.ApplyRecordingRetentionStates(ctx, []assetclient.RecordingRetentionState{{RecordingID: r.ID, PermanentRetention: &timed, RetentionVersion: 2, MediaCleaned: true}})
	if err != nil || !changed || listed() {
		t.Fatalf("cleaned still listed: %v %v", changed, err)
	}
}

func TestAdminBroadcastPageRefillsAfterAssetCleanup(t *testing.T) {
	repo, b, ctx, now := broadcastFixture(t)
	provenance, _ := auditclient.ProvenanceFromContext(ctx)
	second, err := repo.CreateBroadcast(ctx, recordings.BroadcastCreateInput{OperationKey: platform.NewID(), Title: "Other broadcast"}, provenance.ActorID, now)
	if err != nil {
		t.Fatal(err)
	}
	recordingCleanup(t, repo.db, second.View.RecordingID)
	ids := []string{b.View.RecordingID, second.View.RecordingID}
	slices.Sort(ids)
	for _, id := range ids {
		if _, err := repo.db.ExecContext(ctx, `UPDATE hhc_web.member_recording_broadcast SET payload_json=jsonb_set(payload_json,'{View,phase}','"archived"') WHERE recording_id=$1`, id); err != nil {
			t.Fatal(err)
		}
	}
	owner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			RecordingIDs []string `json:"recordingIds"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
		}
		timed := false
		v := assetclient.RecordingLifecycleSnapshot{Policy: assetclient.RecordingRetentionPolicy{Revision: 1, RetentionDays: 30}}
		for _, id := range in.RecordingIDs {
			v.RecordingItems = append(v.RecordingItems, assetclient.RecordingRetentionState{RecordingID: id, PermanentRetention: &timed, MediaCleaned: id == ids[0]})
		}
		_ = json.NewEncoder(w).Encode(v)
	}))
	defer owner.Close()
	service := recordings.NewService(repo, "", nil, time.Now).WithPackages(assetclient.New(owner.URL, "hhc-web-api", ""))
	// Start immediately before the first fixture even if the test database has other records.
	before := uuid.MustParse(ids[0])
	for i := len(before) - 1; i >= 0; i-- {
		before[i]--
		if before[i] != 255 {
			break
		}
	}
	page, _, err := service.ListBroadcasts(ctx, before.String(), 1)
	if err != nil || len(page) != 1 || page[0].RecordingID == ids[0] {
		t.Fatalf("page lost next item: %+v %v", page, err)
	}
	items, err := repo.ListAdmin(ctx, "live")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range items {
		if item.ID == ids[0] {
			t.Fatal("cleaned broadcast in recording library")
		}
		if item.ID == ids[1] {
			found = true
		}
	}
	if !found {
		t.Fatal("retained broadcast missing from recording library")
	}
}
