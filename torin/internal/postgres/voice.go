package postgres

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/torin/torin/internal/storage"
)

// VoiceRepo implements storage.VoiceRepository.
type VoiceRepo struct{ pool *Pool }

const voiceConfigColumns = `
guild_id, hub_category_id, create_channel_id, random_channel_id, naming_template, random_enabled, grace_period`

func scanVoiceConfig(row pgx.Row) (*storage.VoiceConfiguration, error) {
	var (
		c     storage.VoiceConfiguration
		grace time.Duration
	)
	err := row.Scan(&c.GuildID, &c.HubCategoryID, &c.CreateChannelID, &c.RandomChannelID,
		&c.NamingTemplate, &c.RandomEnabled, &grace)
	if err != nil {
		return nil, mapErr(err)
	}
	c.GracePeriod = grace
	return &c, nil
}

// GetConfig returns the guild's voice configuration or core.ErrNotFound.
func (r *VoiceRepo) GetConfig(ctx context.Context, guildID int64) (*storage.VoiceConfiguration, error) {
	return scanVoiceConfig(r.pool.QueryRow(ctx,
		`SELECT `+voiceConfigColumns+` FROM voice_configuration WHERE guild_id = $1`, guildID))
}

// UpsertConfig creates or updates the guild's voice configuration.
func (r *VoiceRepo) UpsertConfig(ctx context.Context, cfg storage.VoiceConfiguration) error {
	if err := ensureGuild(ctx, r.pool, cfg.GuildID, ""); err != nil {
		return err
	}
	_, err := r.pool.Exec(ctx, `
INSERT INTO voice_configuration (guild_id, hub_category_id, create_channel_id, random_channel_id, naming_template, random_enabled, grace_period)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (guild_id) DO UPDATE
SET hub_category_id = EXCLUDED.hub_category_id,
    create_channel_id = EXCLUDED.create_channel_id,
    random_channel_id = EXCLUDED.random_channel_id,
    naming_template = EXCLUDED.naming_template,
    random_enabled = EXCLUDED.random_enabled,
    grace_period = EXCLUDED.grace_period,
    updated_at = now()
`, cfg.GuildID, cfg.HubCategoryID, cfg.CreateChannelID, cfg.RandomChannelID, cfg.NamingTemplate, cfg.RandomEnabled, cfg.GracePeriod)
	return err
}

// nullableInt64 returns a nil pointer (NULL) for a zero value, or a pointer
// to the value otherwise. pgx v5 encodes *int64 as NULL when nil.
func nullableInt64(v int64) *int64 {
	if v == 0 {
		return nil
	}
	return &v
}

const tempVoiceColumns = `channel_id, guild_id, owner_id, status, created_at, last_empty_at, chat_channel_id`

// scanner abstracts both pgx.Row (single) and pgx.Rows (iterator) Scan so a
// single field-decoding helper can back both scanTempVoice and
// collectTempVoice.
type scanner interface{ Scan(dest ...any) error }

// scanTempVoiceFields decodes one temp-voice row. chat_channel_id is
// nullable (rows created before the migration); NULL maps to 0.
func scanTempVoiceFields(s scanner) (*storage.TempVoiceChannel, error) {
	var (
		tc     storage.TempVoiceChannel
		status string
		chat   *int64
	)
	if err := s.Scan(&tc.ChannelID, &tc.GuildID, &tc.OwnerID, &status, &tc.CreatedAt, &tc.LastEmptyAt, &chat); err != nil {
		return nil, err
	}
	if chat != nil {
		tc.ChatChannelID = *chat
	}
	tc.Status = storage.TempVoiceStatus(status)
	return &tc, nil
}

func scanTempVoice(row pgx.Row) (*storage.TempVoiceChannel, error) {
	tc, err := scanTempVoiceFields(row)
	if err != nil {
		return nil, mapErr(err)
	}
	return tc, nil
}

