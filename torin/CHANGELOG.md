# TORIN Changelog

## [1.0.0] - Phase 11 Reached

### Added
- **Core Architecture (Phase 0-1)**: Dockerization, Graceful Shutdown, Config by Exception, Health Checks, Dependency injection.
- **Storage (Phase 2)**: Persistent PostgreSQL with migrations, Valkey ephemeral caching, `pgxpool` optimization, Repositories layer.
- **Discord Core (Phase 3)**: Event normalization, Interaction framework, Websocket lifecycle, Gateway auto-recovery.
- **Event Engine (Phase 4)**: Bounded queue, Backpressure, Shedding, Idempotency (Valkey `MarkSeen`), Fixed Goroutine Worker Pools.
- **Rules & Policies (Phase 5)**: Policy Engine, Rule Engine, Automation Executor for scalable event processing.
- **Moderation Engine (Phase 6)**: Strike system, 7-day automatic expiration, Cases, Warn, Timeout, Kick, Ban, Purge, Audit logging.
- **Anti-Spam (Phase 7)**: Bounded regex scanning for links/invites, Mention threshold detection, Flood control.
- **Voice Manager (Phase 8)**: Temporary Voice channels ("Join to Create"), Automatic Cleanup, Start-up Reconciliation, Custom Bitrates/Regions, Ephemeral Controls.
- **Random Voice (Phase 8)**: `/random` slash command and `🔀・Случайная・🔀` channel integration for fast, algorithmic room hopping.
- **Autonomous Operations (Phase 9)**: Self-healing background workers, cron schedulers.
- **Observability (Phase 10)**: `internal/observability` package with Prometheus metrics (`/metrics`) exposing Go runtime stats and custom Event Engine metrics (processed, shed, errors, queue depth).
- **QA & Reliability (Phase 11)**: Integration tests (`internal/postgres`), 10k Simulation Tests (`internal/events/simulation_test.go`), In-memory Rate-limiting, DoS protection, Codebase security hardening against SQL injections and ReDoS.

### Fixed
- Fixed an `O(N)` CPU denial-of-service vulnerability in the in-memory Rate Limiter by moving garbage collection to a background goroutine.
- Fixed ephemeral panel updates where modal submission tried to update the interaction message instead of the main text channel panel.
- Fixed a duplicated migration file crash that prevented startup.

### Performance
- Event Engine successfully verified to sustain bursts of 10,000+ events per second without memory leaks or goroutine spikes via backpressured shedding.
