package staffassistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/airesponses"
)

var ErrLimit = errors.New("assistant limit reached")

// The browser and CMS independently restrict the vocabulary. No free text,
// identity, permission list, activity, business data or prior turns enter the prompt.
var vocabulary = map[string]string{
	"who": "誰", "count": "幾人", "balance": "還欠多少", "fee": "報名費", "pay": "繳費", "paid": "已繳清", "partial": "部分繳費",
	"not": "還沒", "already": "已經", "register": "報名", "passport": "護照", "missing": "待補",
	"out": "去程", "back": "回程", "shuttle": "接駁", "how": "怎麼辦", "checkin": "報到", "late": "逾期", "review": "審核", "capacity": "額滿",
}

var suggestions = map[string]Intent{
	"outstanding":      {1, "summary", "outstanding", "event"},
	"settled":          {1, "summary", "settled", "event"},
	"not_registered":   {1, "summary", "not_registered", "event"},
	"passport_pending": {1, "summary", "passport_pending", "event"},
	"shuttle_out":      {1, "summary", "shuttle_out", "event"},
	"shuttle_back":     {1, "summary", "shuttle_back", "event"},
	"direction":        {1, "clarify", "direction", "none"},
	"check_in":         {1, "guide", "check_in", "event"},
	"review":           {1, "guide", "review", "event"},
}

type SuggestionService struct {
	Client  *airesponses.Client
	Reserve func(context.Context, string) error
	Audit   func(Event)
}

func candidates(codes []string) ([]string, []string, error) {
	if len(codes) == 0 || len(codes) > 16 {
		return nil, nil, ErrInvalid
	}
	var words []string
	seen := map[string]bool{}
	for _, code := range codes {
		word, ok := vocabulary[code]
		if !ok {
			return nil, nil, ErrInvalid
		}
		words = append(words, word)
		seen[code] = true
	}
	var keys []string
	if seen["shuttle"] {
		switch {
		case seen["out"] == seen["back"]:
			keys = append(keys, "direction")
		case seen["out"]:
			keys = append(keys, "shuttle_out")
		default:
			keys = append(keys, "shuttle_back")
		}
	}
	if seen["fee"] || seen["pay"] || seen["paid"] || seen["partial"] || seen["balance"] {
		switch {
		case seen["partial"] || seen["balance"] || seen["not"]:
			keys = append(keys, "outstanding")
		case seen["paid"] || seen["already"]:
			keys = append(keys, "settled")
		default:
			keys = append(keys, "settled", "outstanding")
		}
	} else if seen["register"] && seen["not"] {
		keys = append(keys, "not_registered")
	}
	if seen["passport"] && seen["missing"] {
		keys = append(keys, "passport_pending")
	}
	if seen["checkin"] {
		keys = append(keys, "check_in")
	}
	if seen["review"] || seen["late"] || seen["capacity"] {
		keys = append(keys, "review")
	}
	// Only the two payment states are alternatives within the same task.
	// Reject mixed groups before reserving budget or contacting a provider.
	if len(keys) != 1 && !(len(keys) == 2 && keys[0] == "settled" && keys[1] == "outstanding") {
		return nil, nil, ErrInvalid
	}
	return words, keys, nil
}

func (s *SuggestionService) Suggest(ctx context.Context, actor string, codes []string) (Intent, error) {
	const rules = "Select one registration task from approved terms. 未繳、部分繳費或尚欠是 outstanding，已繳清是 settled，未報名是 not_registered，護照待補是 passport_pending，去程是 shuttle_out，回程是 shuttle_back，方向不明是 direction，報到是 check_in，審核、逾期或額滿是 review。混合、矛盾或不確定請選 unknown。"
	key, err := s.pick(ctx, actor, codes, "registration_task", rules, candidates)
	if err != nil {
		return Intent{}, err
	}
	return registrationIntent(key)
}

func registrationIntent(key string) (Intent, error) {
	if i, ok := suggestions[key]; ok && i.valid() {
		return i, nil
	}
	return Intent{}, ErrInvalid
}

func (s *SuggestionService) pick(ctx context.Context, actor string, codes []string, schemaName, rules string, selectKeys func([]string) ([]string, []string, error)) (key string, err error) {
	if s == nil || s.Client == nil || s.Reserve == nil || s.Audit == nil {
		return "", ErrUnavailable
	}
	if actor == "" {
		return "", ErrForbidden
	}
	start := time.Now()
	defer func() {
		outcome := "ok"
		switch err {
		case nil:
		case ErrInvalid:
			outcome = "unsupported"
		case ErrLimit:
			outcome = "limited"
		default:
			outcome = "unavailable"
		}
		s.Audit(Event{schemaName, outcome, time.Since(start)})
	}()
	words, keys, err := selectKeys(codes)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	if err = s.Reserve(ctx, actor); err != nil {
		if errors.Is(err, ErrLimit) {
			return "", ErrLimit
		}
		return "", ErrUnavailable
	}
	keys = append(keys, "unknown")
	schema := map[string]any{"type": "object", "additionalProperties": false, "required": []string{"key"}, "properties": map[string]any{"key": map[string]any{"type": "string", "enum": keys}}}
	body, _ := json.Marshal(map[string]any{
		"model": s.Client.Deployment(), "store": false, "background": false, "max_output_tokens": 256,
		"instructions": rules,
		"input":        strings.Join(words, " "),
		"text":         map[string]any{"format": map[string]any{"type": "json_schema", "name": schemaName, "strict": true, "schema": schema}},
	})
	result, err := s.Client.Do(ctx, body, 32<<10)
	if err != nil || result.Status != 200 {
		return "", ErrUnavailable
	}
	return parseKey(result.Body, keys)
}

func parseKey(raw []byte, allowed []string) (string, error) {
	var r struct {
		Status     string
		Error      any
		Incomplete any `json:"incomplete_details"`
		Output     []struct {
			Type, Status string
			Content      []struct{ Type, Text string }
		}
		ContentFilters []struct{ Blocked bool } `json:"content_filters"`
	}
	if json.Unmarshal(raw, &r) != nil || r.Status != "completed" || r.Error != nil || r.Incomplete != nil {
		return "", ErrUnavailable
	}
	for _, f := range r.ContentFilters {
		if f.Blocked {
			return "", ErrUnavailable
		}
	}
	var text string
	for _, item := range r.Output {
		if item.Type == "reasoning" && len(item.Content) == 0 {
			continue
		}
		if item.Type != "message" || item.Status != "completed" || len(item.Content) != 1 || item.Content[0].Type != "output_text" || text != "" || item.Content[0].Text == "" {
			return "", ErrUnavailable
		}
		text = item.Content[0].Text
	}
	var compact bytes.Buffer
	if json.Compact(&compact, []byte(text)) != nil {
		return "", ErrInvalid
	}
	for _, key := range allowed {
		if compact.String() == `{"key":"`+key+`"}` && key != "unknown" {
			return key, nil
		}
	}
	return "", ErrInvalid
}
