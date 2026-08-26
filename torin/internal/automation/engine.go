// Package automation implements the Automation Engine and Action Executor
// (architecture.md pipeline: Decision → Action → Audit). It executes what
// the Policy Engine decided; it never decides anything itself.
package automation

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"

	"github.com/torin/torin/internal/policy"
)

// Executor applies one Decision (e.g. call the Discord API, persist a
// moderation case). Implementations must be idempotent on Decision.CaseRef
// (ADR-005): re-executing the same CaseRef must not double-punish.
type Executor interface {
	Execute(ctx context.Context, d policy.Decision) error
}

// AuditEntry is what gets recorded after (attempted) execution.
type AuditEntry struct {
	Decision policy.Decision
	Err      error // nil on success
}

// AuditRecorder persists an AuditEntry. internal/postgres provides the
// durable implementation (Phase 6); LogAuditRecorder below is a real,
// working implementation used until that lands — not a stub, since audit
// visibility via structured logs is itself a legitimate (if minimal)
// audit trail.
type AuditRecorder interface {
	Record(ctx context.Context, e AuditEntry) error
}

// LogAuditRecorder writes audit entries to the structured logger.
type LogAuditRecorder struct{ Log *slog.Logger }

// Record implements AuditRecorder.
func (r LogAuditRecorder) Record(_ context.Context, e AuditEntry) error {
	attrs := []slog.Attr{
		slog.Int64("guild_id", e.Decision.GuildID),
		slog.Int64("user_id", e.Decision.UserID),
		slog.String("action", string(e.Decision.Action)),
		slog.String("case_ref", e.Decision.CaseRef),
		slog.String("source", string(e.Decision.Source)),
	}
	if e.Err != nil {
		attrs = append(attrs, slog.String("error", e.Err.Error()))
		r.Log.LogAttrs(context.Background(), slog.LevelError, "automation action failed", attrs...)
		return nil
	}
	r.Log.LogAttrs(context.Background(), slog.LevelInfo, "automation action executed", attrs...)
	return nil
}

// Stats exposes cumulative Dispatch outcome counters (observability, plan §29).
type Stats struct {
	Dispatched     int64
	Succeeded      int64
	AlreadyHandled int64
	Failed         int64
}

// Engine runs every registered Executor for each Decision and always
// records an audit entry — actions never fail silently (plan §42).
type Engine struct {
	mu        sync.RWMutex
	executors []Executor

	audit AuditRecorder
	log   *slog.Logger

	dispatched, succeeded, alreadyHandled, failed int64
}

// New builds an Engine. audit must not be nil; pass LogAuditRecorder if no
// durable sink is wired yet. Additional executors can be attached later
// via AddExecutor (e.g. once a Discord session becomes available).
func New(audit AuditRecorder, log *slog.Logger, executors ...Executor) *Engine {
	return &Engine{
		executors: executors,
		audit:     audit,
		log:       log.With(slog.String("component", "automation-engine")),
	}
}

// AddExecutor appends ex to the execution chain. Safe to call concurrently
// with Dispatch (e.g. wiring the Discord executor after Open() succeeds
// while the engine is already running).
func (e *Engine) AddExecutor(ex Executor) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.executors = append(e.executors, ex)
}

// Dispatch executes d through every registered Executor in order, stopping
// at the first error, then always records an audit entry reflecting the
// outcome. ErrAlreadyHandled from an Executor (idempotent redelivery) is
// treated as success: remaining executors are skipped since the decision
// was already fully applied by a prior delivery.
func (e *Engine) Dispatch(ctx context.Context, d policy.Decision) error {
	atomic.AddInt64(&e.dispatched, 1)

	e.mu.RLock()
	executors := make([]Executor, len(e.executors))
	copy(executors, e.executors)
	e.mu.RUnlock()

	var execErr error
	alreadyHandled := false
	for _, ex := range executors {
		if err := ex.Execute(ctx, d); err != nil {
			if errors.Is(err, ErrAlreadyHandled) {
				execErr = nil
				alreadyHandled = true
				break
			}
			execErr = err
			e.log.Error("action executor failed",
				slog.String("case_ref", d.CaseRef), slog.String("error", err.Error()))
			break
		}
	}

	switch {
	case alreadyHandled:
		atomic.AddInt64(&e.alreadyHandled, 1)
	case execErr != nil:
		atomic.AddInt64(&e.failed, 1)
	default:
		atomic.AddInt64(&e.succeeded, 1)
	}

	if err := e.audit.Record(ctx, AuditEntry{Decision: d, Err: execErr}); err != nil {
		e.log.Error("audit recording failed", slog.String("error", err.Error()))
	}
	return execErr
}

// Snapshot returns a point-in-time copy of dispatch counters.
func (e *Engine) Snapshot() Stats {
	return Stats{
		Dispatched:     atomic.LoadInt64(&e.dispatched),
		Succeeded:      atomic.LoadInt64(&e.succeeded),
		AlreadyHandled: atomic.LoadInt64(&e.alreadyHandled),
		Failed:         atomic.LoadInt64(&e.failed),
	}
}
