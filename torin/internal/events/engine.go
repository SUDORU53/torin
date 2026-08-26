// Package events implements the Event Engine (architecture.md §4): a
// bounded, backpressured router from normalized core.Event values to
// subscriber handlers, with fixed worker pools and per-event idempotency.
package events

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/torin/torin/internal/core"
)

// Handler processes one event. It must respect ctx cancellation/deadline
// and must not spawn unbounded goroutines (plan §19).
type Handler func(ctx context.Context, e core.Event) error

// Deduper marks an idempotency key as seen, returning true the first time
// and false on redelivery. internal/valkey.Client satisfies this.
type Deduper interface {
	MarkSeen(ctx context.Context, key string, ttl time.Duration) (bool, error)
}

// Config tunes the engine. Zero values fall back to safe defaults.
type Config struct {
	Workers        int           // fixed worker pool size
	QueueSize      int           // bounded queue capacity
	HandlerTimeout time.Duration // per-handler deadline
	CriticalWait   time.Duration // max blocking wait for critical events under saturation
	DedupTTL       time.Duration // idempotency window
	Dedup          Deduper       // optional; nil disables engine-level dedup
	// Critical marks event types that should block-with-deadline instead
	// of shedding immediately when the queue is full (moderation-relevant
	// events vs. best-effort telemetry-class events, architecture.md §4).
	Critical map[core.EventType]bool
}

const (
	defaultWorkers        = 32
	defaultQueueSize      = 10_000
	defaultHandlerTimeout = 5 * time.Second
	defaultCriticalWait   = 200 * time.Millisecond
	defaultDedupTTL       = 10 * time.Minute
)

func (c Config) withDefaults() Config {
	if c.Workers <= 0 {
		c.Workers = defaultWorkers
	}
	if c.QueueSize <= 0 {
		c.QueueSize = defaultQueueSize
	}
	if c.HandlerTimeout <= 0 {
		c.HandlerTimeout = defaultHandlerTimeout
	}
	if c.CriticalWait <= 0 {
		c.CriticalWait = defaultCriticalWait
	}
	if c.DedupTTL <= 0 {
		c.DedupTTL = defaultDedupTTL
	}
	return c
}

type job struct {
	ctx context.Context
	evt core.Event
}

// Stats exposes counters for observability (metrics wiring lands with
// Phase 10; these are the raw numbers it will export).
type Stats struct {
	Published int64
	Processed int64
	Shed      int64
	Duplicate int64
	Panicked  int64
	Errored   int64
}

// Engine is the bounded, worker-pooled event router.
type Engine struct {
	cfg Config
	log *slog.Logger

	mu          sync.RWMutex
	subscribers map[core.EventType][]Handler

	queue chan job
	wg    sync.WaitGroup

	published int64
	processed int64
	shed      int64
	duplicate int64
	panicked  int64
	errored   int64
}

// New builds an Engine. Call Run to start the worker pool.
func New(cfg Config, log *slog.Logger) *Engine {
	cfg = cfg.withDefaults()
	return &Engine{
		cfg:         cfg,
		log:         log.With(slog.String("component", "event-engine")),
		subscribers: make(map[core.EventType][]Handler),
		queue:       make(chan job, cfg.QueueSize),
	}
}

// Subscribe registers h for events of type t. Not safe to call
// concurrently with Publish for the same type in a way that assumes
// immediate visibility beyond Go's memory model guarantees (use during
// startup wiring, before Run).
func (e *Engine) Subscribe(t core.EventType, h Handler) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.subscribers[t] = append(e.subscribers[t], h)
}

// Run starts the fixed worker pool. It blocks until ctx is cancelled, then
// waits for in-flight handler calls to finish (workers observe ctx via the
// per-handler timeout context, which is itself derived from ctx).
func (e *Engine) Run(ctx context.Context) error {
	for i := 0; i < e.cfg.Workers; i++ {
		e.wg.Add(1)
		go e.worker(ctx)
	}
	<-ctx.Done()
	e.wg.Wait()
	return nil
}

func (e *Engine) worker(ctx context.Context) {
	defer e.wg.Done()
	for {
		select {
		case <-ctx.Done():
			return
		case j, ok := <-e.queue:
			if !ok {
				return
			}
			e.dispatch(ctx, j)
		}
	}
}

// Publish enqueues an event for routing. Overflow policy (architecture.md
// §4, ADR-008): non-critical events shed immediately under saturation;
// critical events block up to CriticalWait, then shed. Publish never
// blocks unboundedly and never spawns a goroutine per event.
func (e *Engine) Publish(ctx context.Context, evt core.Event) error {
	atomic.AddInt64(&e.published, 1)
	j := job{ctx: ctx, evt: evt}

	select {
	case e.queue <- j:
		return nil
	default:
	}

	if e.cfg.Critical[evt.Type] {
		timer := time.NewTimer(e.cfg.CriticalWait)
		defer timer.Stop()
		select {
		case e.queue <- j:
			return nil
		case <-timer.C:
		case <-ctx.Done():
			atomic.AddInt64(&e.shed, 1)
			return ctx.Err()
		}
	}

	atomic.AddInt64(&e.shed, 1)
	e.log.Warn("event shed under backpressure",
		slog.String("event_type", string(evt.Type)), slog.String("event_id", evt.ID))
	return core.ErrShed
}

func (e *Engine) dispatch(parent context.Context, j job) {
	if e.cfg.Dedup != nil && j.evt.ID != "" {
		seen, err := e.cfg.Dedup.MarkSeen(parent, "evt:"+j.evt.ID, e.cfg.DedupTTL)
		if err != nil {
			e.log.Warn("dedup check failed; processing anyway",
				slog.String("error", err.Error()), slog.String("event_id", j.evt.ID))
		} else if !seen {
			atomic.AddInt64(&e.duplicate, 1)
			return
		}
	}

	e.mu.RLock()
	handlers := e.subscribers[j.evt.Type]
	e.mu.RUnlock()
	if len(handlers) == 0 {
		return
	}

	ctx, cancel := context.WithTimeout(parent, e.cfg.HandlerTimeout)
	defer cancel()

	for _, h := range handlers {
		e.callHandler(ctx, h, j.evt)
	}
	atomic.AddInt64(&e.processed, 1)
}

func (e *Engine) callHandler(ctx context.Context, h Handler, evt core.Event) {
	defer func() {
		if r := recover(); r != nil {
			atomic.AddInt64(&e.panicked, 1)
			e.log.Error("panic in event handler",
				slog.Any("recover", r), slog.String("event_type", string(evt.Type)))
		}
	}()
	if err := h(ctx, evt); err != nil {
		atomic.AddInt64(&e.errored, 1)
		e.log.Error("event handler error",
			slog.String("event_type", string(evt.Type)),
			slog.String("event_id", evt.ID), slog.String("error", err.Error()))
	}
}

// QueueDepth returns the current number of buffered, undispatched events.
func (e *Engine) QueueDepth() int { return len(e.queue) }

// Snapshot returns a point-in-time copy of engine counters.
func (e *Engine) Snapshot() Stats {
	return Stats{
		Published: atomic.LoadInt64(&e.published),
		Processed: atomic.LoadInt64(&e.processed),
		Shed:      atomic.LoadInt64(&e.shed),
		Duplicate: atomic.LoadInt64(&e.duplicate),
		Panicked:  atomic.LoadInt64(&e.panicked),
		Errored:   atomic.LoadInt64(&e.errored),
	}
}
