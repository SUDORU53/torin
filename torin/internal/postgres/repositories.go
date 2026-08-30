package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/torin/torin/internal/core"
	"github.com/torin/torin/internal/storage"
)

// Repos bundles the Phase-2 repository implementations. Each member
// satisfies exactly one storage port.
type Repos struct {
	Guilds     *GuildRepo
	Users      *UserRepo
	Settings   *SettingsRepo
	Moderation *ModerationRepo
	Voice      *VoiceRepo
}

// NewRepositories builds all repositories on top of p.
func NewRepositories(p *Pool) *Repos {
	return &Repos{
		Guilds:     &GuildRepo{pool: p},
		Users:      &UserRepo{pool: p},
		Settings:   &SettingsRepo{pool: p},
		Moderation: &ModerationRepo{pool: p},
		Voice:      &VoiceRepo{pool: p},
	}
}

func mapErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("%w: row not found", core.ErrNotFound)
	}
	return err
}

// execer is satisfied by *Pool (via the embedded pgxpool.Pool) and pgx.Tx,
// so ensure helpers can run on either the connection pool or inside a
// transaction.
type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// ensureGuild registers a guild row if absent. Every dependent table
// (guild_settings, voice_configuration, temp_voice_channels, moderation
// cases/strikes) has `guild_id REFERENCES guilds(id)`, so a write must
// never precede the parent row — otherwise the INSERT fails the foreign
// key check. Idempotent via ON CONFLICT DO NOTHING.
func ensureGuild(ctx context.Context, e execer, id int64, name string) error {
	_, err := e.Exec(ctx,
		`INSERT INTO guilds (id, name) VALUES ($1, $2)
		 ON CONFLICT (id) DO NOTHING`, id, name)
	return err
}

// ensureUser registers a user row if absent. temp_voice_channels.owner_id,
// moderation_cases.user_id and strikes.user_id all reference users(id), so
// owners/subjects must exist before those rows are written. Idempotent.
func ensureUser(ctx context.Context, e execer, id int64, username string) error {
	_, err := e.Exec(ctx,
		`INSERT INTO users (id, username) VALUES ($1, $2)
		 ON CONFLICT (id) DO NOTHING`, id, username)
	return err
}

// ---- GuildRepository ----

type GuildRepo struct{ pool *Pool }

const guildColumns = `id, name, member_count, joined_at, left_at`

// Ensure upserts guild presence (idempotent on Discord snowflake id).
func (r *GuildRepo) Ensure(ctx context.Context, g storage.Guild) error {
	_, err := r.pool.Exec(ctx, `
INSERT INTO guilds (id, name, member_count)
VALUES ($1, $2, $3)
ON CONFLICT (id) DO UPDATE
SET name = EXCLUDED.name,
    member_count = EXCLUDED.member_count,
    left_at = NULL,
    updated_at = now()
`, g.ID, g.Name, g.MemberCount)
	if err != nil {
		r.pool.log.Error("ensure guild failed", slog.Int64("guild_id", g.ID),
			slog.String("error", err.Error()))
	}
	return err
}

func scanGuild(row pgx.Row) (*storage.Guild, error) {
	var g storage.Guild
	err := row.Scan(&g.ID, &g.Name, &g.MemberCount, &g.JoinedAt, &g.LeftAt)
	if err != nil {
		return nil, mapErr(err)
	}
	return &g, nil
}

// Get returns the guild or an error wrapping core.ErrNotFound.
func (r *GuildRepo) Get(ctx context.Context, id int64) (*storage.Guild, error) {
	return scanGuild(r.pool.QueryRow(ctx,
		`SELECT `+guildColumns+` FROM guilds WHERE id = $1`, id))
}

// SetLeft marks departure time; history is retained.
func (r *GuildRepo) SetLeft(ctx context.Context, id int64, at time.Time) error {
	_, err := r.pool.Exec(ctx, `
UPDATE guilds SET left_at = $2, updated_at = now() WHERE id = $1`, id, at)
	return err
}

