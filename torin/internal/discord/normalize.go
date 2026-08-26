package discord

import (
	"strconv"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/torin/torin/internal/core"
)

// mustSnowflake parses a Discord ID string, returning 0 for empty/invalid
// input (e.g. GuildID is "" for DM channels) rather than erroring — these
// are optional fields by protocol design, not malformed data.
func mustSnowflake(id string) int64 {
	if id == "" {
		return 0
	}
	v, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return 0
	}
	return v
}

func authorID(u *discordgo.User) int64 {
	if u == nil {
		return 0
	}
	return mustSnowflake(u.ID)
}

func userIDStr(u *discordgo.User) string {
	if u == nil {
		return ""
	}
	return u.ID
}

func timestampOr(t time.Time) time.Time {
	if t.IsZero() {
		return time.Now().UTC()
	}
	return t.UTC()
}

// The functions below are pure: discordgo struct in, core.Event out. They
// hold no state and perform no I/O, so they are unit-testable without a
// live Gateway connection (architecture.md testability principle).

func normalizeMessageCreate(m *discordgo.MessageCreate) core.Event {
	return core.Event{
		ID:         "msg-create:" + m.ID,
		Type:       core.EventMessageCreate,
		GuildID:    mustSnowflake(m.GuildID),
		ChannelID:  mustSnowflake(m.ChannelID),
		UserID:     authorID(m.Author),
		MessageID:  mustSnowflake(m.ID),
		OccurredAt: timestampOr(m.Timestamp),
		Payload: core.MessageCreatePayload{
			Content:      m.Content,
			AuthorBot:    m.Author != nil && m.Author.Bot,
			MentionCount: len(m.Mentions),
		},
	}
}

func normalizeMessageUpdate(m *discordgo.MessageUpdate) (core.Event, bool) {
	if m.Message == nil {
		return core.Event{}, false
	}
	editedAt := time.Now().UTC()
	if m.EditedTimestamp != nil {
		editedAt = *m.EditedTimestamp
	}
	return core.Event{
		ID:         "msg-update:" + m.ID + ":" + editedAt.Format(time.RFC3339Nano),
		Type:       core.EventMessageUpdate,
		GuildID:    mustSnowflake(m.GuildID),
		ChannelID:  mustSnowflake(m.ChannelID),
		UserID:     authorID(m.Author),
		MessageID:  mustSnowflake(m.ID),
		OccurredAt: editedAt,
		Payload:    core.MessageUpdatePayload{Content: m.Content},
	}, true
}

func normalizeMessageDelete(m *discordgo.MessageDelete) core.Event {
	return core.Event{
		ID:         "msg-delete:" + m.ID,
		Type:       core.EventMessageDelete,
		GuildID:    mustSnowflake(m.GuildID),
		ChannelID:  mustSnowflake(m.ChannelID),
		MessageID:  mustSnowflake(m.ID),
		OccurredAt: time.Now().UTC(),
		Payload:    core.MessageDeletePayload{},
	}
}

func normalizeMemberAdd(m *discordgo.GuildMemberAdd) (core.Event, bool) {
	if m.Member == nil {
		return core.Event{}, false
	}
	joinedAt := timestampOr(m.JoinedAt)
	return core.Event{
		ID:         "member-add:" + m.GuildID + ":" + userIDStr(m.Member.User),
		Type:       core.EventGuildMemberAdd,
		GuildID:    mustSnowflake(m.GuildID),
		UserID:     authorID(m.Member.User),
		OccurredAt: joinedAt,
		Payload: core.MemberJoinPayload{
			JoinedAt: joinedAt,
			IsBot:    m.Member.User != nil && m.Member.User.Bot,
		},
	}, true
}

func normalizeMemberRemove(m *discordgo.GuildMemberRemove) (core.Event, bool) {
	if m.Member == nil {
		return core.Event{}, false
	}
	return core.Event{
		ID:         "member-remove:" + m.GuildID + ":" + userIDStr(m.Member.User),
		Type:       core.EventGuildMemberRemove,
		GuildID:    mustSnowflake(m.GuildID),
		UserID:     authorID(m.Member.User),
		OccurredAt: time.Now().UTC(),
		Payload:    core.MemberLeavePayload{},
	}, true
}

