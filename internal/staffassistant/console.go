package staffassistant

import (
	"context"
	"slices"
)

// Console suggestions have a distinct contract. The task is never a URL,
// query argument or permission and must be confirmed in the authorized host.
type ConsoleSuggestion struct {
	Version int    `json:"version"`
	Task    string `json:"task"`
}

var topics = map[string]string{
	"overview":      "總覽與帳號選單",
	"pages":         "網站設定與沿革",
	"legal":         "條款與隱私權",
	"news":          "消息與聲明",
	"bulletins":     "週報與PDF",
	"paper_trace":   "週報浮水印調查",
	"recordings":    "會員影音",
	"analytics":     "影音分析",
	"video_trace":   "影片浮水印調查",
	"live":          "直播控制室",
	"notifications": "通知與投遞",
	"schedules":     "通知排程",
	"users":         "使用者帳號",
	"correction":    "信箱更正",
	"roles":         "角色與權限",
	"principals":    "服務身分",
	"audit":         "稽核紀錄",
	"members":       "會籍",
	"units":         "組織單位",
	"meetings":      "聚會",
	"resources":     "場地與車輛",
	"bookings":      "預約管理",
	"rosters":       "值班表",
	"files":         "LINE 檔案",
	"groups":        "LINE 群組",
	"donations":     "奉獻沙盒",
}
var cues = map[string]string{
	"how":       "怎麼操作",
	"find":      "在哪裡",
	"count":     "多少",
	"draft":     "草稿",
	"delivery":  "投遞情形",
	"today":     "今日",
	"attention": "待處理",
	"problem":   "遇到問題",
	"publish":   "發布",
	"translate": "翻譯",
	"upload":    "上傳",
	"setup":     "設定",
	"review":    "審核",
	"send":      "發送",
	"archive":   "封存",
	"edit":      "編輯",
	"vehicle":   "車輛",
	"venue":     "場地",
}
var reads = map[string][]string{
	"news":          {"total", "drafts"},
	"bulletins":     {"total", "drafts"},
	"recordings":    {"total"},
	"notifications": {"total", "delivery"},
	"users":         {"total"},
	"roles":         {"total"},
	"meetings":      {"total"},
	"resources":     {"total"},
	"bookings":      {"today", "attention", "vehicle", "venue"},
}

// Operation selection is opt-in. Ordinary v1 requests can never receive
// operation suggestions. The model cannot supply arguments or execute them.
var verbs = map[string]string{
	"op_create":   "新增",
	"op_update":   "修改",
	"op_publish":  "發布",
	"op_withdraw": "下架",

	"op_approve": "核准",
	"op_reject":  "拒絕",
	"op_enable":  "啟用",
	"op_disable": "停用",

	"op_retry":     "重試",
	"op_inspect":   "查看",
	"op_translate": "翻譯",
}

var operationKinds = map[string][]string{
	"overview":      {"op_inspect"},
	"pages":         {"op_publish", "op_withdraw"},
	"legal":         {"op_inspect"},
	"news":          {"op_create", "op_update", "op_publish", "op_withdraw", "op_translate"},
	"bulletins":     {"op_inspect", "op_retry", "op_update"},
	"paper_trace":   {"op_inspect"},
	"recordings":    {"op_update", "op_publish", "op_withdraw"},
	"analytics":     {"op_inspect"},
	"video_trace":   {"op_inspect"},
	"live":          {"op_create"},
	"notifications": {"op_create"},
	"schedules":     {"op_inspect"},
	"users":         {"op_disable", "op_enable"},
	"correction":    {"op_inspect"},
	"roles":         {"op_create"},
	"principals":    {"op_inspect"},
	"audit":         {"op_inspect"},
	"members":       {"op_approve", "op_reject"},
	"units":         {"op_update"},
	"meetings":      {"op_enable", "op_disable"},
	"resources":     {"op_update"},
	"bookings":      {"op_approve", "op_reject"},
	"rosters":       {"op_update"},
	"files":         {"op_retry"},
	"groups":        {"op_disable"},
	"donations":     {"op_inspect"},
}

func operationCandidates(codes []string) ([]string, []string, error) {
	if len(codes) < 3 || len(codes) > 5 || topics[codes[1]] == "" {
		return nil, nil, ErrInvalid
	}
	topic, verb := codes[1], codes[2]
	// A draft request with no explicit verb can only suggest creating or
	// editing a draft. Neither publication nor withdrawal is a candidate.
	if topic == "news" && verb == "draft" && len(codes) == 4 && (codes[3] == "setup" || codes[3] == "edit") {
		return []string{topics[topic], cues[verb], cues[codes[3]]}, []string{"news.op_create", "news.op_update"}, nil
	}
	if !slices.Contains(operationKinds[topic], verb) {
		return nil, nil, ErrInvalid
	}
	words := []string{topics[topic], verbs[verb]}
	seen := map[string]bool{}
	for _, code := range codes[3:] {
		if seen[code] {
			return nil, nil, ErrInvalid
		}
		switch code {
		case "draft":
			if verb != "op_create" && verb != "op_update" && verb != "op_translate" {
				return nil, nil, ErrInvalid
			}
		case "review":
			if topic != "members" && topic != "bookings" {
				return nil, nil, ErrInvalid
			}
		case "vehicle", "venue":
			if topic != "bookings" || seen["venue"] || seen["vehicle"] {
				return nil, nil, ErrInvalid
			}
		default:
			return nil, nil, ErrInvalid
		}
		seen[code] = true
		words = append(words, cues[code])
	}
	return words, []string{topic + "." + verb}, nil
}

func consoleCandidates(codes []string) ([]string, []string, error) {
	if len(codes) == 0 || len(codes) > 12 {
		return nil, nil, ErrInvalid
	}
	if codes[0] == "agent" {
		return operationCandidates(codes)
	}
	seen := map[string]bool{}
	var words, keys []string
	for _, code := range codes {
		if seen[code] {
			return nil, nil, ErrInvalid
		}
		seen[code] = true
		if label, ok := topics[code]; ok {
			if keys != nil {
				return nil, nil, ErrInvalid
			}
			keys = []string{code + ".guide"}
			for _, op := range reads[code] {
				keys = append(keys, code+"."+op)
			}
			words = append(words, label)
		} else if cue, ok := cues[code]; ok {
			words = append(words, cue)
		} else {
			return nil, nil, ErrInvalid
		}
	}
	if len(keys) == 0 {
		return nil, nil, ErrInvalid
	}
	return words, keys, nil
}

func (s *SuggestionService) SuggestConsole(ctx context.Context, actor string, codes []string) (ConsoleSuggestion, error) {
	const rules = "將受控的後台詞彙對應到一項工作。guide 為操作或排錯，total 為清單總數，drafts 為草稿數，delivery 為最近更新通知的投遞統計，today 為今日使用的預約數，attention 為預約待辦數，vehicle 和 venue 為車輛和場地各自的待辦數。op_ 開頭的用途只建議同工核對動作，沒有執行權。若意圖矛盾、不確定或範圍不符時選 unknown。"
	key, err := s.pick(ctx, actor, codes, "console_task", rules, consoleCandidates)
	if err != nil {
		return ConsoleSuggestion{}, err
	}
	return ConsoleSuggestion{1, key}, nil
}
