package staffassistant

import (
	"context"
	"errors"
	"time"
)

var (
	ErrForbidden   = errors.New("forbidden")
	ErrStale       = errors.New("stale")
	ErrEmpty       = errors.New("empty")
	ErrUnavailable = errors.New("unavailable")
)

// Binding comes from trusted identity and native state, never the intent body.
// Version changes with filters, recipient set, source data or permission changes.
// Generation must change even when disabling and re-enabling the same module.
type Binding struct {
	Actor, Module, Event, Version, Generation string
}

// Access is freshly resolved for each call. Allows must authorize the exact
// action, purpose and scope independently of the client menu.
type Access struct {
	Binding
	Enabled, ModuleEnabled, Archived, Filtered bool
	Selected, Eligible                         int
	Allows                                     func(Intent) bool
}

// Reserve must atomically enforce actor minute/day and shared monthly limits
// across replicas. Missing quota or audit dependencies disable the service.
type Service struct {
	Reserve func(context.Context, string) bool
	Audit   func(Event)
}

type Event struct {
	Action, Outcome string
	Elapsed         time.Duration
}

const Lifetime = 2 * time.Minute

// Proposal is process-local and never accepted from the wire.
type Proposal struct {
	binding Binding
	intent  Intent
	until   time.Time
}

func check(a Access, i Intent) error {
	if !a.Enabled || !a.ModuleEnabled || a.Generation == "" {
		return ErrUnavailable
	}
	if !i.valid() || a.Module != "registration" {
		return ErrInvalid
	}
	if a.Actor == "" || a.Allows == nil || i.Action == "deny" || !a.Allows(i) {
		return ErrForbidden
	}
	if a.Event == "" || a.Version == "" || a.Archived {
		return ErrStale
	}
	if i.Key == "audience" || i.Scope == "current" {
		if !a.Filtered || a.Selected != 1 {
			return ErrStale
		}
		if a.Eligible == 0 {
			return ErrEmpty
		}
		if a.Eligible != 1 {
			return ErrStale
		}
	} else if i.Action == "notice_draft" {
		if a.Filtered {
			return ErrStale
		}
		if a.Eligible <= 0 {
			return ErrEmpty
		}
	}
	return nil
}

// Prepare cannot issue a current-scope draft without a live clarification.
// A clarification is not itself a navigation or submission capability.
func (s Service) Prepare(ctx context.Context, a Access, raw []byte, prior *Proposal) (p *Proposal, err error) {
	start := time.Now()
	if s.Audit == nil || s.Reserve == nil {
		return nil, ErrUnavailable
	}
	i, err := Decode(raw)
	defer func() {
		outcome := "ok"
		if err != nil {
			outcome = err.Error()
		}
		s.Audit(Event{i.Action, outcome, time.Since(start)})
	}()
	if err != nil {
		return nil, err
	}
	if err = check(a, i); err != nil {
		return nil, err
	}
	deadline := start.Add(Lifetime)
	if i.Scope == "current" {
		if prior == nil || prior.intent.Key != "audience" || prior.recheck(a) != nil {
			return nil, ErrStale
		}
		deadline = prior.until
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if ctx.Err() != nil || !s.Reserve(ctx, a.Actor) || ctx.Err() != nil {
		return nil, ErrUnavailable
	}
	if !time.Now().Before(deadline) {
		return nil, ErrStale
	}
	return &Proposal{a.Binding, i, deadline}, nil
}

func (p *Proposal) recheck(a Access) error {
	if p == nil || p.binding != a.Binding || !time.Now().Before(p.until) {
		return ErrStale
	}
	return check(a, p.intent)
}

// Review returns only a validated navigation suggestion. The native service
// still owns preview, recipient snapshots, authorization and submission.
func (p *Proposal) Review(a Access) (Intent, error) {
	if err := p.recheck(a); err != nil {
		return Intent{}, err
	}
	if p.intent.Action == "clarify" {
		return Intent{}, ErrInvalid
	}
	return p.intent, nil
}
