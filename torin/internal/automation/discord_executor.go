package automation

import (
	"context"
	"fmt"
	"time"

	"github.com/torin/torin/internal/policy"
	"github.com/torin/torin/internal/storage"
)

// DiscordEnforcer is the subset of Discord REST actions the Automation
// Engine needs. internal/discord.Enforcer implements it; defining the
// interface here (consumer side) keeps automation decoupled from the
// Discord SDK (architecture.md §3).
type DiscordEnforcer interface {
	Timeout(ctx context.Context, guildID, userID int64, until time.Time, reason string) error
	Kick(ctx context.Context, guildID, userID int64, reason string) error
	Ban(ctx context.Context, guildID, userID int64, reason string) error
	Unban(ctx context.Context, guildID, userID int64, reason string) error
}

// DiscordExecutor applies a Decision's enforcement action against Discord.
// It must run after CaseExecutor so a persisted record always precedes the
// externally visible action.
type DiscordExecutor struct{ Enforcer DiscordEnforcer }

// Execute implements Executor.
func (e DiscordExecutor) Execute(ctx context.Context, d policy.Decision) error {
	switch d.Action {
	case storage.ActionWarn, storage.ActionPurge:
		// No direct Discord side effect here: warn is audit-only, purge's
		// bulk-delete semantics land with the Moderation control surface
		// (message-targeted, not user-targeted like the other actions).
		return nil
	case storage.ActionTimeout:
		return e.Enforcer.Timeout(ctx, d.GuildID, d.UserID, time.Now().UTC().Add(d.Duration), d.Reason)
	case storage.ActionKick:
		return e.Enforcer.Kick(ctx, d.GuildID, d.UserID, d.Reason)
	case storage.ActionBan:
		return e.Enforcer.Ban(ctx, d.GuildID, d.UserID, d.Reason)
	case storage.ActionUnban:
		return e.Enforcer.Unban(ctx, d.GuildID, d.UserID, d.Reason)
	default:
		return fmt.Errorf("discord executor: unsupported action %q", d.Action)
	}
}
