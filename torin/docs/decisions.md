# TORIN — Architecture Decision Records

Status: **Living document** — append ADRs as decisions are made; never
rewrite history.

Format: lightweight ADR (Context / Decision / Consequences).

---

## ADR-001 — Go as the core language

- **Context:** High-throughput Discord event processing, concurrency-heavy,
  single-binary deployability, low GC-tunable footprint.
- **Decision:** Go for all core subsystems (plan §1). No other language in
  the runtime without a new ADR.
- **Consequences:** Native goroutine/channel model fits Event Engine;
  pprof toolchain built-in; team must respect bounded-concurrency discipline.

## ADR-002 — Valkey instead of Redis

- **Context:** Plan mandates Valkey (BSD, Redis-compatible protocol).
- **Decision:** Valkey is the ephemeral/high-speed store. Never authoritative.
  Client: `github.com/valkey-io/valkey-go`.
- **Consequences:** Protocol-compatible with existing Redis tooling; TTL-only
  data model enforced by code review checklist.

## ADR-003 — Single binary + Compose topology first

- **Context:** Plan §35 forbids premature microservices/K8s/queues.
- **Decision:** One `torin` process + `valkey` + `postgres` containers.
  Extraction seams preserved via package boundaries and storage ports.
- **Consequences:** Simple ops now; later split of `events` bus or workers
  requires wiring changes only, not redesign.

## ADR-004 — Normalized internal event at transport boundary

- **Context:** Business logic must not know Discord payload shapes.
- **Decision:** `discord` package converts raw gateway payloads to
  `core.Event` exactly once; downstream sees only normalized events with
  idempotency-capable IDs.
- **Consequences:** One conversion cost per event; future transport swaps
  (or replay harnesses) trivial.

## ADR-005 — Idempotency via deterministic keys + DB uniqueness

- **Context:** Discord redelivers; retries happen; duplicates must not
  double-punish.
- **Decision:** `case_ref = <event_id>:<action>:<user_id>`; UNIQUE +
  `ON CONFLICT DO NOTHING`; effect execution only after successful insert.
- **Consequences:** Exactly-once *effect* (at-least-once delivery accepted);
  no distributed transaction needed.

## ADR-006 — Strike memory ≠ audit history

- **Context:** Plan §12 requires escalation window separate from history.
- **Decision:** `strikes` table is a sliding 7-day active-memory table
  (physical sweep after expiry); `moderation_cases`, `violations`,
  `audit_logs` are long-lived and never pruned on strike expiry.
- **Consequences:** Escalation query uses partial index on live strikes;
  history retention independent and configurable.

## ADR-007 — Policy values in DB (JSONB), not code

- **Context:** Escalation ladders and thresholds change per guild and over
  time; hardcoding in handlers is forbidden (plan §8, §11).
- **Decision:** `guild_settings.escalation` JSONB + smart defaults applied
  in config layer when absent; policy evaluation is a pure function over
  (event context, strikes, settings).
- **Consequences:** Per-guild tuning without deploys; pure functions unit-
  testable without I/O.

## ADR-008 — Bounded queues with two-tier overflow policy

- **Context:** Burst load must degrade predictably (plan §22).
- **Decision:** Fixed worker pools + bounded channels. Non-critical events:
  shed-with-metric under saturation. Moderation-critical: block with
  deadline then shed+log. No unbounded buffering anywhere.
- **Consequences:** OOM-by-burst impossible; shedding visible in metrics.

## ADR-009 — pgx native driver, golang-migrate migrations

- **Context:** Need pooling, pipelining, timeouts, parameterized SQL.
- **Decision:** `github.com/jackc/pgx/v5` (+`pgxpool`) and
  `golang-migrate/migrate` with plain `.sql` files in `/migrations`.
- **Consequences:** No ORM abstraction tax; SQL reviewable in diffs.

## ADR-010 — Observability stack: slog + Prometheus + pprof

- **Context:** Structured logs, metrics, profiling required (plan §20, §29).
- **Decision:** `log/slog` JSON handler; Prometheus text exposition on an
  internal HTTP mux with `/healthz`, `/readyz`; stdlib pprof endpoints on
  internal interface only.
- **Consequences:** Zero-drama integration with any scraper later; no extra
  tracing vendor until needed (hooks reserved).

## ADR-011 — Scheduler leadership via Valkey locks

