# TORIN — Agent Memory (read this instead of re-reading docs/ every session)

Enterprise Discord automation/moderation platform. Full spec:
`D:\.projects\TORIN — Enterprise Production Development Plan for Claude Code.md`.
Architecture rationale: `docs/decisions.md` (ADR-001..014). Don't re-derive
decisions already recorded there — append new ones instead.
Incident log: `docs/errors.md` — check it BEFORE debugging anything
(postgres startup, Discord 4004, metric panics are documented with fixes);
append new incidents there, never delete history.

## Environment (already set up, don't reinstall)

| Tool | Path |
|---|---|
| Go 1.27.0 | `D:\tools\go\bin` |
| MinGW-w64 (gcc, needed for `-race`) | `D:\tools\mingw64\bin` |
| PostgreSQL 17.6 (portable, running) | `D:\tools\pgsql\bin`, port **5433**, user `torin`, db `torin`, trust auth |
| Redis 8.10.1 (Valkey-protocol-compatible stand-in; real Valkey has no Windows build) | `D:\tools\Redis-8.10.1-Windows-x64-cygwin`, port **6390** |
| codebase-memory-mcp | installed, project indexed as `D-.projects-torin` |

Start services if not running:
```powershell
Start-Process -FilePath "D:\tools\pgsql\bin\pg_ctl.exe" -ArgumentList '-D','D:\tools\pgdata','-l','D:\tools\pg.log','-o','-p 5433','start' -WindowStyle Hidden
Start-Process -FilePath "D:\tools\Redis-8.10.1-Windows-x64-cygwin\redis-server.exe" -ArgumentList "/cygdrive/d/tools/redis-torin.conf" -WindowStyle Hidden
```

Standard verification loop (every phase, before declaring done):
```powershell
$env:PATH = "D:\tools\mingw64\bin;D:\tools\go\bin;$env:PATH"; $env:CGO_ENABLED="1"
go build ./... ; go vet ./... ; gofmt -l .
go test ./...
go test -race ./...
# integration (needs services above):
$env:TORIN_TEST_POSTGRES_DSN="postgres://torin@localhost:5433/torin?sslmode=disable"
$env:TORIN_TEST_VALKEY_ADDR="127.0.0.1:6390"
go test -tags=integration ./...
```
Smoke test: build `cmd/torin`, run with `POSTGRES_DSN`/`VALKEY_ADDR` env above,
curl `localhost:8080/readyz`, expect `{"postgresql":"ok","valkey":"ok"}`.

Discord bot token (real, `testprodaction#2330`) was shared in chat once —
**do not print it**; it's meant to be re-supplied by the user if a live
Gateway test is needed again. Privileged intents (Server Members, Message
Content) are NOT enabled in the Developer Portal for that app yet.

## Progress (plan §41 phases)

