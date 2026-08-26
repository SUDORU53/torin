package policy

import (
	"context"
	"fmt"
	"hash/fnv"
	"regexp"
	"strings"
	"time"

	"github.com/torin/torin/internal/core"
)

// This file adds the remaining Anti-Spam rule types (plan §13) onto the
// RuleEngine established in Phase 5. Each rule is independent and
// composable: a single message can trigger more than one Violation.

var (
	linkRe   = regexp.MustCompile(`(?i)https?://\S+`)
	inviteRe = regexp.MustCompile(`(?i)(discord\.gg/|discord(?:app)?\.com/invite/)\S+`)
	emojiRe  = regexp.MustCompile(`<a?:\w+:\d+>`) // custom Discord emoji
)

func messagePayload(e core.Event) (core.MessageCreatePayload, bool) {
	p, ok := e.Payload.(core.MessageCreatePayload)
	if !ok || p.AuthorBot || e.GuildID == 0 || e.UserID == 0 {
		return core.MessageCreatePayload{}, false
	}
	return p, true
}

// NewRepeatedMessageRule detects a user posting the same content
// repeatedly within window (copy-paste flood).
func NewRepeatedMessageRule(counter Counter, threshold int64, window time.Duration) RuleFunc {
	return func(ctx context.Context, e core.Event) (Violation, bool, error) {
		p, ok := messagePayload(e)
		content := strings.ToLower(strings.TrimSpace(p.Content))
		if !ok || content == "" {
			return Violation{}, false, nil
		}

		h := fnv.New32a()
		_, _ = h.Write([]byte(content))
		key := fmt.Sprintf("spam:repeat:%d:%d:%d", e.GuildID, e.UserID, h.Sum32())

		n, err := counter.IncrementWindow(ctx, key, window)
		if err != nil {
			return Violation{}, false, fmt.Errorf("repeated message counter: %w", err)
		}
		if n <= threshold {
			return Violation{}, false, nil
		}
		return Violation{
			GuildID: e.GuildID, UserID: e.UserID, Type: "repeated_message",
			Severity: severityForOverage(n, threshold),
			DedupKey: fmt.Sprintf("violation:repeated_message:%d:%d:%s", e.GuildID, e.UserID, e.ID),
		}, true, nil
	}
}

// NewMentionSpamRule fires when a single message mentions more than
// threshold users (instant, no window — Discord's own heuristics work the
// same way for this class of abuse).
func NewMentionSpamRule(threshold int) RuleFunc {
	return func(_ context.Context, e core.Event) (Violation, bool, error) {
		p, ok := messagePayload(e)
		if !ok || p.MentionCount <= threshold {
			return Violation{}, false, nil
		}
		return Violation{
			GuildID: e.GuildID, UserID: e.UserID, Type: "mention_spam",
			Severity: severityForOverage(int64(p.MentionCount), int64(threshold)),
			DedupKey: fmt.Sprintf("violation:mention_spam:%d:%d:%s", e.GuildID, e.UserID, e.ID),
		}, true, nil
	}
}

// NewCapsSpamRule fires when a message of at least minLetters letters has
// an uppercase ratio above ratioThreshold (e.g. 0.7 = 70% caps).
func NewCapsSpamRule(minLetters int, ratioThreshold float64) RuleFunc {
	return func(_ context.Context, e core.Event) (Violation, bool, error) {
		p, ok := messagePayload(e)
		if !ok {
			return Violation{}, false, nil
		}
		letters, upper := 0, 0
		for _, r := range p.Content {
			switch {
			case r >= 'a' && r <= 'z':
				letters++
			case r >= 'A' && r <= 'Z':
				letters++
				upper++
			}
		}
		if letters < minLetters || float64(upper)/float64(letters) < ratioThreshold {
			return Violation{}, false, nil
		}
		return Violation{
			GuildID: e.GuildID, UserID: e.UserID, Type: "caps_spam", Severity: 2,
			DedupKey: fmt.Sprintf("violation:caps_spam:%d:%d:%s", e.GuildID, e.UserID, e.ID),
		}, true, nil
	}
}

// NewLinkSpamRule fires when a single message contains more than
// maxLinks URLs.
func NewLinkSpamRule(maxLinks int) RuleFunc {
	return func(_ context.Context, e core.Event) (Violation, bool, error) {
		p, ok := messagePayload(e)
		if !ok {
			return Violation{}, false, nil
		}
		n := len(linkRe.FindAllString(p.Content, -1))
		if n <= maxLinks {
			return Violation{}, false, nil
		}
		return Violation{
			GuildID: e.GuildID, UserID: e.UserID, Type: "link_spam",
			Severity: severityForOverage(int64(n), int64(maxLinks)),
			DedupKey: fmt.Sprintf("violation:link_spam:%d:%d:%s", e.GuildID, e.UserID, e.ID),
		}, true, nil
	}
}

// NewInviteSpamRule fires whenever a message contains a Discord invite
// link — many communities forbid unsolicited invites outright.
func NewInviteSpamRule() RuleFunc {
	return func(_ context.Context, e core.Event) (Violation, bool, error) {
		p, ok := messagePayload(e)
		if !ok || !inviteRe.MatchString(p.Content) {
			return Violation{}, false, nil
		}
		return Violation{
			GuildID: e.GuildID, UserID: e.UserID, Type: "invite_spam", Severity: 4,
			DedupKey: fmt.Sprintf("violation:invite_spam:%d:%d:%s", e.GuildID, e.UserID, e.ID),
		}, true, nil
	}
}

// NewEmojiSpamRule fires when a single message contains more than maxEmoji
// custom Discord emoji.
func NewEmojiSpamRule(maxEmoji int) RuleFunc {
	return func(_ context.Context, e core.Event) (Violation, bool, error) {
		p, ok := messagePayload(e)
		if !ok {
			return Violation{}, false, nil
		}
		n := len(emojiRe.FindAllString(p.Content, -1))
		if n <= maxEmoji {
			return Violation{}, false, nil
		}
		return Violation{
			GuildID: e.GuildID, UserID: e.UserID, Type: "emoji_spam",
			Severity: severityForOverage(int64(n), int64(maxEmoji)),
			DedupKey: fmt.Sprintf("violation:emoji_spam:%d:%d:%s", e.GuildID, e.UserID, e.ID),
		}, true, nil
	}
}

// NewRaidJoinRule detects an abnormal burst of joins in a short window —
// a raid indicator. Unlike the rules above, this is guild-scoped, not
// user-scoped: punishing the Nth joiner would be incorrect (they did
// nothing wrong individually). Callers must route this Violation to an
// alert/audit path, not to per-user escalation (see main.go wiring); a
// systemic response (invite lockdown, verification level bump) is out of
// scope until a dedicated Raid Response capability is built.
func NewRaidJoinRule(counter Counter, threshold int64, window time.Duration) RuleFunc {
	return func(ctx context.Context, e core.Event) (Violation, bool, error) {
		if e.GuildID == 0 {
			return Violation{}, false, nil
		}
		key := fmt.Sprintf("raid:join:%d", e.GuildID)
		n, err := counter.IncrementWindow(ctx, key, window)
		if err != nil {
			return Violation{}, false, fmt.Errorf("raid join counter: %w", err)
		}
		if n <= threshold {
			return Violation{}, false, nil
		}
		return Violation{
			GuildID: e.GuildID, UserID: e.UserID, Type: "raid_join_burst",
			Severity: 10,
			DedupKey: fmt.Sprintf("violation:raid_join_burst:%d:%s", e.GuildID, e.ID),
		}, true, nil
	}
}
