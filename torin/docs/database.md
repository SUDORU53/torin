# TORIN — Database Design (PostgreSQL)

Status: **Approved (Phase 0)**
PostgreSQL is the authoritative source of truth. All DDL ships as versioned
migrations in `/migrations` (golang-migrate format, up/down).

## 1. Conventions

- IDs: Discord snowflakes stored as `BIGINT` (fits int64).
- Timestamps: `TIMESTAMPTZ`, UTC everywhere.
- All writes parameterized; repositories never interpolate values.
- Every FK has an index; hot query paths have covering indexes.
- No `SELECT *` in hot paths — explicit column lists.
- Migrations are forward-only in production; down migrations exist for dev.

## 2. ER overview

```text
guilds ──1:1── guild_settings
guilds ──1:1── voice_configuration ──1:N── temp_voice_channels
guilds ──1:N── moderation_cases ──1:N── strikes
guilds ──1:N── violations ──0..1── moderation_cases
guilds ──1:N── audit_logs
guilds ──1:N── automation_policies
guilds ──1:N── permissions
users   (global identity cache, referenced by ID only)
```

## 3. Tables

### guilds
```sql
CREATE TABLE guilds (
    id           BIGINT PRIMARY KEY,          -- discord guild id
    name         TEXT NOT NULL,
    member_count INT NOT NULL DEFAULT 0,
    joined_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    left_at      TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

### users (identity cache; not per-guild)
```sql
CREATE TABLE users (
    id            BIGINT PRIMARY KEY,
    username      TEXT NOT NULL,
    global_name   TEXT,
    avatar_hash   TEXT,
    first_seen_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

### guild_settings (configuration-by-exception; defaults applied in code)
```sql
CREATE TABLE guild_settings (
    guild_id          BIGINT PRIMARY KEY REFERENCES guilds(id) ON DELETE CASCADE,
    mod_log_channel_id BIGINT,
    strike_window     INTERVAL NOT NULL DEFAULT INTERVAL '7 days',
    escalation        JSONB NOT NULL DEFAULT '[
        {"strikes":1,"action":"timeout","duration":"1h"},
        {"strikes":2,"action":"timeout","duration":"24h"},
        {"strikes":3,"action":"timeout","duration":"7d"}]'::jsonb,
    anti_spam         JSONB NOT NULL DEFAULT '{}'::jsonb,
    voice             JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);
```
Escalation lives here — **never** hardcoded in handlers.

### moderation_cases
```sql
CREATE TABLE moderation_cases (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    case_ref    TEXT NOT NULL UNIQUE,          -- idempotency key (see §5)
    guild_id    BIGINT NOT NULL REFERENCES guilds(id) ON DELETE CASCADE,
    user_id     BIGINT NOT NULL REFERENCES users(id),
    moderator_id BIGINT,                       -- NULL for automatic/system
    action      TEXT NOT NULL CHECK (action IN
                 ('warn','timeout','kick','ban','unban','purge')),
    reason      TEXT NOT NULL DEFAULT '',
    severity    SMALLINT NOT NULL DEFAULT 0 CHECK (severity BETWEEN 0 AND 10),
    source      TEXT NOT NULL CHECK (source IN ('manual','automatic','system')),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at  TIMESTAMPTZ                    -- NULL = permanent
);
```

### strikes (active-memory table)
```sql
CREATE TABLE strikes (
    id             BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    case_ref       TEXT NOT NULL UNIQUE,       -- shares idempotency key with case
    guild_id       BIGINT NOT NULL REFERENCES guilds(id) ON DELETE CASCADE,
    user_id        BIGINT NOT NULL REFERENCES users(id),
    violation_type TEXT NOT NULL,
    severity       SMALLINT NOT NULL DEFAULT 0,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at     TIMESTAMPTZ NOT NULL
);
```

### violations (detection records; may precede a case)
```sql
CREATE TABLE violations (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    dedup_key   TEXT NOT NULL UNIQUE,          -- event-derived, see §5
    guild_id    BIGINT NOT NULL REFERENCES guilds(id) ON DELETE CASCADE,
    user_id     BIGINT NOT NULL REFERENCES users(id),
    type        TEXT NOT NULL,
    details     JSONB NOT NULL DEFAULT '{}'::jsonb,
    detected_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    case_id     BIGINT REFERENCES moderation_cases(id) -- set when action taken
);
```

### audit_logs (append-only; long retention — see §6)
```sql
CREATE TABLE audit_logs (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    guild_id    BIGINT NOT NULL REFERENCES guilds(id) ON DELETE CASCADE,
    actor_type  TEXT NOT NULL CHECK (actor_type IN ('manual','automatic','system')),
    actor_id    BIGINT,
    action      TEXT NOT NULL,
    target_type TEXT NOT NULL,
    target_id   BIGINT,
    before_state JSONB,
    after_state  JSONB,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

### automation_policies
```sql
CREATE TABLE automation_policies (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    guild_id   BIGINT REFERENCES guilds(id) ON DELETE CASCADE, -- NULL = global default
    name       TEXT NOT NULL,
    trigger_def JSONB NOT NULL,
    actions    JSONB NOT NULL,
    priority   INT NOT NULL DEFAULT 100,
    enabled    BOOLEAN NOT NULL DEFAULT true,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (guild_id, name)
);
```

### permissions
```sql
CREATE TABLE permissions (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    guild_id   BIGINT NOT NULL REFERENCES guilds(id) ON DELETE CASCADE,
    resource   TEXT NOT NULL,                  -- e.g. 'voice.hub', 'moderation'
    subject_type TEXT NOT NULL CHECK (subject_type IN ('role','member')),
    subject_id BIGINT NOT NULL,
    allow_mask BIGINT NOT NULL DEFAULT 0,
    deny_mask  BIGINT NOT NULL DEFAULT 0,
    updated_by BIGINT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (guild_id, resource, subject_type, subject_id)
);
```

### voice_configuration / temp_voice_channels
```sql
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
    channel_id    BIGINT PRIMARY KEY,          -- discord channel id
    guild_id      BIGINT NOT NULL REFERENCES guilds(id) ON DELETE CASCADE,
    owner_id      BIGINT NOT NULL REFERENCES users(id),
    status        TEXT NOT NULL DEFAULT 'active'
                  CHECK (status IN ('active','empty','deleted')),
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_empty_at TIMESTAMPTZ
);
```

## 4. Indexes

```sql
-- active-strike lookup is THE hottest DB read (policy evaluation).
-- A partial predicate `WHERE expires_at > now()` is NOT used here: now()
-- is not IMMUTABLE so PostgreSQL rejects it in an index predicate. The
-- plain composite index still supports an efficient range scan when the
-- query itself filters `expires_at > now()`.
CREATE INDEX idx_strikes_active
    ON strikes (guild_id, user_id, expires_at DESC);

