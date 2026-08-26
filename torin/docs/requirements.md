# TORIN — Requirements

Status: **Approved (Phase 0)**
Source: `TORIN — Enterprise Production Development Plan for Claude Code.md`

## 1. Product summary

TORIN is an autonomous enterprise-grade Discord automation and moderation platform.

Core principle:

> The administrator manages the community. TORIN handles technical operation,
> moderation and automation.

Any safe operation that can be automated must not require manual administrator
intervention.

## 2. Functional requirements

### FR-1 Event handling

All significant Discord events pass through a single Event Engine:

| Event | Notes |
|---|---|
| MESSAGE_CREATE / UPDATE / DELETE | primary anti-spam input |
| GUILD_MEMBER_JOIN / LEAVE / UPDATE | raid detection, onboarding |
| REACTION_ADD / REMOVE | reaction roles (later), spam |
| ROLE / CHANNEL updates | permission auditing |
| VOICE_STATE_UPDATE | temporary voice lifecycle |
| BAN / UNBAN / TIMEOUT events | audit reconciliation |
| INTERACTIONS / SLASH COMMANDS | control surface for admins |

Event Engine guarantees: normalization, routing, cancellation, timeout,
safe retries, idempotency, backpressure, bounded concurrency.

### FR-2 Moderation

- Actions: warn, timeout, kick, ban, unban, purge.
- Every punishment is a persisted moderation case with:
  `case_id, guild_id, user_id, action, reason, severity, source,
  created_at, expires_at`.
- `source` ∈ {`manual`, `automatic`, `system`}.
- Audit history is retained separately from strike memory (FR-3).

### FR-3 Strike system

- Active strike memory window: **7 days**.
- Default escalation policy (configurable per guild, never hardcoded in
  handlers):
  - 1 active strike → timeout 1 hour
  - 2 active strikes → timeout 24 hours
  - 3 consecutive active strikes → timeout 7 days
- A strike expires automatically at `expires_at`; no manual cleanup.
- Expired strikes remain in audit history but stop counting for escalation.

### FR-4 Anti-spam

High-performance subsystem detecting: flood, repeated messages, mention
spam, emoji spam, caps spam, link spam, invite spam, abnormal message
frequency, abnormal join patterns, raid-like behavior.

Pipeline: `event → counters/state → rule → violation → strike → punishment`.

Hot-path counters live in Valkey with TTL; authoritative violations live in
PostgreSQL.

### FR-5 Temporary voice

- Join-to-create channels, owner assignment, per-channel settings,
  navigation, random voice join.
- Empty channel → grace period → automatic deletion. No orphan channels.
- After restart TORIN reconciles its state against actual Discord state.

### FR-6 Autonomous operations (zero-config)

After first launch on a guild TORIN autonomously:
checks permissions → inspects guild structure → provisions resources →
applies safe permissions → activates baseline policies → starts monitoring
→ persists state.

TORIN self-services: strike expiry cleanup, temp voice deletion, ephemeral
state TTL, internal queue maintenance, connection recovery, technical
cleanup. None of these require an admin command.

### FR-7 Control surface

Slash commands for administrators (configuration by exception only).
Smart defaults apply when no explicit configuration exists.

## 3. Non-functional requirements

### NFR-1 Scale & performance

- Target: 10,000+ concurrent users, high Discord event throughput.
- Predictable p95/p99 latency; average latency alone is not acceptable.
- Bounded queues, bounded concurrency, backpressure under overload —
  never unbounded goroutines or OOM under burst.
- Performance budgets defined in `performance.md`; claims require
  measurement evidence.

### NFR-2 Reliability

- Self-healing for Gateway, Valkey, PostgreSQL, network, workers:
  detect → retry (bounded, exponential backoff) → reconnect → validate → resume.
- Controlled degradation during dependency outages (see `performance.md`,
  failure scenarios).
- Graceful shutdown ordering: stop intake → finish safe in-flight work →
  close Discord → close Valkey → close PostgreSQL → exit.

### NFR-3 Correctness

- Idempotency for all critical operations (one event must not produce two
  punishments). Enforced via unique idempotency keys at the storage layer.
- Priority order: correctness > reliability > predictable performance >
  scalability > feature count.

### NFR-4 Scalability

- Stateless application layer; all durable state externalized to
  PostgreSQL (authoritative) and Valkey (ephemeral).
- Multiple TORIN instances must be possible (`TORIN-1..N`) without local-RAM
  dependencies; Discord sharding accounted for in design (not premature).

### NFR-5 Security

- No hardcoded secrets/token; env/secret-based configuration only.
- Minimal Discord permissions; input validation; parameterized SQL only.
- Docker: private internal network; PostgreSQL/Valkey not published;
  multi-stage build; non-root runtime user.

### NFR-6 Observability

Structured logs, metrics (events/sec, latency percentiles, queue depth,
goroutines, GC, allocations, Discord API errors/rate limits/reconnects,
Valkey/PostgreSQL latency), health/readiness/liveness endpoints, tracing
hooks, CPU/memory/goroutine/mutex/block profiling support.

### NFR-7 Testing & verification

Unit (policies, rules, strikes, expiration, anti-spam, permissions),
integration (PostgreSQL, Valkey, Discord adapters, workflows, voice
lifecycle), race tests (`go test -race ./...`), benchmarks for critical
paths, load testing (10k simulated users + burst scenarios), failure
testing (dependency outages, restarts, duplicate events).

## 4. Explicit constraints

- Core language: **Go**. Other languages require separate architectural
  justification.
- Infrastructure: Docker + Compose, PostgreSQL, **Valkey** (not Redis).
- Do NOT introduce early: Kubernetes, Kafka/NATS/RabbitMQ, microservice
  splits, Valkey Cluster, PG replicas, separate API/Worker services.
  Code boundaries must permit later extraction.
- No fake implementations; no "critical TODO" placeholders where
  functionality is claimed.
- No optimization without measurement first.

## 5. Out of scope (initial phases)

Kubernetes deployment, horizontal sharding implementation, public REST API,
web dashboard, ML-based content classification, cross-guild analytics.
