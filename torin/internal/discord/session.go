// Package discord is TORIN's transport boundary to the Discord Gateway and
// REST API. It contains NO business logic (architecture.md §3): its only
// responsibilities are connecting, reconnecting, and translating Discord
// payloads into normalized core.Event values plus a slash-command
// dispatch surface.
package discord

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/torin/torin/internal/core"
	"github.com/torin/torin/internal/health"
)

// isDisallowedIntentsError detects Discord Gateway close code 4014,
// returned when the application requests privileged intents that have
// not been enabled in the Developer Portal.
func isDisallowedIntentsError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "4014")
}

// RequiredIntents lists the gateway intents needed to observe the events
// in requirements.md FR-1. GuildMembers and MessageContent are privileged
// intents that must be toggled on for the application in the Discord
// Developer Portal — the one manual step this platform cannot automate
// away (plan §4 acknowledges platform-level constraints).
const RequiredIntents = discordgo.IntentsGuilds |
	discordgo.IntentsGuildMembers |
	discordgo.IntentsGuildBans |
	discordgo.IntentsGuildVoiceStates |
	discordgo.IntentsGuildMessages |
	discordgo.IntentsMessageContent |
	discordgo.IntentsGuildMessageReactions

// readyTimeout bounds how long Open waits for the Gateway handshake.
const readyTimeout = 30 * time.Second

// Handler receives normalized events emitted off the Gateway. In Phase 3
// this is a direct callback; Phase 4 replaces the callback with the Event
// Engine's bounded, backpressured ingestion path without changing this
// package's public surface.
type Handler func(ctx context.Context, e core.Event)

// Session wraps discordgo with lifecycle management and normalization.
type Session struct {
	dg      *discordgo.Session
	log     *slog.Logger
	handler Handler

	readyOnce sync.Once
	ready     chan struct{}

	mu       sync.RWMutex
	commands map[string]CommandHandler
	// components routes message-component (button) presses; modals routes
	// modal-submit responses. Keys are custom_ids.
	components        map[string]ComponentHandler
	componentPrefixes map[string]ComponentHandler
	modals            map[string]ModalHandler
	modalPrefixes     map[string]ModalHandler

	ctxMu sync.RWMutex
	ctx   context.Context
}

// New creates a session bound to token. It does not connect until Open.
func New(token string, log *slog.Logger, handler Handler) (*Session, error) {
	dg, err := discordgo.New("Bot " + token)
	if err != nil {
		return nil, fmt.Errorf("create discord session: %w", err)
	}
	dg.Identify.Intents = RequiredIntents

	s := &Session{
		dg:      dg,
		log:     log.With(slog.String("component", "discord")),
		handler: handler,
		ready:   make(chan struct{}),
		ctx:     context.Background(),
	}
	s.registerHandlers()
	return s, nil
}

// Open connects to the Gateway and blocks until READY or ctx/timeout.
// Once open, discordgo manages heartbeats, resume and reconnect
// internally (self-healing, architecture.md §24).
func (s *Session) Open(ctx context.Context) error {
	s.ctxMu.Lock()
	s.ctx = ctx
	s.ctxMu.Unlock()

	if err := s.dg.Open(); err != nil {
		if isDisallowedIntentsError(err) {
			return fmt.Errorf(
				"open discord gateway: %w — enable Server Members Intent and "+
					"Message Content Intent for this application at "+
					"https://discord.com/developers/applications (Bot → "+
					"Privileged Gateway Intents); this is the one manual "+
					"step TORIN cannot automate (docs/requirements.md FR-1)",
				err)
		}
		return fmt.Errorf("open discord gateway: %w", err)
	}

	select {
	case <-s.ready:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(readyTimeout):
		return fmt.Errorf("discord: timed out waiting for READY after %s", readyTimeout)
	}
}

// Close disconnects gracefully (shutdown sequence step, architecture.md §8).
func (s *Session) Close() error {
	s.log.Info("closing discord session")
	return s.dg.Close()
}

// BotUserID returns the authenticated bot's snowflake once READY.
func (s *Session) BotUserID() int64 {
	if s.dg.State == nil || s.dg.State.User == nil {
		return 0
	}
	return mustSnowflake(s.dg.State.User.ID)
}

// Checker reports Gateway connectivity for the health registry.
func (s *Session) Checker() health.Checker {
	return func(context.Context) health.Status {
		select {
		case <-s.ready:
		default:
			return health.StatusFail
		}
		if s.dg.State == nil || s.dg.State.User == nil {
			return health.StatusDegraded
		}
		return health.StatusOK
	}
}

// AuthorizeManageGuild reports whether the invoking interaction member is
// allowed to run guild-management actions. It passes if:
//   - Discord's interaction-payload permissions already include
//     Administrator or Manage Guild (authoritative), OR
//   - any role the member holds (from the interaction payload) carries
//     Administrator or Manage Guild in the cached guild role table.
//
// The role fallback guards against interaction payloads whose resolved
// Permissions bitmask arrives as 0, which would otherwise false-reject a
// legitimate admin (the original /setup bug).
func (s *Session) AuthorizeManageGuild(ix *Interaction) bool {
	if ix == nil || ix.ic == nil {
		return false
	}
	const manageBits = discordgo.PermissionAdministrator | discordgo.PermissionManageGuild
	if perms := ix.Permissions(); perms&manageBits != 0 {
		return true
	}
	if ix.ic.Member == nil || ix.ic.GuildID == "" {
		return false
	}
	for _, roleID := range ix.ic.Member.Roles {
		role, err := s.dg.State.Role(ix.ic.GuildID, roleID)
		if err != nil {
			continue
		}
		if role.Permissions&manageBits != 0 {
			return true
		}
	}
	return false
}

// emit forwards a normalized event to the registered handler, recovering
// from panics so one bad handler cannot take down the Gateway connection
// (bounded blast radius, architecture.md §4).
func (s *Session) emit(e core.Event) {
	if s.handler == nil {
		return
	}
	s.ctxMu.RLock()
	ctx := s.ctx
	s.ctxMu.RUnlock()

	defer func() {
		if r := recover(); r != nil {
			s.log.Error("panic in event handler",
				slog.Any("recover", r), slog.String("event_type", string(e.Type)))
		}
	}()
	s.handler(ctx, e)
}
