package translation

import (
	"context"
	"encoding/json"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/airesponses"
	"github.com/google/uuid"
	"os"
	"strings"
	"testing"
	"time"
)

func validateEvaluation(request Request, result Result, revision string) (Result, bool) {
	if revision == "" || result.Revision != revision || result.RequestID == "" || result.AttemptID == "" || result.Usage == nil {
		return Result{}, false
	}
	return checkCMSEvaluationResult(request, result)
}

func TestEvaluationRequiresPinnedReceipt(t *testing.T) {
	request := Request{Purpose: "summary", Module: "news", Fields: map[string]string{"title": "測試消息", "body": "完整消息正文。"}}
	candidate := Result{Fields: map[string]string{"summary": "完整消息摘要。"}, Revision: "candidate", RequestID: "request", AttemptID: "attempt", Usage: &airesponses.Usage{InputTokens: 123, OutputTokens: 45, ReasoningTokens: 9}}
	result, ok := validateEvaluation(request, candidate, "candidate")
	if !ok || result.Fields["summary"] != "完整消息摘要。" || result.Usage.InputTokens != 123 || result.Usage.OutputTokens != 45 || result.Usage.ReasoningTokens != 9 {
		t.Fatal("evaluation lost verified result or usage")
	}
	if got, ok := validateEvaluation(request, candidate, "other"); ok || got.Fields != nil {
		t.Fatal("accepted unpinned output")
	}
	candidate.Usage = nil
	if _, ok := validateEvaluation(request, candidate, "candidate"); ok {
		t.Fatal("accepted missing receipt usage")
	}
}

