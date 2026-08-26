# TORIN — Testing Strategy

How to verify TORIN at every level (plan §34, §43). Verified-green in CI
must include: `go build`, `go vet`, `gofmt`, unit tests, race tests, and
integration tests. Load tests are gating for performance, not correctness.

## 1. Layers

| Layer | Package / tag | What it covers |
|---|---|---|
| Unit | default builds | Pure functions: `normalize`, `Decide`, rule evaluation, `permissions`, `config` validation, `health` aggregation, `events` engine (in-memory), `scheduler` lock/jitter, `voice` logic. |
| Integration | `-tags=integration` | Real PostgreSQL (`internal/postgres`) and Valkey (`internal/valkey`) against live servers — migrations, repos, dedup, counters, locks. |
| Load | `-tags=loadtest` | `internal/loadtest`: 10k-user normal workload, spam burst with real PG writes, duplicate-event storm (idempotency). |
| Smoke | manual / CI job | Build `cmd/torin`, run with real deps, `curl /readyz` and `/metrics`. |
| Race | `go test -race` | Whole suite under the race detector (needs cgo / gcc on Windows). |

## 2. Running locally

Prereqs — start the dependencies (paths from `CLAUDE.md`):

```powershell
Start-Process -FilePath "D:\tools\pgsql\bin\pg_ctl.exe" -ArgumentList '-D','D:\tools\pgdata','-l','D:\tools\pg.log','-o','-p 5433','start' -WindowStyle Hidden
Start-Process -FilePath "D:\tools\Redis-8.10.1-Windows-x64-cygwin\redis-server.exe" -ArgumentList "/cygdrive/d/tools/redis-torin.conf" -WindowStyle Hidden
```

Standard loop (from repo root):

```powershell
$env:PATH = "D:\tools\mingw64\bin;D:\tools\go\bin;$env:PATH"; $env:CGO_ENABLED="1"
go build ./... ; go vet ./... ; gofmt -l .
go test ./...
go test -race ./...

# integration (needs the services above)
$env:TORIN_TEST_POSTGRES_DSN="postgres://torin@localhost:5433/torin?sslmode=disable"
$env:TORIN_TEST_VALKEY_ADDR="127.0.0.1:6390"
go test -tags=integration ./...

# load / performance
go test -tags=loadtest ./internal/loadtest/... -v -timeout 180s
```

> **Load-test gotcha:** event IDs in `internal/loadtest` include a
> run-nonce (`time.Now().UnixNano()`). Without it, a re-run inside the
> 10-minute dedup TTL makes every event look like a duplicate redelivery —
> a false positive that *looks* like a race bug but isn't.

## 3. Benchmarks

```powershell
go test ./internal/events -bench . -benchmem
go test -tags=integration ./internal/valkey/ -bench . -benchmem -run=NONE
```

Measured baselines (plan §44, see `docs/performance.md §0`):
Engine dispatch 821ns (routed) / 361ns (no subscriber); Valkey op ~0.2ms;
PostgreSQL active-strike query 0.565ms (Index Only Scan).

## 4. What has coverage today

- `internal/events` — backpressure shedding, dedup accuracy, snapshot stats.
- `internal/automation` — executor ordering, idempotency (`ErrAlreadyHandled`),
  audit recording, `Snapshot` counters (success/failure/already-handled).
- `internal/policy` — each anti-spam rule, `Decide` escalation ladder,
  active-strike math.
- `internal/voice` — join-to-create, empty-channel sweep, reconcile
  (caught a real early-return bug on `ErrNotFound`).
- `internal/health` — worst-wins aggregation, endpoint status, `/metrics`
  serving the registry.
- `internal/scheduler` — leader-lock single-execution, jitter, panic
  recovery, ctx-bound run.
- `internal/config` — fail-fast validation.
- `internal/permissions` — bit-level Discord permission checks.

## 5. Gaps / next tests (not yet written)

- `internal/discord` message-create normalization edge cases (mentions,
  attachments, replies) — covered indirectly via integration gateway tests
  only when a token is present; add pure-function unit tests on
  `normalize.go` payloads.
- End-to-end Discord action test ( needs `DISCORD_TOKEN` + privileged
  intents enabled in the portal; currently blocked — see ADR-014).
- Chaos/failure-injection test for the F1–F10 drills in `performance.md §6`
  (kill PostgreSQL mid-run, assert graceful degradation).

## 6. CI recommendation

```yaml
build:    go build ./... && go vet ./... && test -z "$(gofmt -l .)"
test:     go test ./... && go test -race ./...
integ:    go test -tags=integration ./...   # service containers
load:     go test -tags=loadtest ./internal/loadtest/... -timeout 180s
gate:     govulncheck ./... ; go mod verify
```