func normalizeMemberUpdate(m *discordgo.GuildMemberUpdate) (core.Event, bool) {
	if m.Member == nil {
		return core.Event{}, false
	}
	return core.Event{
		ID: "member-update:" + m.GuildID + ":" + userIDStr(m.Member.User) + ":" +
			time.Now().Format(time.RFC3339Nano),
		Type:       core.EventGuildMemberUpdate,
		GuildID:    mustSnowflake(m.GuildID),
		UserID:     authorID(m.Member.User),
		OccurredAt: time.Now().UTC(),
		Payload:    core.MemberUpdatePayload{},
	}, true
}

func normalizeReactionAdd(m *discordgo.MessageReactionAdd) core.Event {
	return core.Event{
		ID:         "reaction-add:" + m.MessageID + ":" + m.UserID + ":" + m.Emoji.APIName(),
		Type:       core.EventReactionAdd,
		GuildID:    mustSnowflake(m.GuildID),
		ChannelID:  mustSnowflake(m.ChannelID),
		UserID:     mustSnowflake(m.UserID),
		MessageID:  mustSnowflake(m.MessageID),
		OccurredAt: time.Now().UTC(),
		Payload:    core.ReactionPayload{Emoji: m.Emoji.APIName()},
	}
}

func normalizeReactionRemove(m *discordgo.MessageReactionRemove) core.Event {
	return core.Event{
		ID:         "reaction-remove:" + m.MessageID + ":" + m.UserID + ":" + m.Emoji.APIName(),
		Type:       core.EventReactionRemove,
		GuildID:    mustSnowflake(m.GuildID),
		ChannelID:  mustSnowflake(m.ChannelID),
		UserID:     mustSnowflake(m.UserID),
		MessageID:  mustSnowflake(m.MessageID),
		OccurredAt: time.Now().UTC(),
		Payload:    core.ReactionPayload{Emoji: m.Emoji.APIName()},
	}
}

func normalizeRoleUpdate(m *discordgo.GuildRoleUpdate) (core.Event, bool) {
	if m.Role == nil {
		return core.Event{}, false
	}
	return core.Event{
		ID:         "role-update:" + m.GuildID + ":" + m.Role.ID + ":" + time.Now().Format(time.RFC3339Nano),
		Type:       core.EventRoleUpdate,
		GuildID:    mustSnowflake(m.GuildID),
		OccurredAt: time.Now().UTC(),
		Payload:    core.RoleUpdatePayload{RoleID: mustSnowflake(m.Role.ID)},
	}, true
}

func normalizeChannelUpdate(m *discordgo.ChannelUpdate) (core.Event, bool) {
	if m.Channel == nil {
		return core.Event{}, false
	}
	return core.Event{
		ID:         "channel-update:" + m.ID + ":" + time.Now().Format(time.RFC3339Nano),
		Type:       core.EventChannelUpdate,
		GuildID:    mustSnowflake(m.GuildID),
		ChannelID:  mustSnowflake(m.ID),
		OccurredAt: time.Now().UTC(),
		Payload:    core.ChannelUpdatePayload{},
	}, true
}

func normalizeVoiceState(m *discordgo.VoiceStateUpdate) (core.Event, bool) {
	if m.VoiceState == nil {
		return core.Event{}, false
	}
	var prevChannel int64
	if m.BeforeUpdate != nil {
		prevChannel = mustSnowflake(m.BeforeUpdate.ChannelID)
	}
	return core.Event{
		ID:         "voice-state:" + m.GuildID + ":" + m.UserID + ":" + time.Now().Format(time.RFC3339Nano),
		Type:       core.EventVoiceStateUpdate,
		GuildID:    mustSnowflake(m.GuildID),
		ChannelID:  mustSnowflake(m.ChannelID),
		UserID:     mustSnowflake(m.UserID),
		OccurredAt: time.Now().UTC(),
		Payload: core.VoiceStatePayload{
			ChannelID:         mustSnowflake(m.ChannelID),
			PreviousChannelID: prevChannel,
			SessionID:         m.SessionID,
		},
	}, true
}

func normalizeBanAdd(m *discordgo.GuildBanAdd) core.Event {
	return core.Event{
		ID:         "ban-add:" + m.GuildID + ":" + userIDStr(m.User),
		Type:       core.EventGuildBanAdd,
		GuildID:    mustSnowflake(m.GuildID),
		UserID:     authorID(m.User),
		OccurredAt: time.Now().UTC(),
		Payload:    core.BanPayload{},
	}
}

