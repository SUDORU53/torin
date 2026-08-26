package core

import "time"

// Payload types — one per EventType, populated by internal/discord's
// normalization layer. Keeping them here (not in internal/discord) lets
// every subsystem depend on core without importing the Discord SDK.

// MessageCreatePayload carries the fields anti-spam/moderation need.
type MessageCreatePayload struct {
	Content      string
	AuthorBot    bool
	MentionCount int
}

// MessageUpdatePayload carries the new content of an edited message.
type MessageUpdatePayload struct {
	Content string
}

// MessageDeletePayload has no extra fields; IDs live on Event itself.
type MessageDeletePayload struct{}

// MemberJoinPayload carries join-specific metadata (raid detection).
type MemberJoinPayload struct {
	JoinedAt time.Time
	IsBot    bool
}

// MemberLeavePayload has no extra fields.
type MemberLeavePayload struct{}

// MemberUpdatePayload carries role/nickname change context (extended later).
type MemberUpdatePayload struct{}

// ReactionPayload identifies the emoji involved.
type ReactionPayload struct {
	Emoji string
}

// RoleUpdatePayload identifies the changed role.
type RoleUpdatePayload struct {
	RoleID int64
}

// ChannelUpdatePayload has no extra fields for Phase 3.
type ChannelUpdatePayload struct{}

// VoiceStatePayload carries the destination channel; zero ChannelID means
// the user left voice entirely. PreviousChannelID is 0 if the user had no
// prior voice state (fresh join) — both are needed to detect join-to-create
// and empty-channel triggers (Phase 8 Voice Manager).
type VoiceStatePayload struct {
	ChannelID         int64
	PreviousChannelID int64
	SessionID         string
}

// BanPayload has no extra fields for Phase 3 (reason arrives via audit log
// reconciliation in later phases).
type BanPayload struct{}

// GuildCreatePayload signals onboarding should run (plan §4 Zero-Config).
type GuildCreatePayload struct {
	Name        string
	MemberCount int
	Unavailable bool
}
