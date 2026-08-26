// Package core: normalized event model (architecture.md §4).
// Discord payloads are converted to Event exactly once at the transport
// boundary (internal/discord); everything downstream depends only on this
// type, never on Discord SDK structures.
package core

import "time"

// EventType enumerates the Discord events TORIN's Event Engine routes.
type EventType string

const (
	EventMessageCreate     EventType = "MESSAGE_CREATE"
	EventMessageUpdate     EventType = "MESSAGE_UPDATE"
	EventMessageDelete     EventType = "MESSAGE_DELETE"
	EventGuildMemberAdd    EventType = "GUILD_MEMBER_ADD"
	EventGuildMemberRemove EventType = "GUILD_MEMBER_REMOVE"
	EventGuildMemberUpdate EventType = "GUILD_MEMBER_UPDATE"
	EventReactionAdd       EventType = "MESSAGE_REACTION_ADD"
	EventReactionRemove    EventType = "MESSAGE_REACTION_REMOVE"
	EventRoleUpdate        EventType = "GUILD_ROLE_UPDATE"
	EventChannelUpdate     EventType = "CHANNEL_UPDATE"
	EventVoiceStateUpdate  EventType = "VOICE_STATE_UPDATE"
	EventGuildBanAdd       EventType = "GUILD_BAN_ADD"
	EventGuildBanRemove    EventType = "GUILD_BAN_REMOVE"
	EventInteractionCreate EventType = "INTERACTION_CREATE"
	EventGuildCreate       EventType = "GUILD_CREATE" // onboarding trigger
	EventReady             EventType = "READY"
)

// AllEventTypes lists every routable type, useful for wiring a catch-all
// subscriber (e.g. a temporary logging sink) without enumerating manually.
var AllEventTypes = []EventType{
	EventMessageCreate, EventMessageUpdate, EventMessageDelete,
	EventGuildMemberAdd, EventGuildMemberRemove, EventGuildMemberUpdate,
	EventReactionAdd, EventReactionRemove, EventRoleUpdate, EventChannelUpdate,
	EventVoiceStateUpdate, EventGuildBanAdd, EventGuildBanRemove,
	EventInteractionCreate, EventGuildCreate, EventReady,
}

// Event is the normalized representation every subsystem consumes.
// ID must be stable and derivable for idempotency (ADR-005): the same
// Discord occurrence redelivered must produce the same ID.
type Event struct {
	ID         string
	Type       EventType
	GuildID    int64
	ChannelID  int64
	UserID     int64
	MessageID  int64
	OccurredAt time.Time
	Payload    any // typed payload, one struct per EventType (see internal/discord)
}
