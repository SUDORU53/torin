package discord

import (
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/torin/torin/internal/core"
)

func TestMustSnowflake(t *testing.T) {
	cases := []struct {
		in   string
		want int64
	}{
		{"", 0},
		{"not-a-number", 0},
		{"123456789012345678", 123456789012345678},
	}
	for _, tc := range cases {
		if got := mustSnowflake(tc.in); got != tc.want {
			t.Errorf("mustSnowflake(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestNormalizeMessageCreate(t *testing.T) {
	ts := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	m := &discordgo.MessageCreate{Message: &discordgo.Message{
		ID:        "111",
		GuildID:   "222",
		ChannelID: "333",
		Content:   "hello spam spam spam",
		Timestamp: ts,
		Author:    &discordgo.User{ID: "444", Bot: false},
	}}

	e := normalizeMessageCreate(m)

	if e.Type != core.EventMessageCreate {
		t.Errorf("Type = %v, want EventMessageCreate", e.Type)
	}
	if e.GuildID != 222 || e.ChannelID != 333 || e.UserID != 444 || e.MessageID != 111 {
		t.Errorf("IDs not normalized correctly: %+v", e)
	}
	if !e.OccurredAt.Equal(ts) {
		t.Errorf("OccurredAt = %v, want %v", e.OccurredAt, ts)
	}
	payload, ok := e.Payload.(core.MessageCreatePayload)
	if !ok {
		t.Fatalf("Payload type = %T, want core.MessageCreatePayload", e.Payload)
	}
	if payload.Content != "hello spam spam spam" || payload.AuthorBot {
		t.Errorf("payload = %+v", payload)
	}
	if e.ID == "" {
		t.Error("ID must not be empty (idempotency key)")
	}
}

func TestNormalizeMessageCreateDefaultsTimestamp(t *testing.T) {
	m := &discordgo.MessageCreate{Message: &discordgo.Message{
		ID: "1", Author: &discordgo.User{ID: "2"},
	}}
	e := normalizeMessageCreate(m)
	if e.OccurredAt.IsZero() {
		t.Error("OccurredAt should default to now() when Discord omits a timestamp")
	}
}

func TestNormalizeMessageCreateBotAuthor(t *testing.T) {
	m := &discordgo.MessageCreate{Message: &discordgo.Message{
		ID: "1", Author: &discordgo.User{ID: "2", Bot: true},
	}}
	e := normalizeMessageCreate(m)
	payload := e.Payload.(core.MessageCreatePayload)
	if !payload.AuthorBot {
		t.Error("AuthorBot should be true for bot authors")
	}
}

func TestNormalizeMemberAddNilMemberIsSkipped(t *testing.T) {
	_, ok := normalizeMemberAdd(&discordgo.GuildMemberAdd{Member: nil})
	if ok {
		t.Error("normalizeMemberAdd should report ok=false for a nil Member")
	}
}

func TestNormalizeMemberAdd(t *testing.T) {
	joined := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	m := &discordgo.GuildMemberAdd{Member: &discordgo.Member{
		GuildID:  "10",
		User:     &discordgo.User{ID: "20"},
		JoinedAt: joined,
	}}
	e, ok := normalizeMemberAdd(m)
	if !ok {
		t.Fatal("expected ok=true")
	}
	if e.Type != core.EventGuildMemberAdd || e.GuildID != 10 || e.UserID != 20 {
		t.Errorf("event = %+v", e)
	}
	payload := e.Payload.(core.MemberJoinPayload)
	if !payload.JoinedAt.Equal(joined) {
		t.Errorf("JoinedAt = %v, want %v", payload.JoinedAt, joined)
	}
}

func TestNormalizeVoiceStateLeaveHasZeroChannel(t *testing.T) {
	m := &discordgo.VoiceStateUpdate{VoiceState: &discordgo.VoiceState{
		GuildID:   "1",
		UserID:    "2",
		ChannelID: "", // empty ChannelID means the user left voice
	}}
	e, ok := normalizeVoiceState(m)
	if !ok {
		t.Fatal("expected ok=true")
	}
	payload := e.Payload.(core.VoiceStatePayload)
	if payload.ChannelID != 0 {
		t.Errorf("ChannelID = %d, want 0 (left voice)", payload.ChannelID)
	}
}

func TestNormalizeReactionAdd(t *testing.T) {
	m := &discordgo.MessageReactionAdd{MessageReaction: &discordgo.MessageReaction{
		MessageID: "1", ChannelID: "2", GuildID: "3", UserID: "4",
		Emoji: discordgo.Emoji{Name: "🔥"},
	}}
	e := normalizeReactionAdd(m)
	if e.Type != core.EventReactionAdd {
		t.Errorf("Type = %v", e.Type)
	}
	payload := e.Payload.(core.ReactionPayload)
	if payload.Emoji != "🔥" {
		t.Errorf("Emoji = %q, want 🔥", payload.Emoji)
	}
}

func TestNormalizeGuildCreate(t *testing.T) {
	m := &discordgo.GuildCreate{Guild: &discordgo.Guild{
		ID: "1", Name: "Test Guild", MemberCount: 100,
	}}
	e, ok := normalizeGuildCreate(m)
	if !ok {
		t.Fatal("expected ok=true")
	}
	payload := e.Payload.(core.GuildCreatePayload)
	if payload.Name != "Test Guild" || payload.MemberCount != 100 {
		t.Errorf("payload = %+v", payload)
	}
}
