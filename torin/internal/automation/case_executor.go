package automation

import (
	"context"
	"errors"
	"time"

	"github.com/torin/torin/internal/policy"
	"github.com/torin/torin/internal/storage"
)

// ErrAlreadyHandled signals that a Decision's CaseRef was already
// persisted by a prior (re)delivery. The Engine treats this as a
// successful no-op rather than a failure (ADR-005: exactly-once effect).
var ErrAlreadyHandled = errors.New("automation: decision already handled")

// ModerationStore is the persistence port CaseExecutor needs.
// internal/postgres.ModerationRepo satisfies it.
type ModerationStore interface {
	CreateCaseWithStrike(ctx context.Context, c storage.Case, s *storage.Strike) (created bool, err error)
}

// CaseExecutor persists a Decision as a moderation case (and, for
// strike-worthy actions, a strike) before any external side effect runs.
// It must execute first among Executors so that Discord-side enforcement
// only happens after the authoritative record exists (persist-then-act,
// per database.md §7 transaction ordering).
type CaseExecutor struct{ Store ModerationStore }

// strikeActions are actions that count toward escalation.
var strikeActions = map[storage.ModerationAction]bool{
	storage.ActionTimeout: true,
	storage.ActionKick:    true,
	storage.ActionBan:     true,
}

// Execute implements Executor.
func (e CaseExecutor) Execute(ctx context.Context, d policy.Decision) error {
	now := time.Now().UTC()

	c := storage.Case{
		CaseRef:  d.CaseRef,
		GuildID:  d.GuildID,
		UserID:   d.UserID,
		Action:   d.Action,
		Reason:   d.Reason,
		Severity: d.Severity,
		Source:   d.Source,
	}
	if d.Duration > 0 {
		expires := now.Add(d.Duration)
		c.ExpiresAt = &expires
	}

	var strike *storage.Strike
	if strikeActions[d.Action] {
		window := d.StrikeWindow
		if window <= 0 {
			window = 7 * 24 * time.Hour
		}
		strike = &storage.Strike{
			CaseRef:       d.CaseRef,
			GuildID:       d.GuildID,
			UserID:        d.UserID,
			ViolationType: d.ViolationType,
			Severity:      d.Severity,
			ExpiresAt:     now.Add(window),
		}
	}

	created, err := e.Store.CreateCaseWithStrike(ctx, c, strike)
	if err != nil {
		return err
	}
	if !created {
		return ErrAlreadyHandled
	}
	return nil
}