// CreateTempChannel records a newly created temp voice channel.
func (r *VoiceRepo) CreateTempChannel(ctx context.Context, tc storage.TempVoiceChannel) error {
	status := tc.Status
	if status == "" {
		status = storage.VoiceActive
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }() // no-op after Commit

	if err := ensureGuild(ctx, tx, tc.GuildID, ""); err != nil {
		return err
	}
	if err := ensureUser(ctx, tx, tc.OwnerID, "voice-member"); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
INSERT INTO temp_voice_channels (channel_id, guild_id, owner_id, status, chat_channel_id)
VALUES ($1, $2, $3, $4, $5)
`, tc.ChannelID, tc.GuildID, tc.OwnerID, string(status), nullableInt64(tc.ChatChannelID))
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// GetTempChannel returns the tracked channel or core.ErrNotFound.
func (r *VoiceRepo) GetTempChannel(ctx context.Context, channelID int64) (*storage.TempVoiceChannel, error) {
	return scanTempVoice(r.pool.QueryRow(ctx,
		`SELECT `+tempVoiceColumns+` FROM temp_voice_channels WHERE channel_id = $1`, channelID))
}

// ListTracked returns every non-deleted temp channel for a guild — the
// baseline for restart reconciliation against Discord's actual state.
func (r *VoiceRepo) ListTracked(ctx context.Context, guildID int64) ([]storage.TempVoiceChannel, error) {
	rows, err := r.pool.Query(ctx,
		`SELECT `+tempVoiceColumns+` FROM temp_voice_channels WHERE guild_id = $1 AND status <> 'deleted'`,
		guildID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return collectTempVoice(rows)
}

// ListEmpty returns every channel currently marked empty, across all
// guilds — the input to the cleanup sweep (grace period is evaluated by
// the caller per-guild since it is a guild setting).
func (r *VoiceRepo) ListEmpty(ctx context.Context) ([]storage.TempVoiceChannel, error) {
	rows, err := r.pool.Query(ctx,
		`SELECT `+tempVoiceColumns+` FROM temp_voice_channels WHERE status = 'empty'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return collectTempVoice(rows)
}

func collectTempVoice(rows pgx.Rows) ([]storage.TempVoiceChannel, error) {
	var out []storage.TempVoiceChannel
	for rows.Next() {
		tc, err := scanTempVoiceFields(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *tc)
	}
	return out, rows.Err()
}

// MarkEmpty records that a channel has zero members as of at (grace-period
// clock start).
func (r *VoiceRepo) MarkEmpty(ctx context.Context, channelID int64, at time.Time) error {
	_, err := r.pool.Exec(ctx,
		`UPDATE temp_voice_channels SET status = 'empty', last_empty_at = $2 WHERE channel_id = $1`,
		channelID, at)
	return err
}

// MarkActive clears empty status (someone rejoined during the grace period).
func (r *VoiceRepo) MarkActive(ctx context.Context, channelID int64) error {
	_, err := r.pool.Exec(ctx,
		`UPDATE temp_voice_channels SET status = 'active', last_empty_at = NULL WHERE channel_id = $1`,
		channelID)
	return err
}

// UpdateOwner reassigns ownership of a temp voice channel.
func (r *VoiceRepo) UpdateOwner(ctx context.Context, channelID, ownerID int64) error {
	if err := ensureUser(ctx, r.pool, ownerID, "voice-panel-target"); err != nil {
		return err
	}
	_, err := r.pool.Exec(ctx,
		`UPDATE temp_voice_channels SET owner_id = $2 WHERE channel_id = $1`,
		channelID, ownerID)
	return err
}

// DeleteTempChannel removes tracking for a channel that no longer exists
// (deleted on Discord or by the cleanup sweep).
func (r *VoiceRepo) DeleteTempChannel(ctx context.Context, channelID int64) error {
	_, err := r.pool.Exec(ctx, `DELETE FROM temp_voice_channels WHERE channel_id = $1`, channelID)
	return err
}