- **Context:** Cleanup sweeps must run once even with N instances later.
- **Decision:** Periodic jobs acquire short-lived `SET NX PX` lock before
  running; jittered intervals.
- **Consequences:** Safe today with 1 instance, correct with N tomorrow.

## ADR-013 — discordgo as the Gateway transport library

- **Context:** Writing a raw Discord Gateway client (heartbeat, resume,
  sharding, rate limiting) from scratch duplicates a large, well-tested
  surface for no architectural benefit; the plan mandates Go, not "no
  libraries".
- **Decision:** Use `github.com/bwmarrin/discordgo` exclusively inside
  `internal/discord`. No discordgo type crosses the package boundary:
  events are normalized to `core.Event` (ADR-004) and slash-command
  interactions are wrapped in a local `Interaction` handle.
- **Consequences:** Reconnect/resume/heartbeat come for free and are
  battle-tested; the transport/business boundary is enforced entirely by
  package API design, so swapping the library later touches one package.

## ADR-012 — Enforcement queue for PG-outage persistence

- **Context:** F3 scenario: PostgreSQL down ⇒ cases cannot be persisted,
  but persistence is authoritative.
- **Decision:** Decisions that fail persistence enter a bounded in-memory
  retry queue drained on recovery; uniqueness keys make redelivery safe.
  If queue saturates, system sheds with explicit health degradation.
- **Consequences:** No silent punishment loss within capacity; capacity is
  observable.

## ADR-015 — Scheduler formalized with Valkey leader lock (Phase 9)

- **Context:** Phase 8 used an ad-hoc `time.Ticker` goroutine in `main.go`
  for voice cleanup. Plan §9/§28 requires autonomous, admin-command-free
  maintenance, and ADR-011 already committed to Valkey-lock leadership for
  when multiple TORIN instances exist.
- **Decision:** `internal/scheduler.Scheduler` runs a fixed goroutine per
  registered `Job` (bounded concurrency), gates each tick behind
  `AcquireLock("scheduler:<name>", interval)`, applies jitter before
  acquiring so instances don't collide in lockstep, bounds job execution
  with `context.WithTimeout(interval)`, and recovers panics so one broken
  job cannot take down the process or other jobs.
- **Consequences:** Voice-empty sweep and strike-expiry sweep (previously
  missing — strikes only expired *logically* via the `expires_at` query
  filter, never physically deleted) both run through this single
  abstraction. Safe today with one instance, correct with N tomorrow
  without further changes.

## ADR-016 — Self-healing relies on driver-native reconnect, not custom retry loops

- **Context:** Plan §24 requires detect → retry → backoff → reconnect →
  validate → resume for Discord Gateway, PostgreSQL, and Valkey.
- **Decision:** Do not hand-rolled reconnect logic. `discordgo.Session`
  already implements heartbeat/resume/reconnect with backoff; `pgxpool`
  and `valkey-go` already retry and re-establish connections internally
  and expose health via `Ping`/`Do`. TORIN's job is *visibility*
  (`health.Checker` per component feeding `/readyz`) and *validation*
  (fail health checks until a real round-trip succeeds), not
  reimplementing what the drivers already guarantee.
- **Consequences:** Less code, fewer novel failure modes than a bespoke
  retry/backoff implementation; TORIN's contribution is limited to
  detecting and surfacing degraded state (plan §30: detect → attempt
  recovery → verify → only then alert), which the existing health registry
  already does. Revisit only if a load/failure test (Phase 10/11) proves
  the drivers' built-in behavior insufficient for a specific scenario.

## ADR-014 — Privileged intents are an accepted manual prerequisite

- **Context:** FR-1 requires observing message content and full member
  events, which map to Discord's privileged Gateway intents
  (`GUILD_MEMBERS`, `MESSAGE_CONTENT`). Discord requires these to be
  toggled per-application in the Developer Portal; there is no API to
  enable them programmatically.
- **Decision:** `internal/discord.RequiredIntents` requests the full set
  FR-1 needs. `Session.Open` detects Gateway close code 4014 (disallowed
  intents) and returns an actionable error pointing at the exact portal
  setting, rather than a generic connection failure.
- **Consequences:** This is the one manual, one-time step plan §4's
  Zero-Config principle cannot eliminate — it is an application-level
  Discord platform control, not a per-guild TORIN configuration. Verified
  empirically: connecting with only non-privileged intents succeeds;
  requesting privileged intents without the portal toggle fails fast with
  a clear diagnostic (self-diagnosis before alert, plan §30).
