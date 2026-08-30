package discord

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// CommandHandler processes a slash command. Returning an error causes a
// generic failure reply to be sent and the error to be logged — commands
// never fail silently (plan §42).
type CommandHandler func(ctx context.Context, ix *Interaction) error

// ComponentHandler processes a button (or other message component) press.
// customID is the interaction's custom_id; the panel controller may encode
// context (e.g. the voice channel id) into it.
type ComponentHandler func(ctx context.Context, ix *Interaction, customID string) error

// ModalHandler processes a modal submit. customID is the modal's custom_id
// (which may encode context); text inputs are read via ix.ModalInput.
type ModalHandler func(ctx context.Context, ix *Interaction, customID string) error

// Interaction is a transport-safe handle for responding to a slash
// command, button press, or modal submit without leaking discordgo types
// into business logic packages.
type Interaction struct {
	dg *discordgo.Session
	ic *discordgo.InteractionCreate
}

// Name returns the invoked command name.
func (ix *Interaction) Name() string { return ix.ic.ApplicationCommandData().Name }

// GuildID returns the originating guild snowflake (0 for DMs).
func (ix *Interaction) GuildID() int64 { return mustSnowflake(ix.ic.GuildID) }

// ChannelID returns the channel the interaction occurred in.
func (ix *Interaction) ChannelID() int64 { return mustSnowflake(ix.ic.ChannelID) }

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

// ComponentID returns the custom_id of a pressed message component.
func (ix *Interaction) ComponentID() string {
	return ix.ic.MessageComponentData().CustomID
}

// Permissions returns the invoking member's total resolved permissions in
// the originating channel, as computed and supplied by Discord in the
// interaction payload. This is authoritative and includes role overlaps,
// channel overwrites, and Administrator; it is 0 for DM invocations or when
// the member payload is absent. Callers must not trust a REST-fetched
// member's Permissions field, which Discord leaves unset outside an
// interaction (see internal/discord/setup.go).
func (ix *Interaction) Permissions() int64 {
	if ix.ic == nil || ix.ic.Interaction == nil || ix.ic.Member == nil {
		return 0
	}
	return ix.ic.Member.Permissions
}

// HasPermission reports whether the invoking member holds every bit in want.
func (ix *Interaction) HasPermission(want int64) bool {
	return ix.Permissions()&want == want
}

// MemberPresent reports whether the interaction carried a guild member
// payload (useful for diagnosing permission-resolution issues on /setup).
func (ix *Interaction) MemberPresent() bool {
	return ix.ic != nil && ix.ic.Member != nil
}

// ModalInput returns the value of a text input supplied in a modal submit,
// or "" (and false) if no such input was present.
func (ix *Interaction) ModalInput(customID string) (string, bool) {
	data := ix.ic.ModalSubmitData()
	for _, row := range data.Components {
		ac, ok := row.(*discordgo.ActionsRow)
		if !ok {
			continue
		}
		for _, c := range ac.Components {
			ti, ok := c.(*discordgo.TextInput)
			if !ok {
				continue
			}
			if ti.CustomID == customID {
				return ti.Value, true
			}
		}
	}
	return "", false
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

// Ack acknowledges a component press without sending a visible message.
// Call before UpdateMessage so Discord does not time the interaction out.
func (ix *Interaction) Ack() error {
	return ix.dg.InteractionRespond(ix.ic.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseDeferredMessageUpdate,
	})
}

// ShowModal responds to an interaction by opening a modal dialog for the
// user, so a button can request text input (name, limit, target user, etc.).
func (ix *Interaction) ShowModal(customID, title string, inputs ...*discordgo.TextInput) error {
	rows := make([]discordgo.MessageComponent, 0, len(inputs))
	for i := range inputs {
		row := &discordgo.ActionsRow{Components: []discordgo.MessageComponent{inputs[i]}}
		rows = append(rows, row)
	}
	return ix.dg.InteractionRespond(ix.ic.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseModal,
		Data: &discordgo.InteractionResponseData{
			CustomID:   customID,
			Title:      title,
			Components: rows,
		},
	})
}

// UpdateMessage edits the original message that carried the pressed button
// (or the last message the bot sent in this interaction) so the panel can
// reflect the new state (e.g. renamed channel, toggled privacy).
func (ix *Interaction) UpdateMessage(content string, components []discordgo.MessageComponent) error {
	if _, err := ix.dg.InteractionResponseEdit(ix.ic.Interaction, &discordgo.WebhookEdit{
		Content:    &content,
		Components: &components,
	}); err != nil {
		return fmt.Errorf("edit interaction message: %w", err)
	}
	return nil
}

