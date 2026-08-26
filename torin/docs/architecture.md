# TORIN — Architecture

Status: **Approved (Phase 0)**

## 1. Architectural style

```text
Event-driven + Policy-driven + Automation-first
+ Stateless + Failure-tolerant
+ Performance-oriented + Horizontally scalable
```

Core pipeline (every Discord event follows it; no domain logic in handlers):

```text
Discord Event
  → Event Engine (normalize, dedup, route, backpressure)
  → Rule Engine   (detect violation fact + severity)
  → Policy Engine (violation + state → decision)
  → Automation Engine (execute decision via Action Executor)
  → Audit / State persistence
```

## 2. Container topology

```text
                INTERNET
                   │
                   ▼
              DISCORD API
                   │
             ┌───────────┐
             │ torin(Go) │   stateless, only published surface is
             └─────┬─────┘   outbound to Discord API
        ┌──────────┴─────────┐
        ▼                    ▼
 ┌────────────┐      ┌────────────┐
 │   valkey   │      │ postgres   │   internal docker network only,
 │ ephemeral  │      │ authority  │   no published ports by default
 └────────────┘      └────────────┘
```

- PostgreSQL: named volume for persistence.
- Valkey: separate container, own config/lifecycle, AOF off (ephemeral role),
  `maxmemory` bounded with `allkeys-lru`-free policy — TTL-driven expiry.

## 3. Component boundaries

Dependency rule: arrows point inward/left. Transport never calls business
logic directly; business logic depends on storage **interfaces** (ports),
implemented by adapters.

```text
cmd/torin            composition root; wiring, lifecycle, shutdown order

internal/discord     TRANSPORT ONLY: gateway connect/reconnect/resume,
                     REST wrapper with rate-limit handling, event decoding,
                     normalization → core.Event. NO business logic.
internal/events      Event Engine: ingestion channel (bounded), dedup window,
                     routing table EventType→subscribers, fixed worker pools,
                     per-event timeouts, panic recovery, metrics.
internal/core        shared kernel: IDs, Event type, domain errors, ports.
internal/policy      Rule Engine (pure predicates over events/state),
                     Policy Engine (strikes+settings → Decision),
                     Decision Engine (resolution of conflicting policies).
                     Pure logic, unit-testable without I/O.
internal/moderation  cases, strikes, punishment calculation, expiration.
                     Authoritative state in PostgreSQL.
internal/antispam    Valkey-backed counters/windows, spam rule set,
                     violation emission. Hot path: pipelined INCR+EXPIRE.
internal/automation  Automation Engine: consumes Decisions, dedups,
                     executes via Action Executor (bounded retries +
                     backoff), records outcomes to audit.
internal/voice       temp voice lifecycle, owner mgmt, random voice,
                     cleanup, restart reconciliation.
internal/scheduler   periodic jobs registry (strike sweep, voice GC,
                     stats flush) with jitter and leader-lock via Valkey.
internal/storage     repository INTERFACES + domain models (ports).
internal/postgres    pgxpool adapter, migrations runner, tx helpers.
internal/valkey      client adapter: pooling, pipelines, locks, TTL keys.
internal/permissions self-permission validation, safe defaults applier.
internal/audit       append-only audit writer/readers.
internal/config      env parsing + smart defaults (zero-config).
internal/health      component health registry, /healthz /readyz HTTP.
internal/observability slog JSON logging, Prometheus metrics, pprof.
```

Key interfaces defined in Phase 0 (signatures in `internal/core`):

```go
type EventBus interface {           // internal/events implements
    Subscribe(t EventType, h Handler)
    Publish(ctx context.Context, e Event) // non-blocking w/ backpressure policy
}

type ModerationService interface {  // internal/moderation implements
    ApplyDecision(ctx context.Context, d Decision) error
    ActiveStrikes(ctx context.Context, guildID, userID int64) ([]Strike, error)
}
```

## 4. Event model

Normalized internal representation — Discord payloads are converted once at
the transport boundary:

```go
type Event struct {
    ID          string      // idempotency key: "<discord_id>" or composite
    Type        EventType   // MESSAGE_CREATE, VOICE_STATE_UPDATE, ...
    GuildID     int64
    ChannelID   int64
    UserID      int64
    MessageID   int64
    OccurredAt  time.Time
    Payload     any         // typed payload struct per EventType
}
```

