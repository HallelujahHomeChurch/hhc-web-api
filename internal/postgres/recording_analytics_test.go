package postgres

import (
	"context"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/auditclient"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/platform"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/recordings"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestRecordingAnalyticsCumulativeTaipeiReport(t *testing.T) {
	db := accessDB(t)
	repo := NewRecordingRepository(db).WithAudit(NewAuditOutbox(db))
	user := platform.NewID()
	ctx := auditclient.WithProvenance(context.Background(), user, "recording-analytics-test")
	midnight := time.Date(2003, 7, 7, 16, 0, 0, 0, time.UTC)
	measuredAt := midnight.Add(60 * 24 * time.Hour)
	readConfig, err := pgx.ParseConfig(os.Getenv("HHW_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	readConfig.RuntimeParams["default_transaction_read_only"] = "on"
	readDB := stdlib.OpenDB(*readConfig)
	t.Cleanup(func() { _ = readDB.Close() })
	service := recordings.NewService(NewRecordingRepository(readDB), "", nil, func() time.Time { return measuredAt })
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	broadcast := func(title string, at *time.Time) string {
		t.Helper()
		b, err := repo.CreateBroadcast(ctx, recordings.BroadcastCreateInput{Title: title, OperationKey: platform.NewID()}, user, midnight.Add(-time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		id := b.View.RecordingID
		recordingCleanup(t, db, id)
		if at != nil {
			exec("UPDATE hhc_web.member_recording_broadcast SET payload_json=jsonb_set(payload_json,'{StartedAt}',to_jsonb($2::text)) WHERE recording_id=$1", id, at.Format(time.RFC3339Nano))
		}
		return id
	}
	phase := func(id, phase string) {
		t.Helper()
		exec("UPDATE hhc_web.member_recording_broadcast SET payload_json=jsonb_set(jsonb_set(payload_json,'{View,announced}','true'),'{View,phase}',to_jsonb($2::text)) WHERE recording_id=$1", id, phase)
	}
	upload := func(title string) string {
		t.Helper()
		id := platform.NewID()
		exec(`INSERT INTO hhc_web.member_recording
			(id,title_override,create_title,draft_expires_at,idempotency_key,created_by,updated_by,created_at,updated_at,uploaded_at,expires_at,package_id)
			VALUES($1,$2,$2,$3::timestamptz+interval '1 day',$1::uuid::text,$4,$4,$3,$3,$3,$3::timestamptz+interval '30 days',replace($1::uuid::text,'-',''))`,
			id, title, midnight.Add(-time.Hour), user)
		recordingCleanup(t, db, id)
		return id
	}
	publish := func(id string, version int64, at time.Time) {
		t.Helper()
		if _, err := repo.Publish(ctx, id, version, user, at); err != nil {
			t.Fatal(err)
		}
	}
	beat := func(id, session string, seq, credit int64, at time.Time) {
		t.Helper()
		input := recordings.PlaybackHeartbeat{PlaybackSessionID: session, Sequence: seq, State: "playing", DeltaPlayingMS: credit}
		if err := repo.RecordPlaybackHeartbeat(ctx, id, user, input, 0, at); err != nil {
			t.Fatal(err)
		}
	}
	withReplay := func(title string, seconds int64) string {
		t.Helper()
		id := broadcast(title, &midnight)
		phase(id, "live")
		session := platform.NewID()
		// All replay credit is received on a later local date, after the filter ends.
		watchStart := midnight.Add(48 * time.Hour)
		slice := time.Duration(seconds) * time.Second
		beat(id, session, 1, 0, watchStart)
		beat(id, session, 2, seconds*1000, watchStart.Add(slice))
		phase(id, "processing")
		beat(id, session, 3, seconds*1000, watchStart.Add(2*slice))
		phase(id, "archived")
		return id
	}

	unionOnly := withReplay("Union only", 5)
	qualifiedBoth := withReplay("Qualified both", 10)
	exec("UPDATE hhc_web.member_recording SET uploaded_at=$2,expires_at=$3,media_terminal=true WHERE id=$1", qualifiedBoth, midnight, midnight.Add(30*24*time.Hour))
	normal := upload("Ordinary upload")
	publish(normal, 1, midnight)
	beat(normal, platform.NewID(), 1, 0, midnight.Add(2*time.Hour))
	if _, err := repo.Unpublish(ctx, normal, 2, user, midnight.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	publish(normal, 3, midnight.Add(25*time.Hour))

	deleted := upload("Deleted upload")
	publish(deleted, 1, midnight)
	beat(deleted, platform.NewID(), 1, 0, midnight.Add(2*time.Hour))
	exec("UPDATE hhc_web.member_recording SET deleted_at=$2 WHERE id=$1", deleted, midnight.Add(48*time.Hour))
	deletedBroadcast := broadcast("Deleted broadcast", &midnight)
	exec("UPDATE hhc_web.member_recording SET deleted_at=$2 WHERE id=$1", deletedBroadcast, midnight.Add(48*time.Hour))
	legacy := upload("Legacy CLI live")
	publish(legacy, 1, midnight)
	exec(`INSERT INTO hhc_web.member_recording_capture (id,recording_id,actor_id,operation_key,active,payload_json)
		VALUES ($1,$2,$3,$1::uuid::text,false,'{"Create":{"liveEnabled":true}}')`, platform.NewID(), legacy, user)
	exec(`INSERT INTO hhc_web.member_recording_capture (id,recording_id,actor_id,operation_key,active,payload_json)
		VALUES ($1,$2,$3,$1::uuid::text,false,'{"Create":{"liveEnabled":false}}')`, platform.NewID(), normal, user)
	_ = upload("Unpublished upload")
	before := midnight.Add(-time.Microsecond)
	_ = broadcast("Before local midnight", &before)
	after := midnight.Add(24 * time.Hour)
	_ = broadcast("At next local midnight", &after)

	// The first retained live observation is reliable only with pre-live evidence.
	historical := broadcast("Historical signal", nil)
	phase(historical, "live")
	exec("UPDATE hhc_web.member_recording_broadcast_signal SET observed_at=$2 WHERE recording_id=$1 AND phase='live'", historical, midnight.Add(time.Hour))
	historicalRecord, err := repo.Get(ctx, historical)
	if err != nil || historicalRecord.BroadcastStartedAt == nil {
		t.Fatalf("expected shared historical projection: %+v %v", historicalRecord, err)
	}

	query := recordings.RecordingAnalyticsRequest{From: "2003-07-08", To: "2003-07-08", Limit: 2}
	report, err := service.ListAdminRecordingAnalytics(ctx, query)
	if err != nil {
		t.Fatal(err)
	}
	if report.Filter.Timezone != "Asia/Taipei" || report.MetricVersion != recordings.MetricVersion || !report.MeasuredAt.Equal(measuredAt) ||
		report.Summary.RecordingCount != 4 || report.Summary.MeasuredRecordingCount != 3 ||
		report.Summary.TotalViews == nil || *report.Summary.TotalViews != 2 || report.Summary.WatchSeconds == nil || *report.Summary.WatchSeconds != 30 ||
		len(report.Items) != 2 || report.NextCursor == nil {
		t.Fatalf("first page = %+v items=%+v", report, report.Items)
	}
	firstSummary := report.Summary
	items := append([]recordings.RecordingAnalyticsItem{}, report.Items...)
	query.Cursor = *report.NextCursor
	report, err = service.ListAdminRecordingAnalytics(ctx, query)
	if err != nil || len(report.Items) != 2 || report.NextCursor != nil || report.Summary.RecordingCount != firstSummary.RecordingCount ||
		report.Summary.MeasuredRecordingCount != firstSummary.MeasuredRecordingCount || report.Summary.TotalViews == nil ||
		*report.Summary.TotalViews != *firstSummary.TotalViews || report.Summary.WatchSeconds == nil || *report.Summary.WatchSeconds != *firstSummary.WatchSeconds {
		t.Fatalf("second page = %+v items=%+v error=%v", report, report.Items, err)
	}
	items = append(items, report.Items...)
	want := []string{unionOnly, qualifiedBoth, normal}
	slices.SortFunc(want, func(a, b string) int { return strings.Compare(b, a) })
	want = append([]string{historical}, want...)
	for i, item := range items {
		if item.RecordingID != want[i] {
			t.Fatalf("item %d = %s, want %s", i, item.RecordingID, want[i])
		}
		switch item.RecordingID {
		case unionOnly, qualifiedBoth:
			parts := int64(0)
			if item.RecordingID == qualifiedBoth {
				parts = 1
			}
			if item.Origin != "live" || item.DateBasis != "broadcast_start" || item.ReportAt == nil || !item.ReportAt.Equal(midnight) ||
				item.MetricStatus != "available" || item.LiveViews == nil || *item.LiveViews != parts || item.ReplayViews == nil || *item.ReplayViews != parts ||
				item.TotalViews == nil || *item.TotalViews != 1 || item.PeakConcurrent == nil || *item.PeakConcurrent != 0 {
				t.Fatalf("broadcast metric values: %+v", item)
			}
		case normal:
			if item.Origin != "upload" || item.DateBasis != "first_publication" || item.ReportAt == nil || !item.ReportAt.Equal(midnight) ||
				item.MetricStatus != "available" || item.LiveViews != nil || item.TotalViews == nil || *item.TotalViews != 0 ||
				item.ReplayViews == nil || *item.ReplayViews != 0 || item.WatchSeconds == nil || *item.WatchSeconds != 0 || item.TrackingSince == nil ||
				!item.TrackingSince.Equal(midnight.Add(2*time.Hour)) {
				t.Fatalf("upload metric values: %+v", item)
			}
		case historical:
			if item.ReportAt == nil || !item.ReportAt.Equal(*historicalRecord.BroadcastStartedAt) || item.MetricStatus != "not_started" ||
				item.TrackingSince != nil || item.TotalViews != nil || item.LiveViews != nil || item.ReplayViews != nil || item.WatchSeconds != nil || item.PeakConcurrent != nil {
				t.Fatalf("unmeasured broadcast: %+v", item)
			}
		}
	}

	unknownStarted := broadcast("Measured, no retained start evidence", nil)
	phase(unknownStarted, "live")
	exec("DELETE FROM hhc_web.member_recording_broadcast_signal WHERE recording_id=$1 AND phase='draft'", unknownStarted)
	beat(unknownStarted, platform.NewID(), 1, 0, midnight)
	unknownReplay := broadcast("Never announced, replay published", nil)
	exec("UPDATE hhc_web.member_recording SET uploaded_at=$2,expires_at=$3,published_at=$2,status='published' WHERE id=$1", unknownReplay, midnight, midnight.Add(time.Hour))
	pending := broadcast("Scheduled draft only", nil)
	phase(pending, "scheduled")
	unknown, err := service.ListAdminRecordingAnalytics(ctx, recordings.RecordingAnalyticsRequest{Origin: "live", Date: "unknown", Limit: 100})
	if err != nil || unknown.Filter.DateMode != "unknown" || unknown.Filter.From != "" || unknown.Filter.To != "" {
		t.Fatalf("unknown mode: %+v err=%v", unknown, err)
	}
	found := map[string]bool{}
	for i, item := range unknown.Items {
		found[item.RecordingID] = true
		if item.ReportAt != nil || item.DateBasis != "unknown" || (i > 0 && item.RecordingID >= unknown.Items[i-1].RecordingID) {
			t.Fatalf("unknown date ordering or basis: %+v", unknown.Items)
		}
	}
	if !found[unknownStarted] || !found[unknownReplay] || found[pending] || found[legacy] {
		t.Fatalf("wrong unknown members: %+v", unknown.Items)
	}

	unknownQuery := recordings.RecordingAnalyticsRequest{Origin: "live", Date: "unknown", Limit: 1}
	firstPage, err := service.ListAdminRecordingAnalytics(ctx, unknownQuery)
	if err != nil || len(firstPage.Items) != 1 || firstPage.NextCursor == nil {
		t.Fatalf("first unknown page: %+v err=%v", firstPage, err)
	}
	unknownQuery.Cursor = *firstPage.NextCursor
	secondPage, err := service.ListAdminRecordingAnalytics(ctx, unknownQuery)
	if err != nil || len(secondPage.Items) != 1 || (secondPage.NextCursor == nil) != (len(unknown.Items) == 2) {
		t.Fatalf("second unknown page: %+v err=%v", secondPage, err)
	}
	for i, page := range []recordings.RecordingAnalyticsReport{firstPage, secondPage} {
		item := page.Items[0]
		if item.RecordingID != unknown.Items[i].RecordingID || item.ReportAt != nil ||
			item.DateBasis != "unknown" || !reflect.DeepEqual(page.Summary, unknown.Summary) {
			t.Fatalf("unknown page %d changed ordering, basis, or summary: %+v", i+1, page)
		}
	}

	unknownUpload := upload("Published before an exact timestamp was recorded")
	exec("UPDATE hhc_web.member_recording SET status='published' WHERE id=$1", unknownUpload)
	unknown, err = service.ListAdminRecordingAnalytics(ctx, recordings.RecordingAnalyticsRequest{Origin: "upload", Date: "unknown", Limit: 100})
	if err != nil || !slices.ContainsFunc(unknown.Items, func(item recordings.RecordingAnalyticsItem) bool {
		return item.RecordingID == unknownUpload && item.ReportAt == nil && item.DateBasis == "unknown"
	}) {
		t.Fatalf("published upload missing from unknown dates: %+v error=%v", unknown, err)
	}

	unmeasured, err := service.ListAdminRecordingAnalytics(ctx, recordings.RecordingAnalyticsRequest{Origin: "live", From: "2003-07-09", To: "2003-07-09"})
	if err != nil || unmeasured.Summary.RecordingCount != 1 || unmeasured.Summary.MeasuredRecordingCount != 0 ||
		unmeasured.Summary.TotalViews != nil || unmeasured.Summary.WatchSeconds != nil {
		t.Fatalf("unmeasured report: %+v error=%v", unmeasured, err)
	}

	empty, err := service.ListAdminRecordingAnalytics(ctx, recordings.RecordingAnalyticsRequest{From: "2001-01-01", To: "2001-01-01"})
	if err != nil || empty.Summary.RecordingCount != 0 || empty.Summary.MeasuredRecordingCount != 0 || empty.Summary.TotalViews != nil ||
		empty.Summary.WatchSeconds != nil || empty.Items == nil || len(empty.Items) != 0 || empty.NextCursor != nil {
		t.Fatalf("empty report: %+v error=%v", empty, err)
	}
}
