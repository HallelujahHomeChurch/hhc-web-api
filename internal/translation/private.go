package translation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"

	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/airesponses"
)

const maxResponseBytes = 1 << 20

var (
	ErrProvider        = errors.New("translation provider error")
	ErrTimeout         = errors.New("translation provider timeout")
	ErrContentFiltered = errors.New("translation content filtered")
)

type inferenceClient interface {
	Infer(context.Context, string, airesponses.Input, int64) (airesponses.Inference, error)
}

type PrivateAI struct {
	client, summary inferenceClient
	timeout         time.Duration
}

func NewPrivateAI(getenv func(string) string, timeout time.Duration) (*PrivateAI, error) {
	translation, err := airesponses.New(getenv, "translation")
	if err != nil {
		return nil, err
	}
	summary, err := airesponses.New(getenv, "summary")
	if err != nil {
		return nil, err
	}
	return &PrivateAI{client: translation, summary: summary, timeout: timeout}, nil
}

func NewPrivateEvaluator(getenv func(string) string, timeout time.Duration) (*PrivateAI, error) {
	evaluator, err := airesponses.New(getenv, "translation-eval")
	if err != nil {
		return nil, err
	}
	return &PrivateAI{client: evaluator, summary: evaluator, timeout: timeout}, nil
}

func (c *PrivateAI) Generate(ctx context.Context, request Request) (Result, error) {
	client := c.client
	switch request.Purpose {
	case "", "translation":
	case "summary":
		client = c.summary
	default:
		return Result{}, ErrProvider
	}
	id := airesponses.RequestID(ctx, request.Purpose, request.Module, request.SourceLocale, request.TargetLocale, PromptVersion)
	if id == "" || client == nil {
		return Result{}, ErrProvider
	}
	result := Result{RequestID: id}
	input, err := requestInput(request)
	if err != nil {
		return result, ErrProvider
	}
	child, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	response, err := client.Infer(child, id, input, maxResponseBytes)
	if len(response.Receipts) > 0 {
		r := response.Receipts[len(response.Receipts)-1]
		result.Provider, result.Deployment, result.Revision, result.AttemptID, result.Usage = r.Provider, r.Model, r.Revision, r.AttemptID, r.Usage
	}
	if child.Err() != nil {
		return result, ErrTimeout
	}
	if errors.Is(err, airesponses.ErrLimited) {
		return result, ErrRateLimited
	}
	if err != nil || len(response.Receipts) == 0 {
		return result, ErrProvider
	}
	parsed, err := decodeResult(response.Output, request)
	if err != nil {
		return result, ErrProvider
	}
	result.Fields, result.TitleRule = parsed.Fields, parsed.TitleRule
	return result, nil
}

func requestInput(request Request) (airesponses.Input, error) {
	keys := make([]string, 0, len(request.Fields))
	properties := make(map[string]any, len(request.Fields)+1)
	for key := range request.Fields {
		keys = append(keys, key)
		properties[key] = map[string]any{"type": "string"}
	}
	sort.Strings(keys)
	if request.Purpose == "summary" {
		keys = []string{"summary"}
		properties = map[string]any{"summary": map[string]any{"type": "string"}}
	}
	if usesJapaneseNewsTitleRule(request) {
		keys = append(keys, "titleRule")
		properties["titleRule"] = japaneseNewsTitleRuleSchema()
	}
	source, err := json.Marshal(struct {
		Module       string            `json:"module"`
		SourceLocale string            `json:"sourceLocale"`
		TargetLocale string            `json:"targetLocale"`
		Fields       map[string]string `json:"fields"`
	}{request.Module, request.SourceLocale, request.TargetLocale, request.Fields})
	if err != nil {
		return airesponses.Input{}, err
	}
	schema, err := json.Marshal(map[string]any{"type": "object", "required": keys, "properties": properties, "additionalProperties": false})
	if err != nil {
		return airesponses.Input{}, err
	}
	instructions := translationInstructions(request.Module, request.TargetLocale)
	if request.Purpose == "summary" {
		instructions = summaryInstructions
	}
	return airesponses.Input{Text: "SOURCE DATA:\n" + string(source), Instructions: instructions, ResponseSchema: &airesponses.Schema{Name: "cms_translation", Schema: schema}}, nil
}

func japaneseNewsTitleRuleSchema() map[string]any {
	properties := map[string]any{
		"kind":               map[string]any{"type": "string", "enum": []string{"none", "gospel_dinner"}},
		"sequence":           map[string]any{"type": "string"},
		"sourceQualifier":    map[string]any{"type": "string"},
		"localizedQualifier": map[string]any{"type": "string"},
		"sourceEventName":    map[string]any{"type": "string"},
		"localizedEventName": map[string]any{"type": "string"},
	}
	return map[string]any{
		"type":                 "object",
		"properties":           properties,
		"required":             []string{"kind", "sequence", "sourceQualifier", "localizedQualifier", "sourceEventName", "localizedEventName"},
		"additionalProperties": false,
	}
}

func decodeResult(output string, request Request) (Result, error) {
	if request.Purpose == "summary" {
		decoder := json.NewDecoder(strings.NewReader(output))
		open, err := decoder.Token()
		if !utf8.ValidString(output) || err != nil || open != json.Delim('{') {
			return Result{}, ErrProvider
		}
		key, err := decoder.Token()
		if err != nil || key != "summary" {
			return Result{}, ErrProvider
		}
		var value string
		if decoder.Decode(&value) != nil {
			return Result{}, ErrProvider
		}
		close, err := decoder.Token()
		if err != nil || close != json.Delim('}') {
			return Result{}, ErrProvider
		}
		if _, err = decoder.Token(); err != io.EOF {
			return Result{}, ErrProvider
		}
		fields := map[string]string{"summary": value}
		if !validSummary(fields) {
			return Result{}, ErrProvider
		}
		return Result{Fields: fields}, nil
	}
	var raw map[string]json.RawMessage
	wantsTitleRule := usesJapaneseNewsTitleRule(request)
	wantLength := len(request.Fields)
	if wantsTitleRule {
		wantLength++
	}
	if err := json.Unmarshal([]byte(output), &raw); err != nil || len(raw) != wantLength {
		return Result{}, ErrProvider
	}
	result := Result{Fields: make(map[string]string, len(request.Fields))}
	for key := range request.Fields {
		value, ok := raw[key]
		if !ok {
			return Result{}, ErrProvider
		}
		var text string
		if err := json.Unmarshal(value, &text); err != nil {
			return Result{}, ErrProvider
		}
		result.Fields[key] = text
	}
	if wantsTitleRule {
		value, ok := raw["titleRule"]
		if !ok {
			return Result{}, ErrProvider
		}
		rule, err := decodeTitleRule(value)
		if err != nil {
			return Result{}, ErrProvider
		}
		result.TitleRule = &rule
	}
	return result, nil
}

func decodeTitleRule(value json.RawMessage) (TitleRuleResult, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(value, &fields); err != nil || len(fields) != 6 {
		return TitleRuleResult{}, ErrProvider
	}
	for _, key := range []string{"kind", "sequence", "sourceQualifier", "localizedQualifier", "sourceEventName", "localizedEventName"} {
		if _, ok := fields[key]; !ok {
			return TitleRuleResult{}, ErrProvider
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(value))
	decoder.DisallowUnknownFields()
	var rule TitleRuleResult
	if err := decoder.Decode(&rule); err != nil {
		return TitleRuleResult{}, ErrProvider
	}
	return rule, nil
}
