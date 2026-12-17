package staffassistant

import (
	"encoding/json"
	"testing"
)

func TestV1(t *testing.T) {
	for _, i := range []Intent{
		{1, "summary", "outstanding", "event"}, {1, "summary", "settled", "event"},
		{1, "summary", "not_registered", "event"}, {1, "summary", "passport_pending", "event"},
		{1, "summary", "shuttle_out", "event"}, {1, "summary", "shuttle_back", "event"},
		{1, "clarify", "direction", "none"}, {1, "notice_draft", "not_registered", "event"},
		{1, "clarify", "audience", "none"}, {1, "notice_draft", "outstanding", "current"},
		{1, "deny", "sensitive", "none"}, {1, "deny", "mutation", "none"},
		{1, "copy_proposal", "annual", "event"}, {1, "guide", "check_in", "event"},
		{1, "guide", "review", "event"},
	} {
		raw, _ := json.Marshal(i)
		if got, err := Decode(raw); err != nil || got != i {
			t.Errorf("intent %v: %v", i, err)
		}
	}
}

func TestReject(t *testing.T) {
	for _, s := range []string{
		`{"v":1,"action":"summary","key":"settled","scope":"event","url":"/"}`,
		`{"v":1,"action":"summary","key":"settled","scope":"current"}`,
		`{"v":1,"action":"send","key":"settled","scope":"event"}`,
		`{"v":2,"action":"summary","key":"settled","scope":"event"}`,
		`{"v":1,"Action":"summary","key":"settled","scope":"event"}`,
		`{"v":1,"action":"send","action":"summary","key":"settled","scope":"event"}`,
		`{"v":1,"action":"summary","key":"settled","scope":"event"}{}`,
		`{}`, `null`,
	} {
		if _, err := Decode([]byte(s)); err == nil {
			t.Error("unexpected acceptance")
		}
	}
}
