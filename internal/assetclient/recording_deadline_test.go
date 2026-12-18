package assetclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type failedRecordingBody struct{ cause error }

func (b failedRecordingBody) Read([]byte) (int, error) { return 0, b.cause }

func TestRecordingReadRetainsOnlyCancellationClass(t *testing.T) {
	id := strings.Repeat("a", 32)
	items := []RecordingLifecycleBinding{{RecordingID: "private-id", PackageID: id}}
	for _, stage := range []string{"headers", "body", "timer"} {
		for _, cause := range []error{context.DeadlineExceeded, context.Canceled} {
			if stage == "timer" && cause == context.Canceled {
				continue
			}
			t.Run(stage+"/"+cause.Error(), func(t *testing.T) {
				client := &Client{baseURL: "https://private.invalid", http: &http.Client{Transport: diagnosticTransport(func(r *http.Request) (*http.Response, error) {
					failure := fmt.Errorf("private-detail: %w", cause)
					switch stage {
					case "headers":
						return nil, failure
					case "timer":
						<-r.Context().Done()
						return nil, r.Context().Err()
					}
					return &http.Response{StatusCode: 200, Body: io.NopCloser(failedRecordingBody{failure})}, nil
				})}}
				if stage == "timer" {
					client.http.Timeout = 10 * time.Millisecond
				}
				ctx := context.Background()
				_, batch := client.GetReadyRecordingPackages(ctx, items)
				_, lifecycle := client.RecordingLifecycle(ctx, items)
				_, ready := client.GetReadyRecordingPackage(ctx, id, "private-id")
				_, grant := client.IssueRecordingPackageGrant(ctx, id, "private-id", "private-scope", time.Now())
				_, capture := client.GetRecordingCapture(ctx, id, "", 1)
				_, progress := client.GetRecordingLiveProgress(ctx, id)
				_, liveGrant := client.IssueRecordingLiveGrant(ctx, id, "private-id", "private-user", "private-scope", time.Now())
				for op, err := range map[string]error{"capture": capture, "progress": progress, "liveGrant": liveGrant, "batch": batch, "lifecycle": lifecycle, "ready": ready, "grant": grant} {
					if !errors.Is(err, ErrUnavailable) || !errors.Is(err, cause) || strings.Contains(err.Error(), "private") {
						t.Errorf("%s did not preserve sanitized cancellation semantics", op)
					}
				}
			})
		}
	}
}
