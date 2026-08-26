// Package policy implements the Rule Engine, Policy Engine and Decision
// Engine (architecture.md pipeline: Event → Rule → Policy → Decision).
// Everything here is pure logic: no Discord API calls, no direct database
// writes. Rules only detect facts; policies only decide what should
// happen; execution belongs to internal/automation.
package policy

import (
	"time"

	"github.com/torin/torin/internal/storage"
)

// Violation is a detected rule breach, produced by the Rule Engine.
type Violation struct {
	GuildID  int64
	UserID   int64
	Type     string // e.g. "message_frequency"
	Severity int    // 0-10, mirrors moderation_cases.severity
	DedupKey string // stable per underlying event+rule (ADR-005)
}

// Decision is what the Policy Engine decided should happen for a
// Violation, ready for the Automation Engine to execute.
type Decision struct {
	GuildID       int64
	UserID        int64
	Action        storage.ModerationAction
	Duration      time.Duration // enforcement duration (0 = permanent/N/A)
	Reason        string
	Severity      int
	Source        storage.ModerationSource
	CaseRef       string        // idempotency key (database.md §5)
	ViolationType string        // propagated to strikes.violation_type
	StrikeWindow  time.Duration // guild's active-strike memory window
}