// ---- UserRepository ----

type UserRepo struct{ pool *Pool }

// Upsert maintains the global identity cache.
func (r *UserRepo) Upsert(ctx context.Context, u storage.User) error {
	_, err := r.pool.Exec(ctx, `
INSERT INTO users (id, username, global_name, avatar_hash)
VALUES ($1, $2, $3, $4)
ON CONFLICT (id) DO UPDATE
SET username    = EXCLUDED.username,
    global_name = COALESCE(EXCLUDED.global_name, users.global_name),
    avatar_hash = COALESCE(EXCLUDED.avatar_hash, users.avatar_hash),
    updated_at  = now()
`, u.ID, u.Username, u.GlobalName, u.AvatarHash)
	if err != nil {
		r.pool.log.Error("upsert user failed", slog.Int64("user_id", u.ID),
			slog.String("error", err.Error()))
	}
	return err
}

// ---- GuildSettingsRepository ----

type SettingsRepo struct{ pool *Pool }

const settingsColumns = `
guild_id, mod_log_channel_id, strike_window, escalation, anti_spam, voice`

func scanSettings(row pgx.Row) (*storage.GuildSettings, error) {
	var (
		s            storage.GuildSettings
		escalation   []byte
		strikeWindow time.Duration
	)
	err := row.Scan(&s.GuildID, &s.ModLogChannelID, &strikeWindow,
		&escalation, &s.AntiSpam, &s.Voice)
	if err != nil {
		return nil, mapErr(err)
	}
	s.StrikeWindow = strikeWindow

	if len(escalation) > 0 {
		if err := json.Unmarshal(escalation, &s.Escalation); err != nil {
			return nil, fmt.Errorf("decode escalation policy: %w", err)
		}
	}
	return &s, nil
}

// EnsureDefaults materializes the default settings row for a guild and
// returns the effective configuration. Idempotent via ON CONFLICT.
func (r *SettingsRepo) EnsureDefaults(ctx context.Context, guildID int64) (*storage.GuildSettings, error) {
	defJSON, _ := json.Marshal(storage.DefaultEscalation)
	_, err := r.pool.Exec(ctx, `
INSERT INTO guild_settings (guild_id, escalation)
VALUES ($1, $2::jsonb)
ON CONFLICT (guild_id) DO NOTHING
`, guildID, string(defJSON))
	if err != nil {
		return nil, err
	}
	return r.Get(ctx, guildID)
}

// Get returns current settings or an error wrapping core.ErrNotFound when
// the guild has never been onboarded.
func (r *SettingsRepo) Get(ctx context.Context, guildID int64) (*storage.GuildSettings, error) {
	return scanSettings(r.pool.QueryRow(ctx,
		`SELECT `+settingsColumns+` FROM guild_settings WHERE guild_id = $1`, guildID))
}

// UpdateModLogChannel persists the channel TORIN posts moderation audit to.
// Implemented as UPSERT so it works whether or not EnsureDefaults has run
// yet (e.g. the /setup command creates the channel before any event has
// materialized the settings row — ADR-017).
func (r *SettingsRepo) UpdateModLogChannel(ctx context.Context, guildID, channelID int64) error {
	if err := ensureGuild(ctx, r.pool, guildID, ""); err != nil {
		return err
	}
	_, err := r.pool.Exec(ctx, `
INSERT INTO guild_settings (guild_id, mod_log_channel_id, escalation)
VALUES ($1, $2, $3::jsonb)
ON CONFLICT (guild_id) DO UPDATE
SET mod_log_channel_id = EXCLUDED.mod_log_channel_id, updated_at = now()
`, guildID, channelID, defaultEscalationJSON())
	return err
}

// defaultEscalationJSON returns the baseline ladder JSON used when a
// settings row is created implicitly by UpdateModLogChannel.
func defaultEscalationJSON() string {
	b, _ := json.Marshal(storage.DefaultEscalation)
	return string(b)
}
