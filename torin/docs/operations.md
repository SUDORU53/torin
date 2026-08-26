# TORIN — Operations Runbook

Scope: running TORIN in production (plan §30, §31, §43). Companion to
`docs/architecture.md` and `docs/performance.md`.

## 1. Deployment model

- **Single binary**, no in-process state that can't be rebuilt from
  PostgreSQL + Valkey. Horizontal scale-out is safe: run N replicas behind
  no external load balancer for the *bot* (Discord shards per token), but
  the **Autonomous Operations scheduler** is de-duplicated by a Valkey
  leader lock so only one instance executes each maintenance job per tick
  (ADR-011).
- **Artifacts**: `Dockerfile` + `docker-compose.yml` (Phase 1) build the
  static binary and bundle `migrations/`. Production Compose uses
  `postgres:16-alpine`, `valkey/valkey:8-alpine`, and the torin image.
- **Stateless workers**: the Event Engine (`internal/events`) is bounded
  and in-memory only — restarting a replica loses only in-flight,
  un-acknowledged events. Source events are re-delivered by Discord, so
  transient loss is self-healing.

## 2. Configuration

All configuration is environment-driven (`internal/config`). Key variables:

| Variable | Purpose | Notes |
|---|---|---|
| `DISCORD_TOKEN` | Bot auth | Required in production (`TORIN_ENV=production` fails fast without it). Never commit. |
| `POSTGRES_DSN` | Primary store | `postgres://user:pass@host:5432/db?sslmode=...`. Use SSL in prod. |
| `VALKEY_ADDR` | Cache / locks / dedup | `host:port`. |
| `VALKEY_PASSWORD` | Valkey ACL auth | Optional; empty when node is network-isolated without auth (security.md §1). |
| `TORIN_ENV` | `development` \| `production` | Tightens validation (§4). |
| `TORIN_PPROF` | `true` to enable `/debug/pprof` | **Forbidden in production** by `config.Validate`. |
| `TORIN_HEALTH_ADDR` | Health/metrics listener | e.g. `:8080`. |
| `TORIN_SHUTDOWN_GRACE` | Graceful-shutdown window | Default 30s; must be positive. |

`config.Load()` fails fast on invalid values — bad config exits at startup,
it never runs half-configured.

## 3. Startup sequence

1. Load + validate config.
2. Connect PostgreSQL; **run migrations idempotently** (`postgres.Migrate`,
   custom minimal migrator — no external migration tool to version-lock).
3. Connect Valkey (dedup + leader lock).
4. Build Event Engine, Rule/Policy/Automation pipeline, Scheduler.
5. If `DISCORD_TOKEN` set: open Gateway, register Discord + Voice executors.
6. Start health server (`/healthz`, `/readyz`, `/metrics`, optional pprof).
7. Block until shutdown signal.

## 4. Health & observability

- **`GET /healthz`** — liveness (process up). Safe for `"docker ps"`/kube
  liveness probe. Always 200.
- **`GET /readyz`** — readiness: reports each dependency (`postgresql`,
  `valkey`, `discord`) as `ok`/`degraded`. Wire to the readiness probe so
  traffic (events) only flow when deps are healthy.
- **`GET /metrics`** — Prometheus scrape endpoint. Exposed families:
  `torin_events_{published,processed,shed,duplicate,panicked,errored}_total`,
  `torin_automation_{dispatched,succeeded,already_handled,failed}_total`
  (plan §29). These pull live from the engines' atomic counters — no
  separate exporter process.
- **Logs**: structured JSON via `slog` (`internal/observability`). Set
  `TORIN_LOG_LEVEL` / `TORIN_LOG_FORMAT`. Every action records an audit
  line; every moderation decision is durable (§5).
- **pprof**: `TORIN_PPROF=true` mounts `/debug/pprof/*` on the health
  listener. CI/local only — `config.Validate` rejects it under
  `TORIN_ENV=production`.

## 5. Data durability & audit

- **`moderation_cases`** is the immutable action record (never pruned by
  strike expiry — ADR-006). Query it for "what did TORIN do to user X".
- **`strikes`** is 7-day live strike memory; physical deletion is buffered
  24h past expiry (`ExpireStrikes` scheduler job, `database.md §6`).
- Valkey holds: dedup seen-set, frequency/raid counters, scheduler leader
  lock. **All TTL-bounded and safe to lose** — a cold Valkey only means a
  short dedup/frequency gap, never data corruption.

## 6. Backup & disaster recovery

- **PostgreSQL is the only system of record.** Back it up; everything else
  is reconstructable:
  - Daily `pg_dump` (or managed-snapshot) of the `torin` database.
  - Restore → restart torin → migrations are idempotent and re-apply
    cleanly (no-op if already current).
- **Valkey: no backup needed.** If the volume is lost, dedup counters reset
  (re-transient-duplicates possible for <TTL window) and the scheduler
  re-acquires leadership on next tick. No human action required.
- **Discord is the source of truth for guild membership/roles**; TORIN
  never owns identity. Re-join / re-permission flows are Discord-native.

## 7. Failure drills (validate this runbook)

Mirrors `docs/performance.md §6` (F1–F10). Quick reference:

| Scenario | Expected behavior |
|---|---|
| PostgreSQL down at startup | Fail-fast exit; orchestrator restarts; readiness reports `degraded`. |
| Valkey down at startup | Fail-fast exit (dedup + locks unavailable). |
| PostgreSQL dies mid-run | `/readyz` flips `postgresql=degraded`; publishes still enqueue but automated dispatch errors are logged; no panic. |
| Valkey dies mid-run | Dedup/idempotency degraded; no crash (errors logged, dispatch continues best-effort). |
| Discord Gateway drop | discordgo-native reconnect with backoff; on close 4014 (privileged intents missing) exits with actionable error (ADR-014). |
| SIGTERM | `signal.NotifyContext` cancels; engine + scheduler drain within `TORIN_SHUTDOWN_GRACE`; deps close LIFO. |
| One replica crashes | Other replicas keep serving; scheduler job double-run prevented by Valkey lock. |
| Migration already applied | No-op; server starts normally. |
| Bad config | `config.Validate` returns error at startup; process exits non-zero, never half-configured. |
| pprof enabled in prod | `config.Validate` rejects; process refuses to start. |

## 8. Scaling

- CPU-bound on rule evaluation; vertical scale helps until single-bot
  Gateway shard limits. For multiple guilds at scale, run per-shard
  processes sharing the same PostgreSQL/Valkey.
- The Event Engine worker pool is fixed; tune via config if backlog
  appears (see performance.md §0 finding on dedup RTT dominating burst
  latency — a known, bounded tradeoff, not a defect).
