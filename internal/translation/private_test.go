package translation

import (
	"context"
	"errors"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/airesponses"
	"strings"
	"testing"
	"time"
)

type fakePurpose struct {
	output string
	calls  int
	input  airesponses.Input
	err    error
	wait   bool
}

func (f *fakePurpose) Infer(ctx context.Context, id string, input airesponses.Input, max int64) (airesponses.Inference, error) {
	f.calls++
	f.input = input
	if f.wait {
		<-ctx.Done()
		return airesponses.Inference{}, ctx.Err()
	}
	if f.err != nil {
		return airesponses.Inference{}, f.err
	}
	return airesponses.Inference{Output: f.output, Receipts: []airesponses.Receipt{{Provider: "azure", Revision: "revision", Model: "model", AttemptID: "attempt"}}}, nil
}

func TestSeparatePrivatePurposes(t *testing.T) {
	trans := &fakePurpose{output: `{"title":"title"}`}
	summary := &fakePurpose{output: `{"summary":"消息摘要"}`}
	c := PrivateAI{client: trans, summary: summary, timeout: time.Second}
	ctx := airesponses.WithReviewJob(t.Context(), "intent")
	req := Request{Module: "news", SourceLocale: "zh-Hant", TargetLocale: "en", Fields: map[string]string{"title": "UNIQUE-SOURCE"}}
	result, err := c.Generate(ctx, req)
	if err != nil || result.Fields["title"] != "title" || result.RequestID == "" || result.AttemptID != "attempt" || result.Revision != "revision" {
		t.Fatalf("translation failed: %v", err)
	}
	req.Purpose = "summary"
	req.TargetLocale = req.SourceLocale
	second, err := c.Generate(ctx, req)
	if err != nil || second.Fields["summary"] != "消息摘要" || second.RequestID == result.RequestID || trans.calls != 1 || summary.calls != 1 {
		t.Fatal("purpose mismatch")
	}
	for _, f := range []*fakePurpose{trans, summary} {
		if !strings.Contains(f.input.Text, "UNIQUE-SOURCE") || strings.Contains(f.input.Instructions, "UNIQUE-SOURCE") || f.input.ResponseSchema == nil {
			t.Fatal("source separation")
		}
	}
	if !strings.Contains(summary.input.Instructions, "same source language") || !strings.Contains(summary.input.Instructions, "never add facts") {
		t.Fatal("summary instructions")
	}
	summary.err = airesponses.ErrUnknown
	if result, err := c.Generate(ctx, req); !errors.Is(err, ErrProvider) || result.RequestID != second.RequestID || trans.calls != 1 || summary.calls != 2 {
		t.Fatal("unknown should never resend or switch purpose")
	}
	if _, err := c.Generate(t.Context(), req); err == nil || summary.calls != 2 {
		t.Fatal("missing intent")
	}
	summary.wait = true
	c.timeout = time.Millisecond
	if _, err := c.Generate(ctx, req); !errors.Is(err, ErrTimeout) {
		t.Fatal("timeout")
	}
}

func TestPrivateRejectsMalformedTitleRule(t *testing.T) {
	tests := []struct {
		name string
		rule string
	}{
		{name: "missing field", rule: `{"kind":"gospel_dinner","sequence":"432","sourceQualifier":"","localizedQualifier":"","sourceEventName":"璨恩的尋根"}`},
		{name: "unknown field", rule: `{"kind":"none","sequence":"","sourceQualifier":"","localizedQualifier":"","sourceEventName":"","localizedEventName":"","extra":"value"}`},
		{name: "wrong type", rule: `{"kind":"none","sequence":432,"sourceQualifier":"","localizedQualifier":"","sourceEventName":"","localizedEventName":""}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			output := `{"title":"ignored","titleRule":` + test.rule + `}`
			request := Request{Module: "news", SourceLocale: "zh-Hant", TargetLocale: "ja", Fields: map[string]string{"title": "綠野仙蹤"}}
			_, err := decodeResult(output, request)
			if !errors.Is(err, ErrProvider) {
				t.Fatalf("error = %v, want ErrProvider", err)
			}
		})
	}
}

func TestSummaryReceiptCorrelation(t *testing.T) {
	client := &fakePurpose{output: `{"summary":"完整摘要。"}`}
	generator := &PrivateAI{summary: client, timeout: time.Second}
	repo := &translationRepositoryStub{}
	svc := NewService(nil, nil, generator, repo, testServiceConfig())
	input := SummaryRequest{ResourceID: "10000000-0000-4000-8000-000000000001", Locale: "ja", Title: "來源", Body: "內容", Actor: "actor-1", SourceVersion: 7}
	if _, err := svc.GenerateSummary(t.Context(), input); err != nil {
		t.Fatal(err)
	}
	event := repo.audits[0]
	if event.RequestID == "" || event.AttemptID != "attempt" || event.Revision != "revision" || event.SourceVersion != 7 || event.Provider != "azure" || event.Deployment != "model" || event.Action != "news_summary_generate" {
		t.Fatal("missing audit binding")
	}
	client.err = airesponses.ErrUnknown
	if _, err := svc.GenerateSummary(t.Context(), input); !errors.Is(err, ErrProvider) {
		t.Fatal("uncertain result accepted")
	}
	failed := repo.audits[1]
	if failed.RequestID == "" || failed.RequestID == event.RequestID || failed.AttemptID != "" || failed.Provider != "unknown" || client.calls != 2 {
		t.Fatal("unknown audit incorrectly attributed")
	}
}
