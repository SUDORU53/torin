// Package storage defines domain models and repository ports. Adapters
// live in internal/postgres; business logic depends only on the interfaces
// here, which keeps extraction seams open (ADR-003).
package storage

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/torin/torin/internal/core"
)

// Guild is a Discord guild TORIN operates on.
type Guild struct {
	ID          int64
	Name        string
	MemberCount int32
	JoinedAt    time.Time
	LeftAt      *time.Time
}

// User is the global identity cache entry (not per-guild).
type User struct {
	ID         int64
	Username   string
	GlobalName *string
	AvatarHash *string
}

// ModerationSource identifies who initiated an action.
type ModerationSource string

const (
	SourceManual    ModerationSource = "manual"
	SourceAutomatic ModerationSource = "automatic"
	SourceSystem    ModerationSource = "system"
)

// ModerationAction enumerates supported enforcement actions.
type ModerationAction string

const (
	ActionWarn    ModerationAction = "warn"
	ActionTimeout ModerationAction = "timeout"
	ActionKick    ModerationAction = "kick"
	ActionBan     ModerationAction = "ban"
	ActionUnban   ModerationAction = "unban"
	ActionPurge   ModerationAction = "purge"
)

// Valid reports whether the action is one of the schema-supported values.
func (a ModerationAction) Valid() bool {
	switch a {
	case ActionWarn, ActionTimeout, ActionKick, ActionBan, ActionUnban, ActionPurge:
		return true
	}
	return false
}

// EscalationStep maps an active-strike count to an enforcement action.
type EscalationStep struct {
	Strikes  int              `json:"strikes"`
	Action   ModerationAction `json:"action"`
	Duration string           `json:"duration"` // policy duration: "1h", "24h", "7d"
}

// GuildSettings is per-guild configuration with smart defaults persisted
// on first access (configuration by exception).
type GuildSettings struct {
	GuildID         int64
	ModLogChannelID *int64
	StrikeWindow    time.Duration
	Escalation      []EscalationStep
	AntiSpam        map[string]any
	Voice           map[string]any
}

// DefaultEscalation mirrors the plan §11 baseline ladder.
var DefaultEscalation = []EscalationStep{
	{Strikes: 1, Action: ActionTimeout, Duration: "1h"},
	{Strikes: 2, Action: ActionTimeout, Duration: "24h"},
	{Strikes: 3, Action: ActionTimeout, Duration: "7d"},
}

// ParsePolicyDuration accepts Go durations plus a "d" day suffix
// ("7d" == 168h). Policy files use it; handlers never hardcode values.
func ParsePolicyDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(strings.ToLower(s))
	if strings.HasSuffix(s, "d") {
		days, err := strconv.Atoi(strings.TrimSuffix(s, "d"))
		if err != nil || days <= 0 {
			return 0, core.ErrInvalid
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, core.ErrInvalid
	}
	return d, nil
}

// ResolveEscalation is the pure escalation function: given active strike
// count and the guild's configured ladder it returns the matching step.
// It never performs I/O and is unit-testable in isolation.
func ResolveEscalation(activeStrikes int, steps []EscalationStep) (EscalationStep, bool) {
	if len(steps) == 0 {
		steps = DefaultEscalation
	}
	var match EscalationStep
	found := false
	for _, s := range steps {
		if activeStrikes >= s.Strikes && (!found || s.Strikes > match.Strikes) {
			match = s
			found = true
		}
	}
	return match, found
}

// Case is a persisted moderation_cases row (plan §10).
type Case struct {
	CaseRef     string
	GuildID     int64
	UserID      int64
	ModeratorID *int64
	Action      ModerationAction
	Reason      string
	Severity    int
	Source      ModerationSource
	ExpiresAt   *time.Time
}

// Strike is a persisted strikes row: active-memory, distinct from case
// history (plan §12, ADR-006).
type Strike struct {
	CaseRef       string
	GuildID       int64
	UserID        int64
	ViolationType string
	Severity      int
	ExpiresAt     time.Time
}

