package onlinebulletins

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/airesponses"
	"io"
	"net/http"
	"testing"
)

type fixtureInference struct {
	origin string
	client *http.Client
}

func (f fixtureInference) Infer(ctx context.Context, id string, in airesponses.Input, max int64) (airesponses.Inference, error) {
	var out airesponses.Inference
	payload, err := json.Marshal(in)
	if err != nil {
		return out, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", f.origin+"/fixture", bytes.NewReader(payload))
	if err != nil {
		return out, err
	}
	client := *f.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	r, err := client.Do(req)
	if err != nil {
		return out, err
	}
	defer r.Body.Close()
	var response struct{ Status, Model, Output string }
	data, err := io.ReadAll(io.LimitReader(r.Body, max+1))
	if err != nil || int64(len(data)) > max || r.StatusCode != 200 || json.Unmarshal(data, &response) != nil {
		return out, ErrRecognition
	}
	out.Receipts = []airesponses.Receipt{{RequestID: id, Revision: response.Model, Outcome: "succeeded", Usage: &airesponses.Usage{InputTokens: 1200, OutputTokens: 250, ReasoningTokens: 30}}}
	if response.Status != "completed" || response.Output == "" {
		out.Receipts[0].Outcome = "unknown"
		return out, ErrRecognition
	}
	out.Output = response.Output
	return out, nil
}

type uncertainPage struct{ ids []string }

func (m *uncertainPage) Infer(_ context.Context, id string, _ airesponses.Input, _ int64) (airesponses.Inference, error) {
	m.ids = append(m.ids, id)
	return airesponses.Inference{Receipts: []airesponses.Receipt{{RequestID: id, Revision: RecognitionModelName, Outcome: "unknown", Usage: &airesponses.Usage{InputTokens: 15}}}}, airesponses.ErrUnknown
}
func TestUnknownPageRetainsUsageWithoutStartingAnotherPass(t *testing.T) {
	transport := new(uncertainPage)
	c, err := NewExtractor(transport)
	if err != nil {
		t.Fatal(err)
	}
	ctx := airesponses.WithReviewJob(context.Background(), "recognition/fixture")
	page := recognitionFixture(t)
	_, usage, err := c.RecognizeVerifiedPage(ctx, page, nil)
	if err == nil || usage.InputTokens != 15 || len(transport.ids) != 1 || transport.ids[0] == "" {
		t.Fatal("uncertain page advanced or lost usage", usage, transport.ids)
	}
	for _, pass := range []int{0, 1} {
		_, _, _ = c.RecognizePage(airesponses.WithReviewPass(ctx, pass), page)
	}
	if len(transport.ids) != 3 || transport.ids[0] != transport.ids[1] || transport.ids[0] == transport.ids[2] {
		t.Fatal("pass identity drift")
	}
}
