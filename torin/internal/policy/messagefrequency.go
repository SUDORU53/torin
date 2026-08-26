package policy

import (
	"context"
	"fmt"
	"time"

	"github.com/torin/torin/internal/core"
)

// Counter is the hot-path primitive message-frequency detection needs.
// internal/valkey.Client.IncrementWindow satisfies this.
type Counter interface {
	IncrementWindow(ctx context.Context, key string, ttl time.Duration) (int64, error)
}

// NewMessageFrequencyRule detects flood: more than threshold messages from
// one user in one guild within window. This is the first concrete
// Anti-Spam rule (plan §13); Phase 7 adds the remaining rule types
// (mentions, links, invites, caps) on top of this same RuleEngine.
func NewMessageFrequencyRule(counter Counter, threshold int64, window time.Duration) RuleFunc {
	return func(ctx context.Context, e core.Event) (Violation, bool, error) {
		payload, ok := e.Payload.(core.MessageCreatePayload)
		if !ok || payload.AuthorBot || e.GuildID == 0 || e.UserID == 0 {
			return Violation{}, false, nil
		}

		key := fmt.Sprintf("spam:freq:%d:%d", e.GuildID, e.UserID)
		n, err := counter.IncrementWindow(ctx, key, window)
		if err != nil {
			return Violation{}, false, fmt.Errorf("message frequency counter: %w", err)
		}
		if n <= threshold {
			return Violation{}, false, nil
		}

		return Violation{
			GuildID:  e.GuildID,
			UserID:   e.UserID,
			Type:     "message_frequency",
			Severity: severityForOverage(n, threshold),
			DedupKey: fmt.Sprintf("violation:message_frequency:%d:%d:%s", e.GuildID, e.UserID, e.ID),
		}, true, nil
	}
}

// severityForOverage scales severity with how far over threshold the count
// is, capped at 10 (moderation_cases.severity range, database.md §3).
func severityForOverage(count, threshold int64) int {
	over := count - threshold
	sev := 3 + int(over)
	if sev > 10 {
		return 10
	}
	return sev
}
