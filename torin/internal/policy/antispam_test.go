package policy

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/torin/torin/internal/core"
)

func msgEvent(guild, user int64, content string, mentions int) core.Event {
	return core.Event{
		ID: "e1", Type: core.EventMessageCreate, GuildID: guild, UserID: user,
		Payload: core.MessageCreatePayload{Content: content, MentionCount: mentions},
	}
}

func TestRepeatedMessageRule(t *testing.T) {
	c := &fakeCounter{}
	rule := NewRepeatedMessageRule(c, 2, time.Second)
	evt := msgEvent(1, 2, "same message", 0)

	for i := 0; i < 2; i++ {
		if _, ok, err := rule(context.Background(), evt); ok || err != nil {
			t.Fatalf("call %d: ok=%v err=%v, want no violation yet", i+1, ok, err)
		}
	}
	v, ok, err := rule(context.Background(), evt)
	if err != nil || !ok {
		t.Fatalf("3rd call: ok=%v err=%v, want violation", ok, err)
	}
	if v.Type != "repeated_message" {
		t.Fatalf("Type = %q", v.Type)
	}
}

func TestRepeatedMessageRuleIgnoresEmptyContent(t *testing.T) {
	c := &fakeCounter{n: 100}
	rule := NewRepeatedMessageRule(c, 0, time.Second)
	if _, ok, _ := rule(context.Background(), msgEvent(1, 2, "   ", 0)); ok {
		t.Fatal("empty/whitespace content should never fire")
	}
}

func TestMentionSpamRule(t *testing.T) {
	rule := NewMentionSpamRule(3)
	if _, ok, _ := rule(context.Background(), msgEvent(1, 2, "hi", 3)); ok {
		t.Fatal("exactly threshold mentions should not fire")
	}
	v, ok, err := rule(context.Background(), msgEvent(1, 2, "hi", 4))
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v, want violation", ok, err)
	}
	if v.Type != "mention_spam" {
		t.Fatalf("Type = %q", v.Type)
	}
}

func TestCapsSpamRule(t *testing.T) {
	rule := NewCapsSpamRule(10, 0.7)

	if _, ok, _ := rule(context.Background(), msgEvent(1, 2, "short YELL", 0)); ok {
		t.Fatal("message under minLetters should not fire")
	}
	if _, ok, _ := rule(context.Background(), msgEvent(1, 2, "this is a perfectly normal sentence", 0)); ok {
		t.Fatal("normal-case sentence should not fire")
	}
	v, ok, err := rule(context.Background(), msgEvent(1, 2, "THIS IS DEFINITELY SHOUTING AT YOU", 0))
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v, want violation for all-caps sentence", ok, err)
	}
	if v.Type != "caps_spam" {
		t.Fatalf("Type = %q", v.Type)
	}
}

func TestLinkSpamRule(t *testing.T) {
	rule := NewLinkSpamRule(1)
	content := strings.Join([]string{"http://a.com", "https://b.com", "http://c.com"}, " ")
	v, ok, err := rule(context.Background(), msgEvent(1, 2, content, 0))
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v, want violation", ok, err)
	}
	if v.Type != "link_spam" {
		t.Fatalf("Type = %q", v.Type)
	}
	if _, ok, _ := rule(context.Background(), msgEvent(1, 2, "http://a.com", 0)); ok {
		t.Fatal("single link at/under threshold should not fire")
	}
}

func TestInviteSpamRule(t *testing.T) {
	rule := NewInviteSpamRule()
	v, ok, err := rule(context.Background(), msgEvent(1, 2, "join us at discord.gg/abc123", 0))
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v, want violation", ok, err)
	}
	if v.Type != "invite_spam" {
		t.Fatalf("Type = %q", v.Type)
	}
	if _, ok, _ := rule(context.Background(), msgEvent(1, 2, "no invite here", 0)); ok {
		t.Fatal("message without invite should not fire")
	}
}

func TestEmojiSpamRule(t *testing.T) {
	rule := NewEmojiSpamRule(2)
	content := "<a:wave:1><:fire:2><:fire:3>"
	v, ok, err := rule(context.Background(), msgEvent(1, 2, content, 0))
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v, want violation", ok, err)
	}
	if v.Type != "emoji_spam" {
		t.Fatalf("Type = %q", v.Type)
	}
}

func TestRaidJoinRule(t *testing.T) {
	c := &fakeCounter{}
	rule := NewRaidJoinRule(c, 2, time.Second)
	evt := core.Event{ID: "e1", Type: core.EventGuildMemberAdd, GuildID: 1, UserID: 99}

	for i := 0; i < 2; i++ {
		if _, ok, err := rule(context.Background(), evt); ok || err != nil {
			t.Fatalf("join %d: ok=%v err=%v, want no violation yet", i+1, ok, err)
		}
	}
	v, ok, err := rule(context.Background(), evt)
	if err != nil || !ok {
		t.Fatalf("3rd join: ok=%v err=%v, want violation", ok, err)
	}
	if v.Type != "raid_join_burst" || v.Severity != 10 {
		t.Fatalf("violation = %+v", v)
	}
}

func TestRaidJoinRuleIgnoresZeroGuild(t *testing.T) {
	c := &fakeCounter{n: 100}
	rule := NewRaidJoinRule(c, 0, time.Second)
	if _, ok, _ := rule(context.Background(), core.Event{Type: core.EventGuildMemberAdd}); ok {
		t.Fatal("zero GuildID should never fire")
	}
}

func TestAntiSpamRulesIgnoreBotAuthors(t *testing.T) {
	c := &fakeCounter{n: 100}
	evt := core.Event{
		Type: core.EventMessageCreate, GuildID: 1, UserID: 2,
		Payload: core.MessageCreatePayload{Content: "http://a.com http://b.com", AuthorBot: true},
	}
	if _, ok, _ := NewLinkSpamRule(0)(context.Background(), evt); ok {
		t.Fatal("bot messages should never fire link spam")
	}
	if _, ok, _ := NewRepeatedMessageRule(c, 0, time.Second)(context.Background(), evt); ok {
		t.Fatal("bot messages should never fire repeated message")
	}
}
