# TORIN — Performance Strategy

Status: **Approved (Phase 0); measured (Phase 10)**
Principle: performance is architecture from day one, but **optimization only
follows measurement**. Numbers below are initial budgets to validate in
Phase 4+; they are hypotheses until benchmarked.

## 0. Phase 10 measurements (real dependencies, this machine)

Environment: AMD Ryzen 5 3600 (6c/12t), local PostgreSQL 17.6 and a
Valkey-protocol-compatible Redis 8.10.1 node, both loopback TCP (not Unix
socket, not the Docker bridge network production uses — expect production
Compose numbers to differ, re-measure there before trusting these for
capacity planning).

| Measurement | Result | vs. budget |
|---|---|---|
| Valkey `IncrementWindow` (SET NX + INCR pipelined) | 194.5 µs/op, 9 allocs | ✅ well under 5ms p99 budget (§1) |
| Valkey `MarkSeen` (dedup SET NX PX) | 177.2 µs/op, 4 allocs | ✅ under budget |
| PostgreSQL active-strike query (`idx_strikes_active`, 3000 rows in table) | **Index Only Scan**, 0.565ms execution (`EXPLAIN ANALYZE`) | ✅ under 8ms p95 budget (§1) |
| Event Engine dispatch, no I/O (`BenchmarkPublishDispatch`) | 821 ns/op, 3 allocs | ✅ under 1ms budget |
| Event Engine dispatch, no subscriber (`BenchmarkPublishUnrouted`) | 361 ns/op, 0 allocs | ✅ |
| 10k-user normal workload, full pipeline incl. Valkey dedup (`internal/loadtest`) | enqueue: 306k events/sec; dispatch p50=254ms p95=483ms p99=503ms; 0 shed | ⚠️ see finding below |
| Spam burst: 200 users × 20 msgs (4000 events) incl. real PostgreSQL case+strike writes | enqueue: 960k events/sec; dispatch p50=1.0s p95=1.39s p99=1.43s; 3000/4000 escalation decisions, 0 errors | informational (background moderation path, not user-facing latency) |
| Duplicate-event storm: 2000 unique IDs × 3x redelivery (6000 published) | handler invoked exactly 2000 times (100% dedup accuracy) | ✅ ADR-005 holds under load |

**Finding:** per-operation Valkey latency (≈0.2ms) is far below budget, but
the *engine-level* dispatch latency for a 10k-event burst reached ~250–500ms
p50/p99. Root cause: every dispatched event calls `Deduper.MarkSeen` (one
synchronous Valkey round-trip) before reaching subscribers, and with a fixed
64-worker pool this serializes to roughly `10,000 / 64 × RTT`. This is
architecturally correct (bounded concurrency, no unbounded goroutines) but
means **dedup RTT, not routing, dominates burst latency**. Not a regression —
the original §1 budget table only priced *routing* overhead, not the
mandatory idempotency check ADR-005 requires on every event. Options for a
future optimization pass (do not implement without a concrete complaint):
raise default worker count, batch dedup checks via `DoMulti` across a small
window, or skip engine-level dedup for event types whose handlers are
already idempotent downstream (e.g., read-only audit logging).
No action taken now — correctness and safety hold; this is recorded per the
"measure before optimizing" rule, not acted on speculatively.

Reproduce: `go test -tags=loadtest ./internal/loadtest/... -v -timeout 120s`
with `TORIN_TEST_VALKEY_ADDR` and `TORIN_TEST_POSTGRES_DSN` set.

## 1. Budgets (initial targets, to be measured)

| Path | p50 | p95 | p99 | Notes |
|---|---|---|---|---|
| Event ingestion → routing dispatch (in-proc) | < 100 µs | < 500 µs | < 1 ms | channel send + routing table lookup |
| Anti-spam counter update (Valkey INCR+EXPIRE pipelined) | < 0.5 ms | < 2 ms | < 5 ms | same-AZ; one round-trip per message |
| Rule evaluation (pure, in-memory) | < 50 µs | < 200 µs | < 1 ms | no I/O inside rules |
| Policy decision (cached settings + active-strike read) | < 2 ms | < 8 ms | < 20 ms | PG partial index hit |
| Moderation action dispatch → Discord API ack | — | < 300 ms | < 800 ms | dominated by Discord; bounded retries |
| End-to-end spam detection → punishment | < 150 ms | < 400 ms | < 750 ms | burst: 500 msg/s sustained |
| Scheduler tick overhead | — | — | jittered ±10% | never aligned bursts |

