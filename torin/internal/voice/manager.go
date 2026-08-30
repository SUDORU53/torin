// Package voice implements the Voice Manager (plan §26-28): join-to-create
// temporary channels, ownership tracking, random voice, autonomous
// cleanup of empty channels, and restart reconciliation against Discord's
// actual state. Permission customization per temp channel (owner-only
// controls) is deferred to the control-surface phase; this package
// delivers the core lifecycle.
package voice

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/torin/torin/internal/core"
	"github.com/torin/torin/internal/ratelimit"
	"github.com/torin/torin/internal/storage"
)

// DiscordVoice is the subset of Discord actions the Voice Manager needs.
// internal/discord.VoiceActions implements it.
type DiscordVoice interface {
	CreateVoiceChannel(ctx context.Context, guildID, parentCategoryID int64, name string) (channelID int64, err error)
	MoveMember(ctx context.Context, guildID, userID, channelID int64) error
	DeleteChannel(ctx context.Context, channelID int64) error
	ChannelMemberCount(ctx context.Context, guildID, channelID int64) (count int, exists bool, err error)
	ListVoiceChannels(ctx context.Context, guildID int64) ([]core.VoiceChannelInfo, error)
	// ResolveDisplayName returns the member's human-readable display name
	// (nickname/global name/username) used to title their temp channel.
	ResolveDisplayName(ctx context.Context, guildID, userID int64) (string, error)
	// PostPanel posts (and wires) the management panel into voiceChannelID's native chat.
	PostPanel(ctx context.Context, guildID, chatID, voiceChannelID int64, ownerName string) error
	// DeleteChannelAndChat deletes a temp voice channel and its linked chat.
	DeleteChannelAndChat(ctx context.Context, guildID, channelID, chatID int64) error
}

// Manager owns temp-voice lifecycle decisions. No Discord call happens
// without a corresponding, idempotent database update, so a crash between
// the two is always resolved by ReconcileGuild on the next GUILD_CREATE.
type Manager struct {
	repo    storage.VoiceRepository
	discord DiscordVoice
	log     *slog.Logger
}

// defaultNamingTemplate is used when a guild has not configured one. The
// {owner} token is replaced with the member's display name.
const defaultNamingTemplate = "Комната {owner}"

// New builds a Manager.
func New(repo storage.VoiceRepository, discord DiscordVoice, log *slog.Logger) *Manager {
	return &Manager{repo: repo, discord: discord, log: log.With(slog.String("component", "voice-manager"))}
}

// HandleVoiceState reacts to a normalized VOICE_STATE_UPDATE event: it
// creates a temp channel when a user joins the guild's "create" channel,
// and checks emptiness when a user leaves a tracked temp channel.
func (m *Manager) HandleVoiceState(ctx context.Context, e core.Event) error {
	p, ok := e.Payload.(core.VoiceStatePayload)
	if !ok || e.GuildID == 0 {
		return nil
	}

	cfg, err := m.repo.GetConfig(ctx, e.GuildID)
	switch {
	case errors.Is(err, core.ErrNotFound):
		cfg = nil // voice feature not configured; join-to-create is skipped below
	case err != nil:
		return fmt.Errorf("load voice config: %w", err)
	}

	if cfg != nil && cfg.CreateChannelID != nil && p.ChannelID == *cfg.CreateChannelID {
		if !ratelimit.Check(fmt.Sprintf("voice_create:%d", e.UserID), 5*time.Second) {
			m.log.Info("voice create ratelimited", slog.Int64("user", e.UserID))
			return nil
		}
		if err := m.createAndMove(ctx, e.GuildID, e.UserID, *cfg); err != nil {
			return fmt.Errorf("create temp voice: %w", err)
		}
	}

	if cfg != nil && cfg.RandomChannelID != nil && p.ChannelID == *cfg.RandomChannelID {
		if !ratelimit.Check(fmt.Sprintf("voice_random:%d", e.UserID), 5*time.Second) {
			m.log.Info("voice random ratelimited", slog.Int64("user", e.UserID))
			return nil
		}
		if err := m.RandomVoice(ctx, e.GuildID, e.UserID); err != nil {
			m.log.Warn("random voice failed", slog.Int64("user", e.UserID), slog.String("err", err.Error()))
		}
	}

	// Emptiness must be checked regardless of whether join-to-create is
	// still configured: a temp channel already tracked in the database
	// must still be cleaned up autonomously.
	if p.PreviousChannelID != 0 && p.PreviousChannelID != p.ChannelID {
		if err := m.checkEmpty(ctx, e.GuildID, p.PreviousChannelID); err != nil {
			m.log.Warn("empty-channel check failed",
				slog.Int64("channel_id", p.PreviousChannelID), slog.String("error", err.Error()))
		}
	}
	return nil
}

