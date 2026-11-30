package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/recordings"
)

type analyticsEndpointRepository struct{ recordings.Repository }

func (analyticsEndpointRepository) Get(context.Context, string) (recordings.Recording, error) {
	return recordings.Recording{}, recordings.ErrNotFound
}

func (analyticsEndpointRepository) ListRecordingAnalytics(_ context.Context, query recordings.RecordingAnalyticsQuery) (recordings.RecordingAnalyticsSummary, []recordings.RecordingAnalyticsItem, error) {
	if query.Origin == "upload" {
		return recordings.RecordingAnalyticsSummary{}, nil, nil
	}
	items := make([]recordings.RecordingAnalyticsItem, query.Limit)
	for i := range items {
		items[i] = recordings.RecordingAnalyticsItem{RecordingID: "00000000-0000-4000-8000-000000000003", ReportAt: query.From}
	}
	return recordings.RecordingAnalyticsSummary{}, items, nil
}

func TestAdminRecordingAnalyticsRouteAndInput(t *testing.T) {
	const path = "/api/admin/recordings/analytics"
	for _, tc := range []struct {
		name, query, method, scope, code string
		enabled, trusted                 bool
		status                           int
	}{
		{name: "disabled uses analytics outage response", query: "?date=unknown", trusted: true, scope: "cms:recordings:read", status: 503, code: "recording_analytics_unavailable"},
		{name: "trusted Gateway required", enabled: true, scope: "cms:recordings:read", status: 401},
		{name: "recording write scope alone cannot view", enabled: true, trusted: true, scope: "cms:recordings:write", status: 403},
		{name: "recording read scope allowed", enabled: true, trusted: true, scope: "cms:recordings:read", query: "?date=unknown", status: 200},
		{name: "HEAD denied", enabled: true, trusted: true, scope: "cms:recordings:read", query: "?date=unknown", method: "HEAD", status: 405},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := NewWithContent(nil, nil, nil, nil, "api-gateway", "synthetic-test", false).
				WithRecordings(recordings.NewService(analyticsEndpointRepository{}, "", nil, time.Now).WithVideoAnalytics(tc.enabled)).
				WithAuditOutbox(&bulletinAuditOutbox{}, time.Now).Routes()
			method := tc.method
			if method == "" {
				method = http.MethodGet
			}
			req := httptest.NewRequest(method, path+tc.query, nil)
			if tc.trusted {
				trusted(req, tc.scope)
				req.Header.Set("X-HHC-User-ID", "00000000-0000-4000-8000-000000000001")
				req.Header.Set("dapr-api-token", "synthetic-test")
			}
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			if res.Code != tc.status {
				t.Fatalf("status=%d, want %d: %s", res.Code, tc.status, res.Body)
			}
			if got := res.Header().Get("Cache-Control"); got != "private, no-store" {
				t.Fatalf("Cache-Control=%q", got)
			}
			if tc.code != "" {
				var body struct {
					Error struct{ Code string }
				}
				if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil || body.Error.Code != tc.code {
					t.Fatalf("response=%s, want %s: %v", res.Body, tc.code, err)
				}
			}
		})
	}
}