func normalizeBanRemove(m *discordgo.GuildBanRemove) core.Event {
	return core.Event{
		ID:         "ban-remove:" + m.GuildID + ":" + userIDStr(m.User),
		Type:       core.EventGuildBanRemove,
		GuildID:    mustSnowflake(m.GuildID),
		UserID:     authorID(m.User),
		OccurredAt: time.Now().UTC(),
		Payload:    core.BanPayload{},
	}
}

func normalizeGuildCreate(m *discordgo.GuildCreate) (core.Event, bool) {
	if m.Guild == nil {
		return core.Event{}, false
	}
	return core.Event{
		ID:         "guild-create:" + m.ID,
		Type:       core.EventGuildCreate,
		GuildID:    mustSnowflake(m.ID),
		OccurredAt: time.Now().UTC(),
		Payload: core.GuildCreatePayload{
			Name:        m.Name,
			MemberCount: m.MemberCount,
			Unavailable: m.Unavailable,
		},
	}, true
}

// registerHandlers wires discordgo callbacks to normalization + emit.
// Each callback does the minimal work of shape conversion via the pure
// normalize* functions above; no filtering, no business decisions
// (architecture.md §3).
func (s *Session) registerHandlers() {
	s.dg.AddHandler(func(_ *discordgo.Session, r *discordgo.Ready) {
		s.readyOnce.Do(func() { close(s.ready) })
		s.emit(core.Event{
			ID:         "ready:" + r.SessionID,
			Type:       core.EventReady,
			OccurredAt: time.Now().UTC(),
		})
	})

	s.dg.AddHandler(func(_ *discordgo.Session, m *discordgo.MessageCreate) {
		s.emit(normalizeMessageCreate(m))
	})
	s.dg.AddHandler(func(_ *discordgo.Session, m *discordgo.MessageUpdate) {
		if e, ok := normalizeMessageUpdate(m); ok {
			s.emit(e)
		}
	})
	s.dg.AddHandler(func(_ *discordgo.Session, m *discordgo.MessageDelete) {
		s.emit(normalizeMessageDelete(m))
	})
	s.dg.AddHandler(func(_ *discordgo.Session, m *discordgo.GuildMemberAdd) {
		if e, ok := normalizeMemberAdd(m); ok {
			s.emit(e)
		}
	})
	s.dg.AddHandler(func(_ *discordgo.Session, m *discordgo.GuildMemberRemove) {
		if e, ok := normalizeMemberRemove(m); ok {
			s.emit(e)
		}
	})
	s.dg.AddHandler(func(_ *discordgo.Session, m *discordgo.GuildMemberUpdate) {
		if e, ok := normalizeMemberUpdate(m); ok {
			s.emit(e)
		}
	})
	s.dg.AddHandler(func(_ *discordgo.Session, m *discordgo.MessageReactionAdd) {
		s.emit(normalizeReactionAdd(m))
	})
	s.dg.AddHandler(func(_ *discordgo.Session, m *discordgo.MessageReactionRemove) {
		s.emit(normalizeReactionRemove(m))
	})
	s.dg.AddHandler(func(_ *discordgo.Session, m *discordgo.GuildRoleUpdate) {
		if e, ok := normalizeRoleUpdate(m); ok {
			s.emit(e)
		}
	})
	s.dg.AddHandler(func(_ *discordgo.Session, m *discordgo.ChannelUpdate) {
		if e, ok := normalizeChannelUpdate(m); ok {
			s.emit(e)
		}
	})
	s.dg.AddHandler(func(_ *discordgo.Session, m *discordgo.VoiceStateUpdate) {
		if e, ok := normalizeVoiceState(m); ok {
			s.emit(e)
		}
	})
	s.dg.AddHandler(func(_ *discordgo.Session, m *discordgo.GuildBanAdd) {
		s.emit(normalizeBanAdd(m))
	})
	s.dg.AddHandler(func(_ *discordgo.Session, m *discordgo.GuildBanRemove) {
		s.emit(normalizeBanRemove(m))
	})
	s.dg.AddHandler(func(_ *discordgo.Session, m *discordgo.GuildCreate) {
		if e, ok := normalizeGuildCreate(m); ok {
			s.emit(e)
		}
	})
	s.dg.AddHandler(func(_ *discordgo.Session, ic *discordgo.InteractionCreate) {
		s.dispatchInteraction(ic)
	})
}
