package staffassistant

import (
	"context"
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

func consoleCandidates(codes []string) ([]string, []string, error) {
	if len(codes) == 0 || len(codes) > 12 {
		return nil, nil, ErrInvalid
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
	const rules = "將受控的後台詞彙對應到一項工作。guide 為操作或排錯，total 為清單總數，drafts 為草稿數，delivery 為最近更新通知的投遞統計，today 為今日使用的預約數，attention 為預約待辦數，vehicle 和 venue 為車輛和場地各自的待辦數。不確定或範圍不符時選 unknown。"
	key, err := s.pick(ctx, actor, codes, "console_task", rules, consoleCandidates)
	if err != nil {
		return ConsoleSuggestion{}, err
	}
	return ConsoleSuggestion{1, key}, nil
}
