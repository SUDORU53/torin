-- TORIN initial schema (docs/database.md §3).
-- Authoritative store: PostgreSQL. All timestamps are TIMESTAMPTZ/UTC.

CREATE TABLE guilds (
    id           BIGINT PRIMARY KEY,
    name         TEXT NOT NULL,
    member_count INT NOT NULL DEFAULT 0,
    joined_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    left_at      TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE users (
    id            BIGINT PRIMARY KEY,
    username      TEXT NOT NULL,
    global_name   TEXT,
    avatar_hash   TEXT,
    first_seen_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE guild_settings (
    guild_id           BIGINT PRIMARY KEY REFERENCES guilds(id) ON DELETE CASCADE,
    mod_log_channel_id BIGINT,
    strike_window      INTERVAL NOT NULL DEFAULT INTERVAL '7 days',
    escalation         JSONB NOT NULL DEFAULT
                       '[{"strikes":1,"action":"timeout","duration":"1h"},
                         {"strikes":2,"action":"timeout","duration":"24h"},
                         {"strikes":3,"action":"timeout","duration":"7d"}]'::jsonb,
    anti_spam          JSONB NOT NULL DEFAULT '{}'::jsonb,
    voice              JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE moderation_cases (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    case_ref     TEXT NOT NULL UNIQUE,
    guild_id     BIGINT NOT NULL REFERENCES guilds(id) ON DELETE CASCADE,
    user_id      BIGINT NOT NULL REFERENCES users(id),
    moderator_id BIGINT,
    action       TEXT NOT NULL CHECK (action IN
                 ('warn','timeout','kick','ban','unban','purge')),
    reason       TEXT NOT NULL DEFAULT '',
    severity     SMALLINT NOT NULL DEFAULT 0 CHECK (severity BETWEEN 0 AND 10),
    source       TEXT NOT NULL CHECK (source IN ('manual','automatic','system')),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at   TIMESTAMPTZ
);

CREATE TABLE strikes (
    id             BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    case_ref       TEXT NOT NULL UNIQUE,
    guild_id       BIGINT NOT NULL REFERENCES guilds(id) ON DELETE CASCADE,
    user_id        BIGINT NOT NULL REFERENCES users(id),
    violation_type TEXT NOT NULL,
    severity       SMALLINT NOT NULL DEFAULT 0,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at     TIMESTAMPTZ NOT NULL
);

CREATE TABLE violations (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    dedup_key   TEXT NOT NULL UNIQUE,
    guild_id    BIGINT NOT NULL REFERENCES guilds(id) ON DELETE CASCADE,
    user_id     BIGINT NOT NULL REFERENCES users(id),
    type        TEXT NOT NULL,
    details     JSONB NOT NULL DEFAULT '{}'::jsonb,
    detected_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    case_id     BIGINT REFERENCES moderation_cases(id)
);

CREATE TABLE audit_logs (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    guild_id     BIGINT NOT NULL REFERENCES guilds(id) ON DELETE CASCADE,
    actor_type   TEXT NOT NULL CHECK (actor_type IN ('manual','automatic','system')),
    actor_id     BIGINT,
    action       TEXT NOT NULL,
    target_type  TEXT NOT NULL,
    target_id    BIGINT,
    before_state JSONB,
    after_state  JSONB,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE automation_policies (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    guild_id    BIGINT REFERENCES guilds(id) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    trigger_def JSONB NOT NULL,
    actions     JSONB NOT NULL,
    priority    INT NOT NULL DEFAULT 100,
    enabled     BOOLEAN NOT NULL DEFAULT true,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (guild_id, name)
);

CREATE TABLE permissions (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    guild_id     BIGINT NOT NULL REFERENCES guilds(id) ON DELETE CASCADE,
    resource     TEXT NOT NULL,
    subject_type TEXT NOT NULL CHECK (subject_type IN ('role','member')),
    subject_id   BIGINT NOT NULL,
    allow_mask   BIGINT NOT NULL DEFAULT 0,
    deny_mask    BIGINT NOT NULL DEFAULT 0,
    updated_by   BIGINT,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (guild_id, resource, subject_type, subject_id)
);

CREATE TABLE voice_configuration (
    guild_id          BIGINT PRIMARY KEY REFERENCES guilds(id) ON DELETE CASCADE,
    hub_category_id   BIGINT,
    create_channel_id BIGINT,
    naming_template   TEXT NOT NULL DEFAULT '{owner}''s lounge',
    random_enabled    BOOLEAN NOT NULL DEFAULT false,
    grace_period      INTERVAL NOT NULL DEFAULT INTERVAL '5 minutes',
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE temp_voice_channels (
    channel_id    BIGINT PRIMARY KEY,
    guild_id      BIGINT NOT NULL REFERENCES guilds(id) ON DELETE CASCADE,
    owner_id      BIGINT NOT NULL REFERENCES users(id),
    status        TEXT NOT NULL DEFAULT 'active'
                  CHECK (status IN ('active','empty','deleted')),
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_empty_at TIMESTAMPTZ
);

-- Indexes (docs/database.md §4).
-- NOTE: a partial index predicate on expires_at > now() is rejected by
-- PostgreSQL (now() is not IMMUTABLE). The plain composite index still
-- serves the active-strike query efficiently via the range condition on
-- expires_at in the query itself.
CREATE INDEX idx_strikes_active
    ON strikes (guild_id, user_id, expires_at DESC);

CREATE INDEX idx_cases_guild_user_time
    ON moderation_cases (guild_id, user_id, created_at DESC);

CREATE INDEX idx_cases_guild_time
    ON moderation_cases (guild_id, created_at DESC);

CREATE INDEX idx_audit_guild_time
    ON audit_logs (guild_id, created_at DESC);

CREATE INDEX idx_temp_voice_gc
    ON temp_voice_channels (guild_id, last_empty_at)
    WHERE status = 'empty';

CREATE INDEX idx_policies_guild_enabled
    ON automation_policies (guild_id, priority)
    WHERE enabled;