func TestAdminRecordingAnalyticsQueryValidationAndCursorBinding(t *testing.T) {
	const route = "/api/admin/recordings/analytics"
	handler := NewWithContent(nil, nil, nil, nil, "api-gateway", "", false).
		WithRecordings(recordings.NewService(analyticsEndpointRepository{}, "", nil, time.Now).WithVideoAnalytics(true)).Routes()
	get := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		trusted(req, "cms:recordings:read")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		return response
	}
	read := func(path string) recordings.RecordingAnalyticsReport {
		t.Helper()
		response := get(path)
		var body struct {
			Data recordings.RecordingAnalyticsReport
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || response.Code != 200 {
			t.Fatalf("%s: status=%d body=%s err=%v", path, response.Code, response.Body, err)
		}
		return body.Data
	}
	unknown := read(route + "?date=unknown")
	if unknown.Filter.DateMode != "unknown" || unknown.Filter.Origin != "all" || len(unknown.Items) != 25 || unknown.NextCursor == nil {
		t.Fatalf("unexpected defaults: %+v", unknown)
	}
	dated := read(route + "?origin=live&from=2024-01-01&to=2024-12-31&limit=100")
	if dated.Filter.DateMode != "range" || dated.Filter.Origin != "live" || len(dated.Items) != 100 || dated.NextCursor == nil {
		t.Fatalf("max range and page: %+v", dated)
	}
	validContinuation := route + "?from=2024-01-01&origin=live&to=2024-12-31&limit=1&cursor=" + *dated.NextCursor
	if got := read(validContinuation); len(got.Items) != 1 {
		t.Fatalf("same filter, changed page size: %+v", got)
	}
	rawCursor, err := base64.RawURLEncoding.DecodeString(*dated.NextCursor)
	if err != nil {
		t.Fatal(err)
	}
	queryPrefix := strings.TrimSuffix(validContinuation, *dated.NextCursor)
	cursorWithField := func(field string) string {
		body := strings.TrimSuffix(string(rawCursor), "}") + field + "}"
		return queryPrefix + base64.RawURLEncoding.EncodeToString([]byte(body))
	}
	for _, invalid := range []string{
		queryPrefix + "%0A" + *dated.NextCursor,
		cursorWithField(`,"unknown":true`),
		cursorWithField(`,"v":1`),
	} {
		response := get(invalid)
		if response.Code != 400 {
			t.Errorf("noncanonical cursor accepted: %d %s", response.Code, response.Body)
		}
	}
	for _, query := range []string{
		"", "from=2024-01-01", "to=2024-01-01", "date=range", "date=unknown&from=2024-01-01",
		"date=unknown&to=2024-01-01", "date=unknown&date=unknown", "date=unknown&origin=other", "date=unknown&origin=",
		"date=unknown&%6frigin=all&origin=all", "date=unknown&whatever=yes", "date=unknown&limit=0", "date=unknown&limit=101",
		"date=unknown&limit=%2B1", "date=unknown&limit=1&limit=2", "date=unknown&limit=%FF", "date=unknown&cursor=",
		"date=unknown&cursor=%", "date=unknown&cursor=x", "date=unknown&cursor=" + strings.Repeat("x", 257),
		"from=2024-1-01&to=2024-01-02", "from=2024-02-30&to=2024-12-31", "from=2024-12-31&to=2024-01-01",
		"from=2024-01-01&to=2025-01-01", "from=0000-01-01&to=0000-01-02",
		"date=unknown&cursor=" + *dated.NextCursor,
		"date=unknown&origin=live&cursor=" + *unknown.NextCursor,
		"from=2024-01-01&to=2024-12-31&cursor=" + *dated.NextCursor,
		"origin=live&from=2024-01-01&to=2024-12-30&cursor=" + *dated.NextCursor,
	} {
		response := get(route + "?" + query)
		if response.Code != 400 || response.Header().Get("Cache-Control") != "private, no-store" {
			t.Errorf("query %q accepted: %d %s", query, response.Code, response.Body)
		}
	}
	legacy := get("/api/admin/recordings/00000000-0000-4000-8000-000000000003/metrics?limit=1")
	if legacy.Code != 400 {
		t.Fatalf("per-recording metrics grew a query allowance: %d", legacy.Code)
	}
	service := httptest.NewRecorder()
	handler.ServeHTTP(service, serviceRequest(http.MethodGet, route+"?date=unknown"))
	if service.Code != 403 {
		t.Fatalf("service principal permitted: %d %s", service.Code, service.Body)
	}
}

func TestAdminRecordingAnalyticsAuthenticatesPrivateHTTPSGateway(t *testing.T) {
	handler := NewWithContent(nil, nil, nil, nil, "api-gateway", "", false).
		WithoutDapr(true).WithGatewayPrivateTokens("analytics-test", "analytics-live-test").
		WithRecordings(recordings.NewService(analyticsEndpointRepository{}, "", nil, time.Now).WithVideoAnalytics(true)).Routes()
	for _, tc := range []struct {
		token string
		want  int
	}{{"analytics-test", 200}, {"analytics-live-test", 401}, {"", 401}} {
		request := httptest.NewRequest(http.MethodGet, "/api/admin/recordings/analytics?date=unknown&origin=upload", nil)
		trusted(request, "cms:recordings:read")
		request.Header.Del("Dapr-Caller-App-Id")
		request.Header.Set(privateServiceCallerHeader, "api-gateway")
		request.Header.Set(privateServiceTokenHeader, tc.token)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != tc.want {
			t.Fatalf("private transport status=%d, want %d: %s", response.Code, tc.want, response.Body)
		}
		if tc.want == 200 && !strings.Contains(response.Body.String(), `"items":[],"nextCursor":null`) {
			t.Fatalf("empty report encoding: %s", response.Body)
		}
	}
}
