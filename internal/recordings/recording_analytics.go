package recordings

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"time"
	_ "time/tzdata"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/assetclient"
)

const (
	recordingAnalyticsTimezone        = "Asia/Taipei"
	recordingAnalyticsCursorMaxLength = 256
	RecordingAnalyticsMaxLimit        = 100
	recordingAnalyticsDefaultLimit    = 25
	recordingAnalyticsMaxDays         = 366
)

var recordingAnalyticsLocation, recordingAnalyticsLocationErr = time.LoadLocation(recordingAnalyticsTimezone)

type RecordingAnalyticsRequest struct {
	Origin, Date, From, To, Cursor string
	Limit                          int
}

type RecordingAnalyticsFilter struct {
	Timezone string `json:"timezone"`
	Origin   string `json:"origin"`
	DateMode string `json:"dateMode"`
	From     string `json:"from,omitempty"`
	To       string `json:"to,omitempty"`
}

type RecordingAnalyticsSummary struct {
	RecordingCount         int64    `json:"recordingCount"`
	MeasuredRecordingCount int64    `json:"measuredRecordingCount"`
	TotalViews             *int64   `json:"totalViews"`
	WatchSeconds           *float64 `json:"watchSeconds"`
}

type RecordingAnalyticsItem struct {
	RecordingID    string     `json:"recordingId"`
	Title          string     `json:"title"`
	Origin         string     `json:"origin"`
	ReportAt       *time.Time `json:"reportAt"`
	DateBasis      string     `json:"dateBasis"`
	TrackingSince  *time.Time `json:"trackingSince"`
	MetricStatus   string     `json:"metricStatus"`
	LiveViews      *int64     `json:"liveViews"`
	ReplayViews    *int64     `json:"replayViews"`
	TotalViews     *int64     `json:"totalViews"`
	WatchSeconds   *float64   `json:"watchSeconds"`
	PeakConcurrent *int64     `json:"peakConcurrent"`
}

type RecordingAnalyticsReport struct {
	MetricVersion string                    `json:"metricVersion"`
	MeasuredAt    time.Time                 `json:"measuredAt"`
	Filter        RecordingAnalyticsFilter  `json:"filter"`
	Summary       RecordingAnalyticsSummary `json:"summary"`
	Items         []RecordingAnalyticsItem  `json:"items"`
	NextCursor    *string                   `json:"nextCursor"`
}

type RecordingAnalyticsQuery struct {
	Origin        string
	From, Until   *time.Time
	AfterReportAt *time.Time
	AfterID       string
	Limit         int
}

type recordingAnalyticsRepository interface {
	ListRecordingAnalytics(context.Context, RecordingAnalyticsQuery) (RecordingAnalyticsSummary, []RecordingAnalyticsItem, error)
}

type recordingAnalyticsCursor struct {
	Version int        `json:"v"`
	Filter  string     `json:"filter"`
	ID      string     `json:"id"`
	At      *time.Time `json:"at,omitempty"`
}

func (s *Service) ListAdminRecordingAnalytics(ctx context.Context, request RecordingAnalyticsRequest) (RecordingAnalyticsReport, error) {
	filter, query, err := request.selection()
	if err != nil {
		return RecordingAnalyticsReport{}, err
	}
	digest := searchDigest(filter.Origin + "|" + filter.DateMode + "|" + filter.From + "|" + filter.To)
	if request.Cursor != "" {
		cursor, err := parseRecordingAnalyticsCursor(request.Cursor, digest, query)
		if err != nil {
			return RecordingAnalyticsReport{}, err
		}
		query.AfterID, query.AfterReportAt = cursor.ID, cursor.At
	}

	repo, ok := s.repo.(recordingAnalyticsRepository)
	if !ok {
		return RecordingAnalyticsReport{}, assetclient.ErrUnavailable
	}
	measuredAt := s.now().UTC()
	limit := query.Limit
	query.Limit++ // One lookahead row determines whether a continuation exists.
	summary, items, err := repo.ListRecordingAnalytics(ctx, query)
	if err != nil {
		return RecordingAnalyticsReport{}, err
	}
	report := RecordingAnalyticsReport{
		MetricVersion: MetricVersion,
		MeasuredAt:    measuredAt,
		Filter:        filter,
		Summary:       summary,
		Items:         items,
	}
	if report.Items == nil {
		report.Items = []RecordingAnalyticsItem{}
	}
	if len(items) > limit {
		report.Items = items[:limit]
		last := report.Items[limit-1]
		raw, err := json.Marshal(recordingAnalyticsCursor{Version: 1, Filter: digest, ID: last.RecordingID, At: last.ReportAt})
		if err != nil {
			return RecordingAnalyticsReport{}, err
		}
		cursor := base64.RawURLEncoding.EncodeToString(raw)
		report.NextCursor = &cursor
	}
	return report, nil
}

