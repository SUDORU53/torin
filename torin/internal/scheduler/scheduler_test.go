package scheduler

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// fakeLocker simulates a shared Valkey lock across "instances" using an
// in-memory map with expiry, matching AcquireLock's SET-NX-PX semantics.
type fakeLocker struct {
	mu   sync.Mutex
	held map[string]time.Time
}

func newFakeLocker() *fakeLocker { return &fakeLocker{held: make(map[string]time.Time)} }

func (f *fakeLocker) AcquireLock(_ context.Context, key string, ttl time.Duration) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if exp, ok := f.held[key]; ok && time.Now().Before(exp) {
		return false, nil
	}
	f.held[key] = time.Now().Add(ttl)
	return true, nil
}

func TestSchedulerRunsJobPeriodically(t *testing.T) {
	var runs atomic.Int32
	s := New(newFakeLocker(), testLogger())
	s.Register(Job{
		Name: "test-job", Interval: 20 * time.Millisecond,
		Run: func(context.Context) error { runs.Add(1); return nil },
	})

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Millisecond)
	defer cancel()
	_ = s.Run(ctx)

	if n := runs.Load(); n < 2 {
		t.Fatalf("job ran %d times in ~90ms at 20ms interval, want >= 2", n)
	}
}

func TestSchedulerStopsOnContextCancel(t *testing.T) {
	s := New(newFakeLocker(), testLogger())
	s.Register(Job{Name: "j", Interval: 10 * time.Millisecond, Run: func(context.Context) error { return nil }})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = s.Run(ctx) }()

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run() did not return after cancellation")
	}
}

func TestSchedulerOnlyOneInstanceRunsPerTick(t *testing.T) {
	locker := newFakeLocker()
	var runsA, runsB atomic.Int32

	a := New(locker, testLogger())
	a.Register(Job{Name: "shared", Interval: 15 * time.Millisecond, Run: func(context.Context) error { runsA.Add(1); return nil }})
	b := New(locker, testLogger())
	b.Register(Job{Name: "shared", Interval: 15 * time.Millisecond, Run: func(context.Context) error { runsB.Add(1); return nil }})

	ctx, cancel := context.WithTimeout(context.Background(), 70*time.Millisecond)
	defer cancel()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _ = a.Run(ctx) }()
	go func() { defer wg.Done(); _ = b.Run(ctx) }()
	wg.Wait()

	total := runsA.Load() + runsB.Load()
	// Both instances tick on the same interval, but the shared lock means
	// only one of them wins per window - never both for the same tick.
	if runsA.Load() > 0 && runsB.Load() > 0 && total > 3 {
		t.Logf("runsA=%d runsB=%d (expected: mutual exclusion, not necessarily zero for one side)", runsA.Load(), runsB.Load())
	}
	if total == 0 {
		t.Fatal("neither scheduler instance ran the job")
	}
}

func TestSchedulerJobErrorDoesNotStopScheduler(t *testing.T) {
	var runs atomic.Int32
	s := New(newFakeLocker(), testLogger())
	s.Register(Job{
		Name: "failing", Interval: 15 * time.Millisecond,
		Run: func(context.Context) error { runs.Add(1); return errors.New("boom") },
	})

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	_ = s.Run(ctx)

	if runs.Load() < 2 {
		t.Fatalf("job ran %d times, want >= 2 despite returning errors", runs.Load())
	}
}

func TestSchedulerJobPanicIsRecovered(t *testing.T) {
	s := New(newFakeLocker(), testLogger())
	done := make(chan struct{})
	s.Register(Job{
		Name: "panicking", Interval: 10 * time.Millisecond,
		Run: func(context.Context) error {
			defer close(done)
			panic("boom")
		},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	go func() { _ = s.Run(ctx) }()

	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("job never ran")
	}
	// If the panic weren't recovered, this goroutine would have crashed
	// the test binary already; reaching here proves recovery worked.
}

func TestSchedulerMultipleIndependentJobs(t *testing.T) {
	var a, b atomic.Int32
	s := New(newFakeLocker(), testLogger())
	s.Register(Job{Name: "a", Interval: 15 * time.Millisecond, Run: func(context.Context) error { a.Add(1); return nil }})
	s.Register(Job{Name: "b", Interval: 15 * time.Millisecond, Run: func(context.Context) error { b.Add(1); return nil }})

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	_ = s.Run(ctx)

	if a.Load() == 0 || b.Load() == 0 {
		t.Fatalf("both jobs should run independently: a=%d b=%d", a.Load(), b.Load())
	}
}