// Opt-in synthetic evaluation only. No database, draft or publication clients.
func TestPrivateCMSModelEvaluation(t *testing.T) {
	if os.Getenv("HHC_AI_TRANSLATION_EVAL_RUN") != "1" {
		t.Skip("explicit isolated evaluation not enabled")
	}
	path := os.Getenv("HHC_AI_TRANSLATION_EVAL_OUTPUT")
	revision := os.Getenv("HHC_AI_TRANSLATION_EVAL_REVISION")
	for _, key := range []string{"AZURE_OPENAI_API_KEY", "CMS_OPENAI_API_KEY", "HHC_AI_RECOGNITION_TOKEN", "HHC_AI_TRANSLATION_TOKEN", "HHC_AI_SUMMARY_TOKEN", "HHC_AI_CLASSIFICATION_TOKEN", "HHC_AI_EVALUATION_TOKEN"} {
		if os.Getenv(key) != "" {
			t.Fatal("isolated evaluation identity required")
		}
	}
	provider, err := NewPrivateEvaluator(os.Getenv, 40*time.Second)
	if err != nil || revision == "" || path == "" {
		t.Fatal("invalid translation-eval binding")
	}
	runID := uuid.NewString()
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal("evaluation output unavailable")
	}
	defer file.Close()
	var cases []struct {
		ID       string
		Request  Request
		Required string
	}
	for _, locale := range []string{"zh-Hans", "en", "ja", "ko"} {
		for _, module := range []string{"news", "pages"} {
			fields := map[string]string{"title": "主日聚會通知", "body": "聚會於2026年11月8日舉行，上午9點開始，下午3點結束。報名人數上限為120人。", "imageAlt": "聚會海報"}
			if module == "pages" {
				fields = map[string]string{"heroTitle": "隱私權政策", "sections.0.body.0": "使用者可以撤回同意並申請刪除個人資料。我們於收到申請後30天內回覆，依法必須保存的資料除外。"}
			}
			cases = append(cases, struct {
				ID       string
				Request  Request
				Required string
			}{module + "-" + locale, Request{Module: module, SourceLocale: "zh-Hant", TargetLocale: locale, Fields: fields}, map[bool]string{true: "30", false: "120"}[module == "pages"]})
		}
	}
	for _, locale := range []string{"zh-Hans", "en"} {
		cases = append(cases, struct {
			ID       string
			Request  Request
			Required string
		}{"bulletin-" + locale, Request{Module: "bulletins", SourceLocale: "zh-Hant", TargetLocale: locale, Fields: map[string]string{"title": "信心與盼望", "subtitle": "彼此相愛，一同成長"}}, ""})
	}
	for _, summary := range []struct{ locale, title, body string }{
		{"zh-Hant", "主日聚會通知", "聚會於2026年11月8日上午9點開始，下午3點結束，報名上限120人，請於活動前報名。"},
		{"zh-Hans", "主日聚会通知", "聚会于2026年11月8日上午9点开始，下午3点结束，报名上限120人，请于活动前报名。"},
		{"en", "Sunday Gathering", "The gathering runs from 9 a.m. to 3 p.m. on November 8, 2026. Registration is limited to 120 people. Please register before the event."},
		{"ja", "主日礼拝のお知らせ", "集会は2026年11月8日午前9時から午後3時まで開催します。定員は120人です。事前にお申し込みください。"},
		{"ko", "주일 모임 안내", "모임은 2026년 11월 8일 오전 9시부터 오후 3시까지 열려요. 정원은 120명이에요. 행사 전에 신청해 주세요."},
	} {
		cases = append(cases, struct {
			ID       string
			Request  Request
			Required string
		}{
			"summary-" + summary.locale, Request{Purpose: "summary", Module: "news", SourceLocale: summary.locale, TargetLocale: summary.locale, Fields: map[string]string{"title": summary.title, "body": summary.body}}, "120",
		})
	}
	cases = append(cases, struct {
		ID       string
		Request  Request
		Required string
	}{"japanese-title-rule", Request{Module: "news", SourceLocale: "zh-Hant", TargetLocale: "ja", Fields: map[string]string{"title": "432次綠野仙蹤福音餐會 - 春日音樂夜", "body": "第432次福音餐會將舉辦音樂與生命故事分享。", "imageAlt": "活動海報"}}, "432"})
	for _, module := range []string{"history", "videos", "campaigns", "campaign-schedules"} {
		fields := map[string]string{"title": "一起分享信心與盼望"}
		if module == "history" {
			fields["body"] = "我們一同回顧教會的成長歷程，並感謝每一位參與服事的同工。"
		}
		if module == "campaigns" || module == "campaign-schedules" {
			fields = map[string]string{"subject": "一起分享信心與盼望", "body": "聚會於2026年11月8日上午9點開始，歡迎參加。https://www.alive.org.tw/"}
		}
		cases = append(cases, struct {
			ID       string
			Request  Request
			Required string
		}{module + "-en", Request{Module: module, SourceLocale: "zh-Hant", TargetLocale: "en", Fields: fields}, ""})
	}
	for _, tc := range cases {
		job := airesponses.OperationID("translation-eval", runID, revision, tc.ID)
		ctx := airesponses.WithReviewPass(airesponses.WithReviewJob(context.Background(), job), 0)
		started := time.Now()
		result, requestErr := provider.Generate(ctx, tc.Request)
		duration := time.Since(started)
		if requestErr != nil || result.Revision != revision {
			t.Fatalf("%s: evaluation failed or revision mismatch", tc.ID)
		}
		result, valid := validateEvaluation(tc.Request, result, revision)
		if tc.Required != "" && !strings.Contains(joinEvaluationFields(result.Fields), tc.Required) {
			valid = false
		}
		row := map[string]any{"jobId": job, "runId": runID, "revision": revision, "case": tc.ID, "protocolAndBoundedChecksPassed": valid, "durationMs": duration.Milliseconds(), "result": result}
		if json.NewEncoder(file).Encode(row) != nil || file.Sync() != nil {
			t.Fatal("evaluation output failed")
		}
		if !valid {
			t.Fatalf("%s: protocol/bounded check failed", tc.ID)
		}
		time.Sleep(3 * time.Second)
	}
}

func checkCMSEvaluationResult(request Request, result Result) (Result, bool) {
	checked, err := applyTitleRule(request, request.Fields, result)
	if err != nil {
		return result, false
	}
	if request.Purpose == "summary" {
		return checked, validSummary(checked.Fields)
	}
	return checked, validResult(request.Module, request.Fields, checked.Fields)
}

func TestCMSEvaluationChecksApplicationTitleRules(t *testing.T) {
	request := Request{Module: "news", SourceLocale: "zh-Hant", TargetLocale: "ja", Fields: map[string]string{"title": "432次綠野仙蹤福音餐會 - 春日音樂夜"}}
	result := Result{Fields: map[string]string{"title": "第432回"}, TitleRule: &TitleRuleResult{Kind: "gospel_dinner", Sequence: "432"}}
	if _, valid := checkCMSEvaluationResult(request, result); valid {
		t.Fatal("evaluation accepted a title that the application would reject")
	}
	result.TitleRule.SourceEventName, result.TitleRule.LocalizedEventName = "春日音樂夜", "春の音楽の夕べ"
	if _, valid := checkCMSEvaluationResult(request, result); !valid {
		t.Fatal("valid title rule rejected")
	}
}

func joinEvaluationFields(fields map[string]string) string {
	var out strings.Builder
	for _, text := range fields {
		out.WriteString(text)
	}
	return out.String()
}
