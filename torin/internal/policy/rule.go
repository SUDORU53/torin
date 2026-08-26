package policy

import (
	"context"
	"log/slog"
	"sync"

	"github.com/torin/torin/internal/core"
)

// RuleFunc inspects one event and reports a Violation if it fires. It must
// be pure/fast: no blocking I/O beyond the injected counters it closes
// over (performance.md §1: rule evaluation budget is microseconds).
// A nil Violation with ok=false means the rule did not fire.
type RuleFunc func(ctx context.Context, e core.Event) (v Violation, ok bool, err error)

// RuleEngine routes events to the rules registered for their type and
// collects every Violation that fires. Multiple rules may fire on the same
// event (e.g. caps spam and link spam on one message).
type RuleEngine struct {
	mu    sync.RWMutex
	rules map[core.EventType][]RuleFunc
	log   *slog.Logger
}

// NewRuleEngine builds an empty engine.
func NewRuleEngine(log *slog.Logger) *RuleEngine {
	return &RuleEngine{
		rules: make(map[core.EventType][]RuleFunc),
		log:   log.With(slog.String("component", "rule-engine")),
	}
}

// Register attaches fn to run whenever an event of type t is evaluated.
func (r *RuleEngine) Register(t core.EventType, fn RuleFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rules[t] = append(r.rules[t], fn)
}

// Evaluate runs every rule registered for e.Type and returns all
// violations that fired. Rule errors are logged and skipped rather than
// aborting evaluation of the remaining rules.
func (r *RuleEngine) Evaluate(ctx context.Context, e core.Event) []Violation {
	r.mu.RLock()
	fns := r.rules[e.Type]
	r.mu.RUnlock()
	if len(fns) == 0 {
		return nil
	}

	var out []Violation
	for _, fn := range fns {
		v, ok, err := fn(ctx, e)
		if err != nil {
			r.log.Warn("rule evaluation failed",
				slog.String("event_type", string(e.Type)), slog.String("error", err.Error()))
			continue
		}
		if ok {
			out = append(out, v)
		}
	}
	return out
}