Load profile for validation (Phase 10): normal load, message burst,
spam burst, raid-like join burst, moderation burst, voice churn,
dependency latency injection, duplicate-event storm, restart mid-burst.

## 2. Resource ceilings

- Goroutines: worker pools fixed at startup; total goroutine count metric
  must stay flat under load (alert on > 2× baseline).
- Queues: event queue depth cap 10k; overflow policy documented in
  `architecture.md` §4. Queue depth exported as metric.
- Memory: bounded by queue caps + pool sizes; RSS target < 512 MB under
  Phase-10 load profile (validate, don't assume).
- Allocations: hot paths allocation-profiled; no `[]byte`/string churn in
  per-message code without profiling evidence.

## 3. Valkey usage rules

- Pipelining mandatory where ≥2 commands share a round-trip opportunity
  (e.g., `INCR` + `EXPIRE NX`).
- Every ephemeral key has TTL; no key without expiry except explicit locks
  (`PX` always set).
- Pool size bounded (default 16); command timeout 250ms.
- Metrics: command latency histogram, pool saturation, error rate, hit/miss
  where applicable.

## 4. PostgreSQL usage rules

- Hot read = active strikes via partial index (see database.md §4).
- Statement timeout 5s; acquire timeout 2s; pool max 20 (config).
- No N+1: batch fetches (`WHERE user_id = ANY($1)`).
- Measure first: any optimization PR must attach before/after
  `EXPLAIN ANALYZE` or benchmark output.

## 5. Profiling & verification tooling

- `net/http/pprof` wired on the health listener at `/debug/pprof/*`, gated
  by `TORIN_PPROF=true` and rejected outright in production by
  `config.Validate` (internal/health/health.go). CPU/heap/goroutine/block
  profiles available via `go tool pprof http://<health_addr>/debug/pprof/...`.
- Benchmarks required for: event router, anti-spam evaluators, strike
  escalation function, dedup filter.
- CI gates: `go test -race ./...`; benchmarks run nightly, regressions >20%
  block merge (once baseline exists).
- Load harness: synthetic event injector feeding the Event Engine directly
  (no Discord dependency), plus full-stack scenario runs against Compose.

## 6. Failure scenarios & controlled degradation

| # | Scenario | Expected behavior |
|---|---|---|
| F1 | Valkey unavailable | anti-spam switches to in-memory per-instance counters (degraded, logged, metric `degraded_mode=1`); moderation continues (PG-backed); reconnect loop w/ backoff |
| F2 | Valkey latency spike (>100ms p99) | circuit opens after threshold; fallback as F1; recovers on probe success |
| F3 | PostgreSQL unavailable | enforcement actions still execute via cached policies but are NOT persisted? **No** — persistence is authoritative: actions queue in bounded retry queue; new-case decisions pause with clear health=FAIL; gateway stays up; recovery drains queue idempotently (case_ref uniqueness protects) |
| F4 | PG latency spike | statement timeout fires → treated as F3 path for affected ops; no pile-up due to bounded queues |
| F5 | Gateway disconnect | resume/reconnect w/ backoff + jitter; events during gap recovered via Discord replay where available; gap window recorded to audit |
| F6 | Duplicate events (redelivery) | dedup window + DB unique keys ⇒ exactly-once effect |
| F7 | Worker overload | queue fills → backpressure → shed non-critical + counter; critical blocked-with-deadline; system responsive |
| F8 | TORIN restart / container crash | stateless startup; temp-voice reconciliation vs Discord truth; queued-but-unexecuted decisions reloaded from PG pending queue |
| F9 | Discord API rate-limit / 5xx | Action Executor honors headers, bounded retries w/ exponential backoff, then audit entry `action_failed` (never silent drop) |
| F10 | Clock skew | all comparisons server-side (`now()` from PG where ordering matters) |

Every scenario gets a failure test in Phase 11 (plan §39).

## 7. Explicitly forbidden

- Unbounded channels/goroutine spawn per event.
- Retries without cap/backoff.
- Blocking calls (sync HTTP, file I/O) in event hot path.
- Optimization without a measurement artifact attached.