// ModerationRepository persists enforcement outcomes. CreateCaseWithStrike
// must be idempotent on CaseRef (ADR-005): redelivery of the same decision
// must not create a second case or strike.
type ModerationRepository interface {
	// CreateCaseWithStrike inserts c (and s, if non-nil) atomically.
	// created=false means CaseRef already existed — the caller must treat
	// this as "already handled", not as a new punishment.
	CreateCaseWithStrike(ctx context.Context, c Case, s *Strike) (created bool, err error)

	// ActiveStrikeCount returns the number of non-expired strikes for the
	// user in the guild — the input to escalation (plan §11).
	ActiveStrikeCount(ctx context.Context, guildID, userID int64) (int, error)

	// ExpireStrikes physically deletes strikes past expiresBefore, up to
	// limit rows, returning the count removed. Strike memory is 7-day
	// active window by design (ADR-006); case/audit history is untouched.
	ExpireStrikes(ctx context.Context, expiresBefore time.Time, limit int) (int64, error)
}

// TempVoiceStatus mirrors temp_voice_channels.status.
type TempVoiceStatus string

const (
	VoiceActive  TempVoiceStatus = "active"
	VoiceEmpty   TempVoiceStatus = "empty"
	VoiceDeleted TempVoiceStatus = "deleted"
)

// VoiceConfiguration is a guild's temp-voice setup (plan §26).
type VoiceConfiguration struct {
	GuildID         int64
	HubCategoryID   *int64
	CreateChannelID *int64
	RandomChannelID *int64
	NamingTemplate  string
	RandomEnabled   bool
	GracePeriod     time.Duration
}

// TempVoiceChannel tracks one TORIN-created voice channel.
type TempVoiceChannel struct {
	ChannelID     int64
	GuildID       int64
	OwnerID       int64
	Status        TempVoiceStatus
	CreatedAt     time.Time
	LastEmptyAt   *time.Time
	ChatChannelID int64
}

// VoiceRepository persists temp-voice configuration and channel state.
// Restart reconciliation (plan §26) relies on ListTracked reflecting
// exactly what TORIN believes exists, to be diffed against Discord truth.
type VoiceRepository interface {
	GetConfig(ctx context.Context, guildID int64) (*VoiceConfiguration, error)
	UpsertConfig(ctx context.Context, cfg VoiceConfiguration) error

	CreateTempChannel(ctx context.Context, tc TempVoiceChannel) error
	GetTempChannel(ctx context.Context, channelID int64) (*TempVoiceChannel, error)
	ListTracked(ctx context.Context, guildID int64) ([]TempVoiceChannel, error)
	ListEmpty(ctx context.Context) ([]TempVoiceChannel, error)
	MarkEmpty(ctx context.Context, channelID int64, at time.Time) error
	MarkActive(ctx context.Context, channelID int64) error
	DeleteTempChannel(ctx context.Context, channelID int64) error
	// UpdateOwner reassigns ownership of a temp channel (voice-panel claim
	// and transfer actions).
	UpdateOwner(ctx context.Context, channelID, ownerID int64) error
}

// GuildRepository persists guild presence.
type GuildRepository interface {
	Ensure(ctx context.Context, g Guild) error
	Get(ctx context.Context, id int64) (*Guild, error)
	SetLeft(ctx context.Context, id int64, at time.Time) error
}

// UserRepository maintains the global identity cache.
type UserRepository interface {
	Upsert(ctx context.Context, u User) error
}

// GuildSettingsRepository provides configuration-by-exception access:
// defaults are materialized on first touch and remain until overridden.
type GuildSettingsRepository interface {
	EnsureDefaults(ctx context.Context, guildID int64) (*GuildSettings, error)
	Get(ctx context.Context, guildID int64) (*GuildSettings, error)
	// UpdateModLogChannel records where moderation audit entries are posted.
	UpdateModLogChannel(ctx context.Context, guildID, channelID int64) error
}
