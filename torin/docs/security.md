# TORIN — Security

Security posture for an autonomous moderation bot (plan §33). TORIN takes
**automated, irreversible-ish actions** (timeouts, bans), so the trust
boundary is: a compromised TORIN can harm real users. These controls apply.

## 1. Secrets management

- **`DISCORD_TOKEN`** is the only credential with external blast radius. It
  is read exclusively from the environment (`internal/config`); it is never
  logged, never written to disk, never embedded in the binary. Production
  must inject it from a secret manager / orchestrator secret, never a
  committed file.
- **PostgreSQL** auth travels in `POSTGRES_DSN` — same rule, inject at
  runtime; enable `sslmode=require` in production.
- **No hardcoded tokens anywhere in the tree.** Verified clean at Phase 11.
- **Valkey auth implemented (Phase 12):** `internal/valkey.New` accepts a
  password via `VALKEY_PASSWORD` (empty when the node is network-isolated
  without auth). Prefer network isolation *and* a strong ACL password in
  production; never expose Valkey on a public interface.

## 2. Principle of least privilege (Discord side)

- **Intents are minimal + explicit** (`internal/discord/session.go`):
  `GUILD_MESSAGES`, `GUILD_MEMBERS` (for bans/timeout targets), `GUILD_VOICE_STATES`.
  Privileged intents (`GUILD_MEMBERS`, `MESSAGE_CONTENT`) require a one-time
  Developer Portal toggle; missing them returns an actionable Gateway
  close-4014 error rather than silent malfunction (ADR-014).
- **Permission checks before mutating**: `internal/discord/enforcer.go`
  validates the bot actually holds the required Discord permission
  (kick/ban/manage messages/timeout) before issuing the action; the
  capability checks live in `internal/permissions` (bit-level, tested).
  Actions the bot cannot perform fail closed (logged, not silently skipped
  into an inconsistent state).
- **No self-action / no owner-action bugs**: escalation config is
  per-guild (`guild_settings.escalation` JSONB), never global hardcoded
  (architecture invariant). A guild admin controls their own ladder.

## 3. Data handling & privacy

- TORIN stores message *signals* (frequency, violation type) and action
  history, **not message content**, in PostgreSQL. Audit rows
  (`moderation_cases`) record what action was taken and why, not the
  message body — minimizes PII retention.
- All SQL is parameterized via `pgx` — **no string-built queries**, no SQL
  injection surface.
- Valkey caches (dedup seen-set, counters, leader lock) are TTL-bounded and
  contain no credentials.

## 4. Auditability (non-repudiation)

- **Every action is recorded durably** in `moderation_cases` *before* the
  external effect, via `CaseExecutor` running ahead of `DiscordExecutor`
  (architecture invariant). Even if the Discord call fails, the intent and
  decision are preserved for review.
- `AutomationEngine.Dispatch` is instrumented with counters
  (`dispatched`/`succeeded`/`already_handled`/`failed`) exposed on
  `/metrics`, so an operator can detect a spike in failed actions
  immediately.
- Idempotency key (`case_ref`) prevents double-punishment on redelivery
  (ADR-005); the dedup layer is the safety net against "acted twice."

## 5. Runtime hardening

- **`TORIN_PPROF` is rejected in production** by `config.Validate` — the
  heap/goroutine/CPU profilers can leak memory layout and are attack
  surface; never exposed publicly.
- **Graceful, bounded shutdown** on `SIGTERM`/`SIGINT` prevents
  mid-action termination from leaving Discord state out of sync.
- The process is **stateless and horizontally replicable**; no shared
  mutable in-memory state across replicas that an attacker could poison.
- Health endpoints (`/healthz`, `/readyz`, `/metrics`) are the only
  listeners besides the Discord Gateway; bind them to an internal network
  only — they are not authentication-protected by design (defense in depth:
  network isolation required).

## 6. Dependency & supply-chain

- Go modules with `go.sum` pinned. Add `go mod verify` to CI.
- Discord SDK is `discordgo` (vendored version pinned in `go.mod`).
- **Recommendation:** add Dependabot / `govulncheck` to CI; review
  `GOWASP`/Discord ToS alignment periodically (autonomous bans must stay
  within Discord's Developer Policy — human-in-the-loop configurable per
  guild).

## 7. Incident response

- Suspected compromise: rotate `DISCORD_TOKEN` immediately (revokes the
  bot), then redeploy. PostgreSQL holds the audit trail for forensics.
- Errant mass-action: because every action is in `moderation_cases` with a
  `case_ref`, a targeted reversal script (per-guild, per-time-window) can
  be written against that table — keep the schema stable for this reason.
