package discord

import (
	"context"
	"fmt"

	"github.com/bwmarrin/discordgo"

	"github.com/torin/torin/internal/core"
)

// VoiceActions adapts a Session to internal/voice's DiscordVoice port.
type VoiceActions struct{ s *Session }

// NewVoiceActions wraps an open Session for voice channel lifecycle calls.
func NewVoiceActions(s *Session) *VoiceActions { return &VoiceActions{s: s} }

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
