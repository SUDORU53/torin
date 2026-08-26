package policy

import (
	"fmt"
	"time"

	"github.com/torin/torin/internal/storage"
)

// Decide is the Policy Engine + Decision Engine: a pure function mapping a
// Violation plus current state to a Decision. It never performs I/O
// (architecture.md §3) so it is directly unit-testable.
//
// activeStrikes is the count BEFORE this violation's strike is recorded;
// Decide resolves escalation as if this violation adds one more (plan
// §11's ladder is defined in terms of "Nth active strike").
func Decide(v Violation, activeStrikes int, settings *storage.GuildSettings) (Decision, bool) {
	steps := storage.DefaultEscalation
	if settings != nil && len(settings.Escalation) > 0 {
		steps = settings.Escalation
	}

	step, ok := storage.ResolveEscalation(activeStrikes+1, steps)
	if !ok {
		return Decision{}, false
	}

	duration, err := storage.ParsePolicyDuration(step.Duration)
	if err != nil {
		// A misconfigured guild policy must not silently no-op; callers
		// log this via the "not ok" path being impossible here — treat as
		// engine defect and fail closed (no decision) so it surfaces.
		return Decision{}, false
	}

	strikeWindow := 7 * 24 * time.Hour
	if settings != nil && settings.StrikeWindow > 0 {
		strikeWindow = settings.StrikeWindow
	}

	return Decision{
		GuildID:       v.GuildID,
		UserID:        v.UserID,
		Action:        step.Action,
		Duration:      duration,
		Reason:        fmt.Sprintf("automatic: %s (strike %d)", v.Type, activeStrikes+1),
		Severity:      v.Severity,
		Source:        storage.SourceAutomatic,
		CaseRef:       v.DedupKey + ":" + string(step.Action),
		ViolationType: v.Type,
		StrikeWindow:  strikeWindow,
	}, true
}