- [x] Phase 0 — Architecture docs (`docs/*.md`)
- [x] Phase 1 — Foundation (config, logging, health, graceful shutdown, Docker/Compose)
- [x] Phase 2 — Storage (pgxpool, custom migrator, Valkey client, repos: Guilds/Users/Settings)
- [x] Phase 3 — Discord Core (discordgo session, normalize→core.Event, interactions, permissions)
- [x] Phase 4 — Event Engine (bounded worker pool, backpressure, dedup, `internal/events`)
- [x] Phase 5 — Rule+Policy+Automation Engine (`internal/policy`, `internal/automation`)
- [x] Phase 6 — Moderation (ModerationRepo, CaseExecutor, DiscordExecutor, real ActiveStrikeCount)
- [x] Phase 7 — Anti-Spam (7 rules in `internal/policy/antispam.go`, raid alert-only)
- [x] Phase 8 — Voice (`internal/voice`: join-to-create, cleanup sweep, random voice, reconcile)
- [x] Phase 9 — Autonomous Operations (`internal/scheduler`: Valkey leader-lock, jitter, bounded/recovered jobs; voice-sweep + strike-expiry sweep wired; self-healing = driver-native reconnect, ADR-016)
- [x] Phase 10 — Performance Engineering (real pprof wired, `internal/loadtest` 10k-sim + spam-burst + dup-storm vs real PG/Valkey, EXPLAIN ANALYZE confirmed Index Only Scan, measured numbers in docs/performance.md §0)
- [x] Phase 11 — Production Hardening (Prometheus `/metrics` wired in `cmd/torin` + `health.Server`; docs/operations.md, docs/security.md, docs/testing.md; security review done — Valkey auth noted as hardening TODO; backup/DR strategy documented)
- [x] Phase 12 — Definition-of-Done: Valkey password auth implemented (`VALKEY_PASSWORD` → `internal/valkey.New`), security.md/operations.md updated, README.md added, full build/vet/gofmt/unit/race/integration green; codebase-memory-mcp MCP tools confirmed available this session (graph query tools usable — correct stale restart note)
- [x] `/setup` slash command (ADR-017): `internal/setup` (transport-free orchestration, unit-tested on fakes), `internal/discord.GuildActions` adapter (create category/text/voice, private mod-log, perm checks), `SettingsRepo.UpdateModLogChannel`, command schema registered on startup in `main.go`; /setup creates TORIN category + private torin-mod-log + join-to-create voice hub and persists IDs. Docs: ADR-017, architecture.md §4b, README. Build/vet/gofmt/unit/race green.

## Package map (don't re-explore, just read the file)

```
cmd/torin/main.go        composition root, wiring order, shutdown sequence
internal/core            Event/payloads (transport-agnostic), errors, VoiceChannelInfo
internal/config          env config + smart defaults, fail-fast validation
internal/discord         discordgo wrapper: session.go, normalize.go (pure fns),
                          interactions.go, permissions via internal/permissions,
                          enforcer.go (mod actions), voice.go (channel actions),
                          setup.go (GuildActions adapter + /setup schema)
internal/events          Event Engine: engine.go (bounded pool, backpressure, dedup)
internal/policy          Rule Engine (rule.go), rules (messagefrequency.go, antispam.go),
                          Decide (decide.go) = Policy+Decision Engine
internal/automation      Automation Engine: engine.go (Dispatch, AddExecutor),
                          case_executor.go (persist), discord_executor.go (enforce)
internal/moderation      (empty — logic lives in postgres.ModerationRepo + automation executors)
internal/voice           Manager: create/cleanup/random/reconcile
internal/storage         domain models + repository PORTS (interfaces only)
internal/postgres        pool.go, migrate.go (custom minimal migrator), repositories.go,
                          moderation.go, voice.go — PORT implementations
internal/valkey          client.go: IncrementWindow, MarkSeen, AcquireLock (all TTL'd)
internal/permissions     Discord permission bit checks (Required/Missing/Describe)
internal/health          /healthz /readyz registry
internal/observability   slog setup (observability.NewLogger) + metrics.go (NewRegistry, NewCounterFunc for Prometheus)
migrations/              000001_init.{up,down}.sql — full schema, embedded via embed.go
```

## Hard-won gotchas (don't rediscover these)

