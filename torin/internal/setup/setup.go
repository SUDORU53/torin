// Package setup implements the `/setup` slash command: TORIN's one-shot
// server bootstrap. It materializes the Discord-side scaffolding the bot
// needs (a TORIN category, a private moderation log channel, and a
// "join-to-create" voice hub) and records their IDs in the guild's
// persisted configuration so the rest of the platform can use them.
//
// The package owns no Discord types — it depends only on the GuildActions
// port (implemented in internal/discord) and the storage repositories, so
// the orchestration is unit-testable without a live Gateway (ADR-017).
package setup

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/torin/torin/internal/storage"
)

// ErrNotAuthorized is returned when the invoking user lacks permission to
// bootstrap the server (must be guild owner or hold Manage Guild).
var ErrNotAuthorized = errors.New("setup: not authorized (require Manage Guild or owner)")

// GuildActions is the Discord-side capability set the setup flow needs.
// internal/discord.GuildActions satisfies it.
type GuildActions interface {
	// CreateCategory makes a top-level category and returns its snowflake.
	CreateCategory(guildID int64, name string) (categoryID int64, err error)
	// CreateTextChannel makes a text channel under parentID (0 = top-level).
	CreateTextChannel(guildID, parentID int64, name string) (channelID int64, err error)
	// CreateVoiceChannel makes a voice channel under parentID.
	CreateVoiceChannel(guildID, parentID int64, name string) (channelID int64, err error)
	// SetChannelPrivate denies @everyone the View Channel permission.
	SetChannelPrivate(channelID, everyoneRoleID int64) error
	// EveryoneRoleID returns the guild's @everyone role snowflake (== guildID).
	EveryoneRoleID(guildID int64) (int64, error)
	// HasManageGuild reports whether userID may administrate guildID.
	HasManageGuild(guildID, userID int64) (bool, error)
}

// SettingsStore persists guild configuration touched by setup.
type SettingsStore interface {
	UpdateModLogChannel(ctx context.Context, guildID, channelID int64) error
}

// VoiceStore persists the temp-voice configuration touched by setup.
type VoiceStore interface {
	UpsertConfig(ctx context.Context, cfg storage.VoiceConfiguration) error
}

// Service runs the server bootstrap flow.
type Service struct {
	actions  GuildActions
	settings SettingsStore
	voice    VoiceStore
	log      *slog.Logger
}

// New builds a setup Service.
func New(actions GuildActions, settings SettingsStore, voice VoiceStore, log *slog.Logger) *Service {
	return &Service{actions: actions, settings: settings, voice: voice, log: log}
}

// Result summarizes what /setup created.
type Result struct {
	CategoryID   int64
	ModLogChanID int64
	VoiceHubID   int64
}

// Run bootstraps guildID on behalf of userID. It is idempotent in effect:
// re-running recreates the scaffolding and overwrites the stored IDs (the
// previous channels are left in place; TORIN tracks only the latest IDs).
func (s *Service) Run(ctx context.Context, guildID, userID int64) (*Result, error) {
	ok, err := s.actions.HasManageGuild(guildID, userID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrNotAuthorized
	}

	cat, err := s.actions.CreateCategory(guildID, "TORIN")
	if err != nil {
		return nil, err
	}

	modLog, err := s.actions.CreateTextChannel(guildID, cat, "torin-mod-log")
	if err != nil {
		return nil, err
	}
	everyone, err := s.actions.EveryoneRoleID(guildID)
	if err != nil {
		return nil, err
	}
	if err := s.actions.SetChannelPrivate(modLog, everyone); err != nil {
		return nil, err
	}

	voiceHub, err := s.actions.CreateVoiceChannel(guildID, cat, "➕ ┊ Join to Create")
	if err != nil {
		return nil, err
	}

	randomVoice, err := s.actions.CreateVoiceChannel(guildID, cat, "🔀・Случайная・🔀")
	if err != nil {
		return nil, err
	}

	if err := s.settings.UpdateModLogChannel(ctx, guildID, modLog); err != nil {
		return nil, err
	}
	if err := s.voice.UpsertConfig(ctx, storage.VoiceConfiguration{
		GuildID:         guildID,
		HubCategoryID:   &cat,
		CreateChannelID: &voiceHub,
		RandomChannelID: &randomVoice,
		NamingTemplate:  "Комната {owner}",
		RandomEnabled:   true,
		GracePeriod:     5 * time.Minute,
	}); err != nil {
		return nil, err
	}

	if s.log != nil {
		s.log.Info("server setup complete",
			slog.Int64("guild_id", guildID),
			slog.Int64("category_id", cat),
			slog.Int64("mod_log_channel_id", modLog),
			slog.Int64("voice_hub_id", voiceHub))
	}

	return &Result{CategoryID: cat, ModLogChanID: modLog, VoiceHubID: voiceHub}, nil
}
