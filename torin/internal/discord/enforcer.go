package discord

import (
	"context"
	"strconv"
	"time"
)

// Enforcer adapts a Session to automation.DiscordEnforcer. It is the only
// place business logic's enforcement calls turn into real Discord REST
// requests (architecture.md §3: transport implements the port the
// consumer defines).
type Enforcer struct{ s *Session }

// NewEnforcer wraps an open Session for use as an automation.DiscordEnforcer.
func NewEnforcer(s *Session) *Enforcer { return &Enforcer{s: s} }

// Timeout applies a Discord timeout (communication disabled) until until.
func (e *Enforcer) Timeout(_ context.Context, guildID, userID int64, until time.Time, _ string) error {
	return e.s.dg.GuildMemberTimeout(i64(guildID), i64(userID), &until)
}

// Kick removes the member from the guild with an audit-log reason.
func (e *Enforcer) Kick(_ context.Context, guildID, userID int64, reason string) error {
	return e.s.dg.GuildMemberDeleteWithReason(i64(guildID), i64(userID), reason)
}

// Ban bans the member, deleting no prior message history (days=0) since
// TORIN's own purge action handles bulk cleanup deliberately.
func (e *Enforcer) Ban(_ context.Context, guildID, userID int64, reason string) error {
	return e.s.dg.GuildBanCreateWithReason(i64(guildID), i64(userID), reason, 0)
}

// Unban lifts a ban.
func (e *Enforcer) Unban(_ context.Context, guildID, userID int64, _ string) error {
	return e.s.dg.GuildBanDelete(i64(guildID), i64(userID))
}

func i64(v int64) string { return strconv.FormatInt(v, 10) }