// UpdateMessageV2 edits the pressed message's Components V2 tree in place.
// Only components are sent (never embeds/content) so the message keeps its
// V2 mode while the panel reflects the new state.
func (ix *Interaction) UpdateMessageV2(components []discordgo.MessageComponent) error {
	if _, err := ix.dg.InteractionResponseEdit(ix.ic.Interaction, &discordgo.WebhookEdit{
		Components: &components,
	}); err != nil {
		return fmt.Errorf("edit interaction components v2: %w", err)
	}
	return nil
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

// RegisterComponent attaches a handler for a message-component custom_id.
// The custom_id may be a static prefix + separator + payload (e.g. an
// encoded channel snowflake); the handler decides how to parse it.
func (s *Session) RegisterComponent(customID string, h ComponentHandler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.components == nil {
		s.components = make(map[string]ComponentHandler)
	}
	s.components[customID] = h
}

// RegisterModal attaches a handler for a modal-submit custom_id.
func (s *Session) RegisterModal(customID string, h ModalHandler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.modals == nil {
		s.modals = make(map[string]ModalHandler)
	}
	s.modals[customID] = h
}

// RegisterComponentPrefix attaches a fallback handler for message components
// whose custom_id begins with prefix.
func (s *Session) RegisterComponentPrefix(prefix string, h ComponentHandler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.componentPrefixes == nil {
		s.componentPrefixes = make(map[string]ComponentHandler)
	}
	s.componentPrefixes[prefix] = h
}

// RegisterModalPrefix attaches a fallback handler for modal submissions
// whose custom_id begins with prefix.
func (s *Session) RegisterModalPrefix(prefix string, h ModalHandler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.modalPrefixes == nil {
		s.modalPrefixes = make(map[string]ModalHandler)
	}
	s.modalPrefixes[prefix] = h
}

// dispatchInteraction is the single entry point for all interaction types
// (slash commands, button presses, modal submits) and routes them to the
// registered handlers.
func (s *Session) dispatchInteraction(ic *discordgo.InteractionCreate) {
	if ic == nil || ic.Interaction == nil {
		return
	}
	ix := &Interaction{dg: s.dg, ic: ic}

	s.ctxMu.RLock()
	ctx := s.ctx
	s.ctxMu.RUnlock()

	switch ic.Type {
	case discordgo.InteractionApplicationCommand:
		name := ic.ApplicationCommandData().Name
		s.mu.RLock()
		h, ok := s.commands[name]
		s.mu.RUnlock()
		if !ok {
			s.log.Warn("unregistered slash command invoked", slog.String("command", name))
			_ = ix.Reply("Эта команда сейчас недоступна.")
			return
		}
		s.runHandler(ctx, ix, func() error { return h(ctx, ix) })

	case discordgo.InteractionMessageComponent:
		customID := ic.MessageComponentData().CustomID
		s.mu.RLock()
		h, ok := s.components[customID]
		if !ok {
			for prefix, ph := range s.componentPrefixes {
				if strings.HasPrefix(customID, prefix) {
					h = ph
					ok = true
					break
				}
			}
		}
		s.mu.RUnlock()
		if !ok {
			s.log.Warn("unregistered component pressed", slog.String("custom_id", customID))
			_ = ix.Reply("Эта кнопка сейчас недоступна.")
			return
		}
		s.runHandler(ctx, ix, func() error { return h(ctx, ix, customID) })

	case discordgo.InteractionModalSubmit:
		customID := ic.ModalSubmitData().CustomID
		s.mu.RLock()
		h, ok := s.modals[customID]
		if !ok {
			for prefix, ph := range s.modalPrefixes {
				if strings.HasPrefix(customID, prefix) {
					h = ph
					ok = true
					break
				}
			}
		}
		s.mu.RUnlock()
		if h == nil || !ok {
			s.log.Warn("unregistered modal submitted", slog.String("custom_id", customID))
			// Always ack a modal payload so the dialog closes.
			_ = ix.Ack()
			return
		}
		s.runHandler(ctx, ix, func() error { return h(ctx, ix, customID) })
	}
}

func (s *Session) runHandler(ctx context.Context, ix *Interaction, fn func() error) {
	defer func() {
		if r := recover(); r != nil {
			s.log.Error("panic in interaction handler", slog.Any("recover", r))
			_ = ix.Reply("Произошла ошибка при выполнении действия.")
		}
	}()
	if err := fn(); err != nil {
		s.log.Error("interaction handler failed", slog.String("error", err.Error()))
		_ = ix.Reply("Что-то пошло не так.")
	}
}