func (m *Manager) createAndMove(ctx context.Context, guildID, userID int64, cfg storage.VoiceConfiguration) error {
	displayName, err := m.discord.ResolveDisplayName(ctx, guildID, userID)
	if err != nil {
		// A name is cosmetic; fall back to the member id only if resolution
		// fails outright so the temp channel is still created.
		m.log.Warn("resolve display name for temp channel",
			slog.Int64("user_id", userID), slog.String("error", err.Error()))
		displayName = fmt.Sprintf("user-%d", userID)
	}
	if displayName == "" {
		displayName = fmt.Sprintf("user-%d", userID)
	}

	template := cfg.NamingTemplate
	if template == "" {
		template = defaultNamingTemplate
	}
	name := strings.ReplaceAll(template, "{owner}", displayName)

	var parent int64
	if cfg.HubCategoryID != nil {
		parent = *cfg.HubCategoryID
	}

	channelID, err := m.discord.CreateVoiceChannel(ctx, guildID, parent, name)
	if err != nil {
		return err
	}

	if err := m.discord.MoveMember(ctx, guildID, userID, channelID); err != nil {
		return err
	}

	if err := m.repo.CreateTempChannel(ctx, storage.TempVoiceChannel{
		ChannelID: channelID, GuildID: guildID, OwnerID: userID,
		Status: storage.VoiceActive, ChatChannelID: channelID,
	}); err != nil {
		return err
	}

	// Post panel directly into the voice channel's native chat.
	ownerPing := fmt.Sprintf("### <@%d>", userID)
	if err := m.discord.PostPanel(ctx, guildID, channelID, channelID, ownerPing); err != nil {
		m.log.Warn("post voice panel failed",
			slog.Int64("channel_id", channelID), slog.String("error", err.Error()))
	}
	return nil
}

func (m *Manager) checkEmpty(ctx context.Context, guildID, channelID int64) error {
	tc, err := m.repo.GetTempChannel(ctx, channelID)
	if errors.Is(err, core.ErrNotFound) {
		return nil // not a tracked temp channel; nothing to do
	}
	if err != nil {
		return err
	}

	count, exists, err := m.discord.ChannelMemberCount(ctx, guildID, channelID)
	if err != nil {
		return err
	}
	if !exists {
		return m.repo.DeleteTempChannel(ctx, channelID)
	}
	if count == 0 {
		// Channel is now empty: delete it (and its linked chat + panel)
		// right away so a temp voice channel never lingers after its last
		// member leaves.
		return m.removeChannel(ctx, *tc)
	}
	if tc.Status == storage.VoiceEmpty {
		return m.repo.MarkActive(ctx, channelID) // someone rejoined
	}
	return nil
}

// removeChannel deletes the temp voice channel (and its linked chat), then
// drops the tracking row. Called when a channel is abandoned or swept.
func (m *Manager) removeChannel(ctx context.Context, tc storage.TempVoiceChannel) error {
	if err := m.discord.DeleteChannelAndChat(ctx, tc.GuildID, tc.ChannelID, tc.ChatChannelID); err != nil {
		m.log.Warn("remove: delete channel failed",
			slog.Int64("channel_id", tc.ChannelID), slog.String("error", err.Error()))
		return err
	}
	if err := m.repo.DeleteTempChannel(ctx, tc.ChannelID); err != nil {
		m.log.Warn("remove: delete tracking failed",
			slog.Int64("channel_id", tc.ChannelID), slog.String("error", err.Error()))
		return err
	}
	return nil
}

