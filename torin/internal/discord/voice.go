package discord

import (
	"context"
	"fmt"

	"github.com/bwmarrin/discordgo"

	"github.com/torin/torin/internal/core"
	"github.com/torin/torin/internal/voicepanel"
)

// VoiceActions adapts a Session to internal/voice's DiscordVoice port.
type VoiceActions struct {
	s         *Session
	panelCtrl *voicepanel.Controller
}

// NewVoiceActions wraps an open Session for voice channel lifecycle calls.
func NewVoiceActions(s *Session) *VoiceActions { return &VoiceActions{s: s} }

// SetPanelController wires the voice management panel controller so that
// PostPanel can render the panel and register its per-channel handlers.
func (v *VoiceActions) SetPanelController(c *voicepanel.Controller) {
	v.panelCtrl = c
	v.s.RegisterComponentPrefix("torinvp:", func(ctx context.Context, ix *Interaction, cid string) error {
		return v.handleComponentPress(ctx, ix.GuildID(), cid, ix)
	})
	v.s.RegisterModalPrefix("torinvp:", func(ctx context.Context, ix *Interaction, cid string) error {
		return v.handleModalSubmit(ctx, ix.GuildID(), cid, ix)
	})
}

// ResolveDisplayName returns the member's effective display name in
// guildID: guild nickname, else global name, else username. This is the
// human-readable name used for temp voice channel titles (never the raw
// snowflake ID).
func (v *VoiceActions) ResolveDisplayName(_ context.Context, guildID, userID int64) (string, error) {
	mem, err := v.s.dg.State.Member(i64(guildID), i64(userID))
	if err != nil {
		mem, err = v.s.dg.GuildMember(i64(guildID), i64(userID))
		if err != nil {
			return "", fmt.Errorf("resolve member: %w", err)
		}
	}
	if mem.Nick != "" {
		return mem.Nick, nil
	}
	if mem.User != nil {
		if mem.User.GlobalName != "" {
			return mem.User.GlobalName, nil
		}
		if mem.User.Username != "" {
			return mem.User.Username, nil
		}
	}
	return "", nil
}

// RandomCommandSchema is the registered slash-command definition for /random.
func RandomCommandSchema() *discordgo.ApplicationCommand {
	return &discordgo.ApplicationCommand{
		Name:        "random",
		Description: "Прыгнуть в случайную доступную голосовую комнату",
	}
}

// CreateVoiceChannel creates a new voice channel, optionally under a
// parent category (parentCategoryID == 0 means no category).
func (v *VoiceActions) CreateVoiceChannel(_ context.Context, guildID, parentCategoryID int64, name string) (int64, error) {
	data := discordgo.GuildChannelCreateData{
		Name: name,
		Type: discordgo.ChannelTypeGuildVoice,
	}
	if parentCategoryID != 0 {
		data.ParentID = i64(parentCategoryID)
	}
	ch, err := v.s.dg.GuildChannelCreateComplex(i64(guildID), data)
	if err != nil {
		return 0, fmt.Errorf("create voice channel: %w", err)
	}
	return mustSnowflake(ch.ID), nil
}

// CreateChatChannel creates a "text in voice" chat channel associated with
// the new temp voice channel. Discord does not allow a text channel's
// parent to be a voice channel (CHANNEL_PARENT_INVALID_TYPE); "text in
// voice" chats are sibling text channels that share the voice channel's
// category parent AND its position, with an identical name. Discord then
// renders the chat nested inside the voice channel (not as a separate
// channel in the category list).
func (v *VoiceActions) CreateChatChannel(_ context.Context, guildID, voiceChannelID int64, name string) (int64, error) {
	var parent, pos int64
	vc, err := v.s.dg.State.Channel(i64(voiceChannelID))
	if err == nil {
		parent = mustSnowflake(vc.ParentID)
		pos = int64(vc.Position)
	}
	data := discordgo.GuildChannelCreateData{
		Name:     name,
		Type:     discordgo.ChannelTypeGuildText,
		Position: int(pos),
	}
	if parent != 0 {
		data.ParentID = i64(parent)
	}
	ch, err := v.s.dg.GuildChannelCreateComplex(i64(guildID), data)
	if err != nil {
		return 0, fmt.Errorf("create chat channel: %w", err)
	}
	return mustSnowflake(ch.ID), nil
}

// MoveMember moves userID into channelID within guildID's voice.
func (v *VoiceActions) MoveMember(_ context.Context, guildID, userID, channelID int64) error {
	ch := i64(channelID)
	return v.s.dg.GuildMemberMove(i64(guildID), i64(userID), &ch)
}

// DeleteChannel removes a voice channel.
func (v *VoiceActions) DeleteChannel(_ context.Context, channelID int64) error {
	_, err := v.s.dg.ChannelDelete(i64(channelID))
	return err
}

// ChannelMemberCount reports how many members currently sit in channelID,
// and whether the channel still exists (state absence is treated as
// "does not exist" — the caller should reconcile by dropping tracking).
func (v *VoiceActions) ChannelMemberCount(_ context.Context, guildID, channelID int64) (count int, exists bool, err error) {
	guild, err := v.s.dg.State.Guild(i64(guildID))
	if err != nil {
		return 0, false, nil // guild not cached: treat as unknown, not fatal
	}
	found := false
	for _, ch := range guild.Channels {
		if ch.ID == i64(channelID) {
			found = true
			break
		}
	}
	if !found {
		return 0, false, nil
	}
	for _, vs := range guild.VoiceStates {
		if vs.ChannelID == i64(channelID) {
			count++
		}
	}
	return count, true, nil
}

// UserVoiceChannel returns the voice channel snowflake that userID currently
// sits in within guildID, or 0 if they are not in voice.
func (v *VoiceActions) UserVoiceChannel(guildID, userID int64) (int64, error) {
	if guildID == 0 || userID == 0 {
		return 0, nil
	}
	if vs, err := v.s.dg.State.VoiceState(i64(guildID), i64(userID)); err == nil && vs != nil && vs.ChannelID != "" {
		return mustSnowflake(vs.ChannelID), nil
	}
	guild, err := v.s.dg.State.Guild(i64(guildID))
	if err != nil {
		return 0, err
	}
	for _, vs := range guild.VoiceStates {
		if mustSnowflake(vs.UserID) == userID && vs.ChannelID != "" {
			return mustSnowflake(vs.ChannelID), nil
		}
	}
	return 0, nil
}

// ListVoiceChannels lists every voice channel in guildID with current
// occupancy, for random-voice candidate selection.
func (v *VoiceActions) ListVoiceChannels(_ context.Context, guildID int64) ([]core.VoiceChannelInfo, error) {
	guild, err := v.s.dg.State.Guild(i64(guildID))
	if err != nil {
		return nil, fmt.Errorf("guild state unavailable: %w", err)
	}

	counts := make(map[string]int, len(guild.VoiceStates))
	for _, vs := range guild.VoiceStates {
		counts[vs.ChannelID]++
	}

	var out []core.VoiceChannelInfo
	for _, ch := range guild.Channels {
		if ch.Type != discordgo.ChannelTypeGuildVoice {
			continue
		}
		out = append(out, core.VoiceChannelInfo{
			ChannelID: mustSnowflake(ch.ID),
			UserLimit: ch.UserLimit,
			UserCount: counts[ch.ID],
		})
	}
	return out, nil
}
