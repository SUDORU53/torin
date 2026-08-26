# TORIN

Enterprise autonomous Discord automation & moderation platform, written in Go.

TORIN ingests Discord Gateway events, routes them through a bounded,
backpressured Event Engine, evaluates anti-spam rules and a per-guild
escalation policy, and autonomously executes moderation actions — every
action durably recorded before any external effect, every side-effect
idempotent.

## Architecture (tl;dr)

```
Discord Gateway ─▶ normalize ─▶ core.Event ─▶ Event Engine (bounded pool,
                                                    backpressure, dedup)
                                                        │
                                                        ▼
                              Rule Engine (anti-spam) ──▶ Policy/Decision
                                                        │  (escalation JSONB)
                                                        ▼
                              Automation Engine ──▶ CaseExecutor (persist)
                                                └─▶ DiscordExecutor (enforce)
```

Key invariants: `internal/discord` is transport-only; idempotency via
deterministic `case_ref` + `ON CONFLICT DO NOTHING`; strike memory ≠ audit
history; escalation ladder lives in `guild_settings.escalation` (never
hardcoded); bounded everything (no goroutine-per-event).

See `docs/` for the full picture:
- `docs/architecture.md` — components, data flow, shutdown sequence
- `docs/database.md` — schema & indexing rationale
- `docs/decisions.md` — ADR-001..016 (why, not just what)
- `docs/performance.md` — budgets + measured Phase 10 benchmarks
- `docs/operations.md` — runbook, health, backup/DR, failure drills
- `docs/security.md` — secrets, least privilege, auditability
- `docs/testing.md` — how to verify every layer

## Requirements

- Go 1.27+
- PostgreSQL 14+ (system of record; migrations run at startup)
- Valkey 8+ (or Redis 7+ with the same protocol; ephemeral state only)
- A Discord bot token (https://discord.com/developers/applications)
  with **Server Members Intent** + **Message Content Intent** enabled

## Build & run

```bash
go build ./cmd/torin

# minimal env
export POSTGRES_DSN="postgres://user:pass@localhost:5432/torin?sslmode=require"
export VALKEY_ADDR="127.0.0.1:6379"
export DISCORD_TOKEN="..."          # required in production

./torin
```

Configuration is environment-only (`internal/config`). Notable variables:
`TORIN_ENV` (`development`/`production`), `TORIN_HEALTH_ADDR`, `TORIN_PPROF`
(forbidden in production), `TORIN_SHUTDOWN_GRACE`, `VALKEY_PASSWORD`.

## Operations endpoints (on `TORIN_HEALTH_ADDR`)

- `GET /healthz` — liveness
- `GET /readyz` — readiness per dependency (`postgresql`, `valkey`, `discord`)
- `GET /metrics` — Prometheus metrics (`torin_events_*`, `torin_automation_*`)
- `GET /debug/pprof/*` — only when `TORIN_PPROF=true` (dev/CI only)

## Verify

```bash
# services first: PostgreSQL + Valkey
go build ./... && go vet ./... && test -z "$(gofmt -l .)"
go test ./... && go test -race ./...

# real dependencies
export TORIN_TEST_POSTGRES_DSN="postgres://torin@localhost:5432/torin?sslmode=disable"
export TORIN_TEST_VALKEY_ADDR="127.0.0.1:6379"
go test -tags=integration ./...
go test -tags=loadtest ./internal/loadtest/... -timeout 180s
```

## Docker

`Dockerfile` + `docker-compose.yml` bundle the torin image with
`postgres:16-alpine` and `valkey/valkey:8-alpine`. Migrations apply
idempotently at container start.

## Server setup (`/setup`)

Once the bot is invited to a server and running, an admin (guild owner or
**Manage Guild** permission) runs the slash command **`/setup`** in the
server. TORIN bootstraps its Discord-side scaffolding:

- a **TORIN** category;
- a private **torin-mod-log** text channel (hidden from `@everyone`, used
  for moderation audit);
- a **➕ ┊ Join to Create** voice hub (feeds the join-to-create voice
  feature).

The created channel IDs are persisted in `guild_settings` and
`voice_configuration`. Re-running `/setup` recreates the scaffolding and
overwrites the stored IDs. See ADR-017.

## Status

Phases 0–12 complete (architecture → production hardening) plus the `/setup`
server-bootstrap command (ADR-017). Live end-to-end Discord testing requires
privileged intents enabled in the Developer Portal (ADR-014).