// SweepEmptyChannels deletes temp channels that have been empty longer
// than their guild's configured grace period. Returns the count removed.
// This is a safety net for channels that were not caught by a
// VOICE_STATE_UPDATE leave event (e.g. a restart gap); empty channels are
// normally removed immediately by checkEmpty.
func (m *Manager) SweepEmptyChannels(ctx context.Context) (int, error) {
	empties, err := m.repo.ListEmpty(ctx)
	if err != nil {
		return 0, err
	}

	removed := 0
	for _, tc := range empties {
		cfg, err := m.repo.GetConfig(ctx, tc.GuildID)
		if err != nil {
			m.log.Warn("sweep: load config failed",
				slog.Int64("guild_id", tc.GuildID), slog.String("error", err.Error()))
			continue
		}
		if tc.LastEmptyAt == nil || time.Since(*tc.LastEmptyAt) < cfg.GracePeriod {
			continue
		}
		if err := m.removeChannel(ctx, tc); err != nil {
			m.log.Warn("sweep: remove channel failed",
				slog.Int64("channel_id", tc.ChannelID), slog.String("error", err.Error()))
			continue
		}
		removed++
	}
	return removed, nil
}

// RandomVoice moves userID into a random voice channel in guildID that
// still has capacity. Returns core.ErrNotFound if none qualify (plan §27:
// never pick a channel without checking its state first).
func (m *Manager) RandomVoice(ctx context.Context, guildID, userID int64) error {
	channels, err := m.discord.ListVoiceChannels(ctx, guildID)
	if err != nil {
		return err
	}

	var candidates []core.VoiceChannelInfo
	for _, c := range channels {
		if c.UserLimit == 0 || c.UserCount < c.UserLimit {
			candidates = append(candidates, c)
		}
	}
	if len(candidates) == 0 {
		return core.ErrNotFound
	}

	pick := candidates[rand.IntN(len(candidates))]
	return m.discord.MoveMember(ctx, guildID, userID, pick.ChannelID)
}

// ReconcileGuild diffs TORIN's tracked temp channels against Discord's
// actual state after a restart (plan §26: "сверять состояние TORIN с
// фактическим состоянием Discord"). Call this on GUILD_CREATE, which
// Discord sends for every guild on (re)connect.
func (m *Manager) ReconcileGuild(ctx context.Context, guildID int64) error {
	tracked, err := m.repo.ListTracked(ctx, guildID)
	if err != nil {
		return fmt.Errorf("list tracked channels: %w", err)
	}

	for _, tc := range tracked {
		count, exists, err := m.discord.ChannelMemberCount(ctx, guildID, tc.ChannelID)
		if err != nil {
			m.log.Warn("reconcile: member count failed",
				slog.Int64("channel_id", tc.ChannelID), slog.String("error", err.Error()))
			continue
		}
		switch {
		case !exists:
			if err := m.repo.DeleteTempChannel(ctx, tc.ChannelID); err != nil {
				m.log.Warn("reconcile: drop stale tracking failed",
					slog.Int64("channel_id", tc.ChannelID), slog.String("error", err.Error()))
			}
		case count == 0 && tc.Status != storage.VoiceEmpty:
			if err := m.repo.MarkEmpty(ctx, tc.ChannelID, time.Now().UTC()); err != nil {
				m.log.Warn("reconcile: mark empty failed", slog.String("error", err.Error()))
			}
		case count > 0 && tc.Status == storage.VoiceEmpty:
			if err := m.repo.MarkActive(ctx, tc.ChannelID); err != nil {
				m.log.Warn("reconcile: mark active failed", slog.String("error", err.Error()))
			}
		}
	}
	return nil
}