Rules for the event model:

1. Every event carries an `ID` usable for exactly-once effect enforcement.
2. Payloads are immutable after publication.
3. Routing is synchronous-in-worker (no goroutine spawn per handler);
   worker pool size is a config value with a sane default (`4×GOMAXPROCS`
   cap), queue depth bounded (default 10k) with explicit overflow policy:
   - anti-spam/audit-class events: shed + counter metric;
   - moderation-critical events: block with deadline, then log+shed.
4. Handler contract: must respect `ctx` cancellation; timeout default 5s;
   panics recovered and counted, never crash the worker.

## 4b. Slash-command surface

`internal/discord` also exposes a slash-command dispatch surface
(`CommandHandler`, `Session.RegisterCommand`, `dispatchInteraction`). The
schema for each command is registered with Discord on startup via
`Session.CreateCommand` (idempotent on name). Commands are transport-only:
they translate the `Interaction` into a call on a business package and reply
ephemerally; all authorization and persistence live in that package.

The first such command is `/setup` (ADR-017): a one-shot server bootstrap
that creates the TORIN category, a private `torin-mod-log` channel, and a
`➕ ┊ Join to Create` voice hub, persisting their IDs in `guild_settings`
and `voice_configuration`. It is gated to guild owners / Manage Guild
holders. The orchestration lives in `internal/setup` (transport-free,
unit-tested behind the `GuildActions` port).

## 5. Domain model (authoritative entities)

```text
Guild ──1:N── GuildSettings (1:1 per guild, smart-default backed)
Guild ──1:N── ModerationCase ──0..1── Strike(s)
Guild ──1:N── Violation ──0..1── ModerationCase
Guild ──1:1── VoiceConfiguration ──1:N── TempVoiceChannel
Guild ──1:N── AutomationPolicy
Guild ──1:N── AuditLog
User   global identity cache (no per-guild duplication)
```

Separation invariant (critical): **Active Strike Memory ≠ Audit History**.
Strikes are a 7-day sliding window used for escalation; cases/violations/
audit logs are long-lived history. Expiry of a strike never deletes history.

Escalation decision (pure function, unit-tested):

```text
n = count(strikes where user, expires_at > now())
policy = escalation_table[clamp(n, 0..max)]  // from guild_settings, not code
decision = policy.action(severity, context)
```

## 6. State ownership matrix

| Data | Owner | Store | Lifetime |
|---|---|---|---|
| Cases, strikes, violations, audit | moderation | PostgreSQL | permanent / configurable |
| Spam counters, windows | antispam | Valkey | seconds–minutes (TTL) |
| Dedup keys, cooldowns | events/automation | Valkey | ≤ 15 min (TTL) |
| Distributed locks | scheduler/automation | Valkey | ≤ 60 s (TTL) |
| Temp voice registry | voice | PostgreSQL (+Valkey cache) | until deletion |
| Runtime queues | events | process memory | bounded |

Rule: nothing irreplaceable lives only in Valkey or in process RAM.

## 7. Concurrency model

- Fixed-size worker pools everywhere; goroutine count is observable and capped.
- All long-running loops accept `context.Context` and exit on cancellation.
- Backpressure: bounded channels; producers apply the overflow policy above.
- Locking discipline: DB-level uniqueness for idempotency; Valkey `SET NX PX`
  only for scheduler leadership and cross-instance action dedup.
- No shared mutable state between workers without synchronization; verified
  by `-race` in CI.

## 8. Shutdown sequence (normative)

```text
SIGTERM/SIGINT
 → stop gateway intake (unsubscribe, drain stop)
 → cancel root context (workers finish current item, bounded grace 30s)
 → stop scheduler jobs
 → close Discord session
 → close Valkey pool
 → close PostgreSQL pool
 → flush metrics/log buffers → exit(0); hard timeout guard 45s → exit(1)
```

## 9. Scaling path (design-for, do-not-build-yet)

- Instance statelessness already satisfied → N instances behind Valkey locks
  and PG uniqueness requires only: shard assignment (Discord sharding) +
  leader election for schedulers (already Valkey-based).
- Extraction seams: `discord` (transport), `events` (bus could become NATS),
  `storage` ports (repos can move behind RPC). Boundaries exist now; wiring
  stays single-binary until load evidence demands otherwise.