-- moderation history browsing
CREATE INDEX idx_cases_guild_user_time
    ON moderation_cases (guild_id, user_id, created_at DESC);
CREATE INDEX idx_cases_guild_time
    ON moderation_cases (guild_id, created_at DESC);

-- audit queries + retention sweeps
CREATE INDEX idx_audit_guild_time ON audit_logs (guild_id, created_at DESC);

-- voice GC sweep
CREATE INDEX idx_temp_voice_gc
    ON temp_voice_channels (guild_id, last_empty_at)
    WHERE status = 'empty';

-- policy resolution
CREATE INDEX idx_policies_guild_enabled
    ON automation_policies (guild_id, priority)
    WHERE enabled;
```

## 5. Idempotency strategy

- `case_ref` derivation (deterministic): `<event_id>:<action>:<user_id>`
  for event-driven actions; UUIDv7 for manual commands.
- Writes use `INSERT ... ON CONFLICT (case_ref) DO NOTHING`; zero rows
  affected ⇒ duplicate delivery, skip execution.
- `violations.dedup_key`: `<event_id>:<rule>` — duplicate events cannot
  create double violations.
- Strike creation happens in the same transaction as its case (§7), so it
  inherits the same uniqueness guarantee.

## 6. Retention & cleanup (autonomous, no admin commands)

| Data | Policy |
|---|---|
| Strikes | logical expiry via `expires_at` (default 7d); physical delete by scheduler sweep after expiry + 24h buffer |
| Audit history | **kept** — default retention 365 days (configurable); NEVER tied to strike expiry |
| Violations | default 180 days (configurable) |
| Temp voice rows | deleted on channel deletion; reconciled on restart |

Sweeps run via scheduler with batched deletes (`LIMIT 500` loops) to bound
lock time and replication lag.

## 7. Transaction boundaries

1. **Case+Strike+Violation-link**: single transaction
   (insert case → insert strike → update violation.case_id). Commit once;
   Discord API call happens after commit; failure of API call marks case
   with compensating audit entry (no rollback of history).
2. **Guild onboarding**: settings + policies + voice config in one tx.
3. Reads for policy evaluation are single-query, read-committed, using the
   partial active-strike index — no transactions needed on hot path.

## 8. Connection management

- `pgxpool` with bounded pool: `max_conns` from config (default 20),
  `min_conns` 2, statement timeout 5s, acquire timeout 2s.
- Pool metrics exported (acquires, wait duration, saturation).

## 9. Query discipline

- Critical queries must ship with expected plan shape; verified via
  `EXPLAIN ANALYZE` before optimization work (measure → then optimize).
- Pagination (`LIMIT/OFFSET` or keyset) mandatory for list endpoints;
  keyset preferred for large history scans.
