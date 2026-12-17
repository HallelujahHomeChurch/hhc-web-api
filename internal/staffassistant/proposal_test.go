package staffassistant

import (
	"context"
	"testing"
	"time"
)

func granted() Access {
	return Access{Binding: Binding{"staff", "registration", "event", "v1", "enabled1"}, Enabled: true, ModuleEnabled: true, Filtered: true, Selected: 1, Eligible: 1, Allows: func(Intent) bool { return true }}
}

var audience = []byte(`{"v":1,"action":"clarify","key":"audience","scope":"none"}`)
var current = []byte(`{"v":1,"action":"notice_draft","key":"outstanding","scope":"current"}`)

func TestProposal(t *testing.T) {
	ctx := t.Context()
	a := granted()
	s := Service{func(context.Context, string) bool { return true }, func(Event) {}}
	if p, e := s.Prepare(ctx, a, current, nil); e != ErrStale || p != nil {
		t.Fatal("unconfirmed scope")
	}
	c, e := s.Prepare(ctx, a, audience, nil)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = c.Review(a); e != ErrInvalid {
		t.Fatal("clarification is not actionable")
	}
	p, e := s.Prepare(ctx, a, current, c)
	if e != nil || p.until != c.until {
		t.Fatal("missing or extended proposal")
	}
	if i, e := p.Review(a); e != nil || i.Scope != "current" {
		t.Fatal("current selection")
	}
	for name, change := range map[string]func(*Access){
		"actor":      func(v *Access) { v.Actor = "other" },
		"module":     func(v *Access) { v.Module = "other" },
		"event":      func(v *Access) { v.Event = "other" },
		"audience":   func(v *Access) { v.Version = "new" },
		"disabled":   func(v *Access) { v.Enabled = false },
		"module off": func(v *Access) { v.ModuleEnabled = false },
		"reenabled":  func(v *Access) { v.Generation = "enabled2" },
		"revoked":    func(v *Access) { v.Allows = func(Intent) bool { return false } },
		"archive":    func(v *Access) { v.Archived = true },
		"unfiltered": func(v *Access) { v.Filtered = false },
		"too many":   func(v *Access) { v.Selected = 2 },
		"paid":       func(v *Access) { v.Eligible = 0 },
	} {
		b := a
		change(&b)
		if i, e := p.Review(b); e == nil || i != (Intent{}) {
			t.Error(name)
		}
		if next, e := s.Prepare(ctx, b, current, c); e == nil || next != nil {
			t.Error(name)
		}
	}
	p.until = time.Now()
	if _, e := p.Review(a); e != ErrStale {
		t.Fatal("expired")
	}
}

func TestDeniedAndQuota(t *testing.T) {
	a := granted()
	if _, err := (Service{}).Prepare(t.Context(), a, audience, nil); err != ErrUnavailable {
		t.Fatal("missing dependencies")
	}
	used := 0
	var audit []Event
	s := Service{func(context.Context, string) bool { used++; return used <= 1 }, func(e Event) { audit = append(audit, e) }}
	for _, tc := range []struct {
		body []byte
		want error
	}{
		{[]byte("private input"), ErrInvalid},
		{[]byte(`{"v":1,"action":"deny","key":"sensitive","scope":"none"}`), ErrForbidden},
		{[]byte(`{"v":1,"action":"notice_draft","key":"not_registered","scope":"event"}`), ErrStale},
		{audience, nil}, {audience, ErrUnavailable},
	} {
		if _, err := s.Prepare(t.Context(), a, tc.body, nil); err != tc.want {
			t.Fatal(err)
		}
	}
	if len(audit) != 5 || audit[0].Action != "" || audit[0].Outcome != "unsupported" || used != 2 {
		t.Fatal("audit or quota")
	}
}