func (request RecordingAnalyticsRequest) selection() (RecordingAnalyticsFilter, RecordingAnalyticsQuery, error) {
	filter := RecordingAnalyticsFilter{Timezone: recordingAnalyticsTimezone, Origin: request.Origin, DateMode: "range"}
	if filter.Origin == "" {
		filter.Origin = "all"
	}
	if filter.Origin != "all" && filter.Origin != "live" && filter.Origin != "upload" {
		return filter, RecordingAnalyticsQuery{}, ErrInvalid
	}
	query := RecordingAnalyticsQuery{Origin: filter.Origin, Limit: request.Limit}
	if query.Limit == 0 {
		query.Limit = recordingAnalyticsDefaultLimit
	}
	if query.Limit < 1 || query.Limit > RecordingAnalyticsMaxLimit {
		return filter, query, ErrInvalid
	}
	if request.Date == "unknown" && request.From == "" && request.To == "" {
		filter.DateMode = "unknown"
		return filter, query, nil
	}
	if request.Date != "" {
		return filter, query, ErrInvalid
	}

	// Count calendar days in UTC first. Convert both boundaries to local time
	// independently so the filter does not assume equal-length calendar days.
	first, errFirst := time.Parse(time.DateOnly, request.From)
	last, errLast := time.Parse(time.DateOnly, request.To)
	if errFirst != nil || errLast != nil || first.Year() < 1 || last.Before(first) ||
		first.Format(time.DateOnly) != request.From || last.Format(time.DateOnly) != request.To ||
		last.Sub(first) >= recordingAnalyticsMaxDays*24*time.Hour {
		return filter, query, ErrInvalid
	}
	if recordingAnalyticsLocationErr != nil {
		return filter, query, recordingAnalyticsLocationErr
	}
	from := time.Date(first.Year(), first.Month(), first.Day(), 0, 0, 0, 0, recordingAnalyticsLocation)
	nextDay := last.AddDate(0, 0, 1)
	until := time.Date(nextDay.Year(), nextDay.Month(), nextDay.Day(), 0, 0, 0, 0, recordingAnalyticsLocation)
	query.From, query.Until = &from, &until
	filter.From, filter.To = request.From, request.To
	return filter, query, nil
}

func parseRecordingAnalyticsCursor(value, filter string, query RecordingAnalyticsQuery) (recordingAnalyticsCursor, error) {
	var cursor recordingAnalyticsCursor
	if len(value) > recordingAnalyticsCursorMaxLength {
		return cursor, ErrInvalid
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(value)
	if err != nil || json.Unmarshal(raw, &cursor) != nil || cursor.Version != 1 ||
		cursor.Filter != filter || !validLiveUUID(cursor.ID) || (query.From == nil) != (cursor.At == nil) {
		return cursor, ErrInvalid
	}
	if cursor.At != nil && (cursor.At.Before(*query.From) || !cursor.At.Before(*query.Until)) {
		return cursor, ErrInvalid
	}
	// Require the exact encoding issued by this service, including the known JSON fields.
	canonical, err := json.Marshal(cursor)
	if err != nil || base64.RawURLEncoding.EncodeToString(canonical) != value {
		return cursor, ErrInvalid
	}
	return cursor, nil
}
