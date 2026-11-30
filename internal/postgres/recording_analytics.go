package postgres

import (
	"context"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/recordings"
)

const recordingAnalyticsReadTimeout = 2 * time.Second

// The summary and page share this statement's MVCC snapshot. The seek and
// limit apply only to the page, while summary covers the complete selection.
const recordingAnalyticsSQL = `
WITH live_candidates AS MATERIALIZED (
    SELECT member_recording.id, member_recording.title_override,
        COALESCE(` + recordedBroadcastStart + `, ` + retainedBroadcastStart + `) AS report_at,
        (member_recording.published_at IS NOT NULL OR member_recording.status='published') AS published
    FROM hhc_web.member_recording_broadcast b
    JOIN hhc_web.member_recording ON member_recording.id=b.recording_id
    WHERE $1<>'upload' AND member_recording.is_broadcast AND member_recording.deleted_at IS NULL
),
candidates AS (
    SELECT id, title_override, 'live' AS origin, report_at, published
    FROM live_candidates
    WHERE ($2::timestamptz IS NULL AND report_at IS NULL) OR (report_at >= $2 AND report_at < $3)

    UNION ALL

    SELECT id, title_override, 'upload', published_at, true
    FROM hhc_web.member_recording
    WHERE $1<>'live' AND NOT is_broadcast AND deleted_at IS NULL
        AND (published_at IS NOT NULL OR status='published')
        AND (($2::timestamptz IS NULL AND published_at IS NULL) OR (published_at >= $2 AND published_at < $3))
        AND NOT EXISTS (
            SELECT 1 FROM hhc_web.member_recording_capture c
            WHERE c.recording_id=member_recording.id AND c.payload_json #>> '{Create,liveEnabled}'='true'
        )
),
selected AS MATERIALIZED (
    SELECT c.id, c.title_override, c.origin, c.report_at,
        m.tracking_since, m.live_views, m.replay_views, m.total_views, m.watch_ms, m.peak_concurrent
    FROM candidates c
    LEFT JOIN hhc_web.member_recording_metrics m ON m.recording_id=c.id
    WHERE c.report_at IS NOT NULL OR c.published OR m.tracking_since IS NOT NULL
),
summary AS (
    SELECT count(*) AS recording_count, count(tracking_since) AS measured_count,
        sum(total_views)::bigint AS total_views, sum(watch_ms)::double precision / 1000 AS watch_seconds
    FROM selected
),
page AS (
    SELECT * FROM selected
    WHERE $4::uuid IS NULL OR CASE WHEN $2::timestamptz IS NULL THEN id < $4 ELSE (report_at,id) < ($5::timestamptz,$4) END
    ORDER BY report_at DESC, id DESC
    LIMIT $6
)
SELECT summary.recording_count, summary.measured_count, summary.total_views, summary.watch_seconds,
    COALESCE(page.id::text,''), COALESCE(page.title_override,''), COALESCE(page.origin,''), page.report_at,
    page.tracking_since, CASE WHEN page.origin='live' THEN page.live_views END, page.replay_views, page.total_views,
    page.watch_ms::double precision / 1000, page.peak_concurrent
FROM summary LEFT JOIN page ON true
ORDER BY page.report_at DESC, page.id DESC
`

func (r *RecordingRepository) ListRecordingAnalytics(ctx context.Context, query recordings.RecordingAnalyticsQuery) (recordings.RecordingAnalyticsSummary, []recordings.RecordingAnalyticsItem, error) {
	var summary recordings.RecordingAnalyticsSummary
	ctx, cancel := context.WithTimeout(ctx, recordingAnalyticsReadTimeout)
	defer cancel()
	tx, finish, err := r.beginRecordingTransaction(ctx)
	if err != nil {
		return summary, nil, err
	}
	defer finish()
	var afterID any
	if query.AfterID != "" {
		afterID = query.AfterID
	}
	rows, err := tx.QueryContext(ctx, recordingAnalyticsSQL, query.Origin, query.From, query.Until, afterID, query.AfterReportAt, query.Limit)
	if err != nil {
		return summary, nil, err
	}
	defer rows.Close()

	items := make([]recordings.RecordingAnalyticsItem, 0, query.Limit)
	for rows.Next() {
		var item recordings.RecordingAnalyticsItem
		if err := rows.Scan(&summary.RecordingCount, &summary.MeasuredRecordingCount, &summary.TotalViews, &summary.WatchSeconds,
			&item.RecordingID, &item.Title, &item.Origin, &item.ReportAt, &item.TrackingSince,
			&item.LiveViews, &item.ReplayViews, &item.TotalViews, &item.WatchSeconds, &item.PeakConcurrent); err != nil {
			return summary, nil, err
		}
		if item.RecordingID == "" {
			continue
		}
		item.DateBasis = "unknown"
		if item.ReportAt != nil {
			switch item.Origin {
			case "live":
				item.DateBasis = "broadcast_start"
			case "upload":
				item.DateBasis = "first_publication"
			}
		}
		item.MetricStatus = "not_started"
		if item.TrackingSince != nil {
			item.MetricStatus = "available"
		}
		items = append(items, item)
	}
	return summary, items, rows.Err()
}
