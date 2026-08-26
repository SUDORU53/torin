// Package scheduler runs periodic autonomous maintenance jobs (plan §9,
// §28): strike expiry, temp-voice cleanup, and future stale-state sweeps.
// It is safe to run on multiple TORIN instances simultaneously: each tick
// is gated by a short-lived Valkey lock so exactly one instance executes a
// given job per interval (ADR-011).
package scheduler

import (
	"context"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"
)

// Locker acquires a short-lived leadership lock. internal/valkey.Client
// satisfies this via AcquireLock.
type Locker interface {
	AcquireLock(ctx context.Context, key string, ttl time.Duration) (bool, error)
}

// Job is one autonomous maintenance task.
type Job struct {
	Name     string
	Interval time.Duration
	// Jitter randomizes each tick's start (0..Jitter) so multiple
	// instances don't all attempt the lock in the same instant.
	Jitter time.Duration
	Run    func(ctx context.Context) error
}

// Scheduler owns the fixed set of registered jobs. Concurrency is bounded
// by construction: exactly one goroutine per registered job, never
// per-tick or per-event (plan §19).
type Scheduler struct {
	locker Locker
	jobs   []Job
	log    *slog.Logger
}

// New builds a Scheduler backed by locker for cross-instance coordination.
func New(locker Locker, log *slog.Logger) *Scheduler {
	return &Scheduler{locker: locker, log: log.With(slog.String("component", "scheduler"))}
}

// Register adds j. Call before Run; jobs cannot be added afterward.
func (s *Scheduler) Register(j Job) {
	s.jobs = append(s.jobs, j)
}

// Run starts all registered jobs and blocks until ctx is cancelled.
func (s *Scheduler) Run(ctx context.Context) error {
	var wg sync.WaitGroup
	for _, j := range s.jobs {
		wg.Add(1)
		go func(j Job) {
			defer wg.Done()
			s.runJob(ctx, j)
		}(j)
	}
	wg.Wait()
	return nil
}

func (s *Scheduler) runJob(ctx context.Context, j Job) {
	ticker := time.NewTicker(j.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.tick(ctx, j)
		}
	}
}

func (s *Scheduler) tick(ctx context.Context, j Job) {
	if j.Jitter > 0 {
		select {
		case <-time.After(time.Duration(rand.Int64N(int64(j.Jitter)))):
		case <-ctx.Done():
			return
		}
	}

	ok, err := s.locker.AcquireLock(ctx, "scheduler:"+j.Name, j.Interval)
	if err != nil {
		s.log.Warn("scheduler lock acquisition failed",
			slog.String("job", j.Name), slog.String("error", err.Error()))
		return
	}
	if !ok {
		return // another instance already owns this tick
	}

	runCtx, cancel := context.WithTimeout(ctx, j.Interval)
	defer cancel()

	if err := s.safeRun(runCtx, j); err != nil {
		s.log.Error("scheduled job failed",
			slog.String("job", j.Name), slog.String("error", err.Error()))
	}
}

// safeRun recovers panics so one broken job never takes down the process
// or other jobs (bounded blast radius, consistent with the Event Engine).
func (s *Scheduler) safeRun(ctx context.Context, j Job) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic in job %q: %v", j.Name, r)
		}
	}()
	return j.Run(ctx)
}
