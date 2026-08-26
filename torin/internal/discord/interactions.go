package discord

import (
	"context"
	"log/slog"

	"github.com/bwmarrin/discordgo"
)

// CommandHandler processes a slash command. Returning an error causes a
// generic failure reply to be sent and the error to be logged — commands
// never fail silently (plan §42).
type CommandHandler func(ctx context.Context, ix *Interaction) error

// Interaction is a transport-safe handle for responding to a slash
// command without leaking discordgo types into business logic packages.
type Interaction struct {
	dg *discordgo.Session
	ic *discordgo.InteractionCreate
}

// Name returns the invoked command name.
func (ix *Interaction) Name() string {
	return ix.ic.ApplicationCommandData().Name
}

// GuildID returns the originating guild snowflake (0 for DMs).
func (ix *Interaction) GuildID() int64 { return mustSnowflake(ix.ic.GuildID) }

// UserID returns the invoking user's snowflake, whether invoked in a
// guild (Member) or a DM (User).
func (ix *Interaction) UserID() int64 {
	if ix.ic.Member != nil && ix.ic.Member.User != nil {
		return mustSnowflake(ix.ic.Member.User.ID)
	}
	if ix.ic.User != nil {
		return mustSnowflake(ix.ic.User.ID)
	}
	return 0
}

// StringOption returns the string value of a named command option, or ""
// if absent — admin command implementations validate presence themselves.
func (ix *Interaction) StringOption(name string) string {
	for _, opt := range ix.ic.ApplicationCommandData().Options {
		if opt.Name == name {
			return opt.StringValue()
		}
	}
	return ""
}

// Reply sends an ephemeral text response, visible only to the invoker.
func (ix *Interaction) Reply(content string) error {
	return ix.dg.InteractionRespond(ix.ic.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Content: content,
			Flags:   discordgo.MessageFlagsEphemeral,
		},
	})
}

// RegisterCommand attaches a handler for a named slash command. Registering
// the command's schema with Discord (ApplicationCommandCreate) is done by
// the caller — this only wires local dispatch.
func (s *Session) RegisterCommand(name string, h CommandHandler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.commands == nil {
		s.commands = make(map[string]CommandHandler)
	}
	s.commands[name] = h
}

func (s *Session) dispatchInteraction(ic *discordgo.InteractionCreate) {
	if ic.Type != discordgo.InteractionApplicationCommand {
		return
	}
	name := ic.ApplicationCommandData().Name

	s.mu.RLock()
	h, ok := s.commands[name]
	s.mu.RUnlock()

	ix := &Interaction{dg: s.dg, ic: ic}

	if !ok {
		s.log.Warn("unregistered slash command invoked", slog.String("command", name))
		_ = ix.Reply("This command is not available right now.")
		return
	}

	s.ctxMu.RLock()
	ctx := s.ctx
	s.ctxMu.RUnlock()

	if err := h(ctx, ix); err != nil {
		s.log.Error("command handler failed",
			slog.String("command", name), slog.String("error", err.Error()))
		_ = ix.Reply("Something went wrong executing that command.")
	}
}