1. **PowerShell + long-running processes**: `pg_ctl start`/`redis-server` hang
   the shell tool if output isn't redirected to a file — use `Start-Process
   -WindowStyle Hidden`, never pipe their stdout directly.
2. **`-race` needs cgo** → needs gcc → MinGW required on Windows (installed above).
3. **Partial index predicate `WHERE expires_at > now()` is rejected by
   PostgreSQL** (not IMMUTABLE). Use a plain composite index + filter in the query.
4. **valkey-go `Set()`/`Expire()` builders**: `.Nx().Px(time.Duration)` — Px takes
   a `time.Duration` directly, not milliseconds int. `DoMulti` for pipelining.
5. **Voice empty-check bug (real bug caught by tests)**: don't early-return
   from `HandleVoiceState` on `ErrNotFound` for guild voice config — the
   leave/empty-check must run independent of whether join-to-create is
   still configured.
6. **discordgo v0.29.0 confirmed signatures**: `GuildMemberTimeout(guildID,
   userID string, until *time.Time, ...)`, `GuildBanCreateWithReason(guildID,
   userID, reason string, days int, ...)`, `GuildMemberMove(guildID, userID
   string, channelID *string, ...)`, `GuildChannelCreateComplex`.
7. **Privileged Discord intents** (`GUILD_MEMBERS`, `MESSAGE_CONTENT`) can't be
   enabled via API — one-time manual Developer Portal toggle. Code detects
   Gateway close 4014 and returns an actionable error (ADR-014).
8. **go test -bench on PowerShell**: use `go test ./pkg -bench . -benchmem`
   (not `-bench=.` with `-run=^$` — PowerShell mangles the `$`/glob).

## Architectural invariants (violating these = regression)

- `internal/discord` = transport only, zero business logic. Normalize once,
  emit `core.Event`.
- Idempotency: every side-effecting write keyed by deterministic `CaseRef`
  (`ON CONFLICT DO NOTHING` + `ErrAlreadyHandled` short-circuits remaining
  Automation executors).
- Strike memory (7d, `strikes` table) ≠ audit history (`moderation_cases`,
  never pruned by strike expiry) — ADR-006.
- Escalation ladder lives in `guild_settings.escalation` JSONB, never
  hardcoded in handlers.
- Bounded everything: Event Engine worker pool + queue cap; no goroutine-per-event.
- CaseExecutor always runs before DiscordExecutor (persist-then-act).

## Package map addendum

```
internal/scheduler       Job/Scheduler: Valkey leader-lock per tick, jitter,
                          bounded goroutine-per-job, panic-recovered, ctx-timeout per run
internal/setup            /setup slash-command orchestration (transport-free):
                          GuildActions port + SettingsStore/VoiceStore, Run()
                          creates TORIN category + private mod-log + voice hub,
                          persists IDs (ADR-017)
```

## codebase-memory-mcp

Installed at `C:/Users/Admin/AppData/Local/Programs/codebase-memory-mcp/`.
Registered in `D:\.projects\opencode.json` (project-level MCP config). The
**graph query tools ARE available in-session** (`search_graph`, `trace_path`,
`get_architecture`, `query_graph`, `manage_adr`, etc.) — prior note claiming
a restart was required was stale; the config auto-loaded. For structural
questions prefer these over grep; CLI `index_repository` re-indexes after
major phases (project `D-.projects-torin`, ~795 nodes as of Phase 12).

## Phase 10 findings (don't rediscover)

- Valkey per-op latency ~0.2ms (measured), PostgreSQL active-strike query
  0.565ms via Index Only Scan — both comfortably under budget.
- Engine-level burst latency (p99 ~500ms-1.7s at 10k/4k events) is bounded
  by `Deduper.MarkSeen` being a synchronous per-event Valkey round-trip
  serialized across a fixed worker pool — NOT a routing bug. Documented in
  performance.md §0 as an accepted tradeoff (bounded > unbounded), not a
  regression to fix reflexively.
- `internal/loadtest` (build tag `loadtest`) event IDs MUST include a
  run-nonce (`time.Now().UnixNano()`), otherwise repeated runs within the
  10-minute dedup TTL falsely register everything as duplicate redelivery
  (looks like a race bug, isn't — caught this exact false alarm once).
- Run: `go test -tags=loadtest ./internal/loadtest/... -v -timeout 180s`
  with `TORIN_TEST_VALKEY_ADDR` + `TORIN_TEST_POSTGRES_DSN` set. Also
  passes under `-race`.

## Next up

All 12 plan phases complete. Remaining real-world gate: live end-to-end
Discord test is blocked until **privileged intents** (Server Members +
Message Content) are toggled in the Developer Portal for `testprodaction#2330`
(ADR-014) — after that, run `cmd/torin` with `DISCORD_TOKEN` and watch
`/metrics` + `moderation_cases`. Optional polish if requested: chaos test
for F1–F10 drills, `normalize.go` pure-function unit tests, Dependabot +
`govulncheck` in CI.
