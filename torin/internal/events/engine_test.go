package events

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/torin/torin/internal/core"
)

func testLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func runEngine(t *testing.T, e *Engine) context.CancelFunc {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = e.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("engine did not stop after cancellation")
		}
	})
	return cancel
}

func TestPublishRoutesToSubscriber(t *testing.T) {
	e := New(Config{Workers: 2}, testLogger())
	runEngine(t, e)

	var got atomic.Int32
	done := make(chan struct{})
	e.Subscribe(core.EventMessageCreate, func(ctx context.Context, evt core.Event) error {
		got.Add(1)
		close(done)
		return nil
	})

	if err := e.Publish(context.Background(), core.Event{ID: "1", Type: core.EventMessageCreate}); err != nil {
		t.Fatalf("Publish() error = %v", err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("handler was not called")
	}
	if got.Load() != 1 {
		t.Fatalf("handler called %d times, want 1", got.Load())
	}
}

func TestMultipleSubscribersAllCalled(t *testing.T) {
	e := New(Config{Workers: 2}, testLogger())
	runEngine(t, e)

	var wg sync.WaitGroup
	wg.Add(2)
	e.Subscribe(core.EventMessageCreate, func(ctx context.Context, evt core.Event) error { wg.Done(); return nil })
	e.Subscribe(core.EventMessageCreate, func(ctx context.Context, evt core.Event) error { wg.Done(); return nil })

	_ = e.Publish(context.Background(), core.Event{ID: "1", Type: core.EventMessageCreate})

	waitOrTimeout(t, &wg, time.Second)
}

func TestUnroutedEventTypeIsIgnored(t *testing.T) {
	e := New(Config{Workers: 1}, testLogger())
	runEngine(t, e)

	if err := e.Publish(context.Background(), core.Event{ID: "1", Type: core.EventMessageDelete}); err != nil {
		t.Fatalf("Publish() error = %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	if s := e.Snapshot(); s.Processed != 0 {
		t.Fatalf("Processed = %d, want 0 (no subscribers)", s.Processed)
	}
}

func TestBackpressureShedsNonCritical(t *testing.T) {
	block := make(chan struct{})
	e := New(Config{Workers: 1, QueueSize: 1}, testLogger())
	e.Subscribe(core.EventMessageCreate, func(ctx context.Context, evt core.Event) error {
		<-block
		return nil
	})
	runEngine(t, e)
	defer close(block)

	// First publish is picked up by the single worker and blocks it.
	if err := e.Publish(context.Background(), core.Event{ID: "1", Type: core.EventMessageCreate}); err != nil {
		t.Fatalf("Publish() 1 error = %v", err)
	}
	time.Sleep(50 * time.Millisecond) // let the worker pick it up

	// Second fills the queue (capacity 1).
	if err := e.Publish(context.Background(), core.Event{ID: "2", Type: core.EventMessageCreate}); err != nil {
		t.Fatalf("Publish() 2 error = %v", err)
	}

	// Third must shed: worker busy, queue full, not critical.
	err := e.Publish(context.Background(), core.Event{ID: "3", Type: core.EventMessageCreate})
	if !errors.Is(err, core.ErrShed) {
		t.Fatalf("Publish() 3 error = %v, want core.ErrShed", err)
	}
	if s := e.Snapshot(); s.Shed != 1 {
		t.Fatalf("Shed = %d, want 1", s.Shed)
	}
}

func TestCriticalEventBlocksThenSheds(t *testing.T) {
	block := make(chan struct{})
	e := New(Config{
		Workers: 1, QueueSize: 1,
		CriticalWait: 50 * time.Millisecond,
		Critical:     map[core.EventType]bool{core.EventGuildBanAdd: true},
	}, testLogger())
	e.Subscribe(core.EventGuildBanAdd, func(ctx context.Context, evt core.Event) error {
		<-block
		return nil
	})
	runEngine(t, e)
	defer close(block)

	_ = e.Publish(context.Background(), core.Event{ID: "1", Type: core.EventGuildBanAdd})
	time.Sleep(50 * time.Millisecond)
	_ = e.Publish(context.Background(), core.Event{ID: "2", Type: core.EventGuildBanAdd}) // fills queue

	start := time.Now()
	err := e.Publish(context.Background(), core.Event{ID: "3", Type: core.EventGuildBanAdd})
	elapsed := time.Since(start)

	if !errors.Is(err, core.ErrShed) {
		t.Fatalf("Publish() error = %v, want core.ErrShed after critical wait", err)
	}
	if elapsed < 40*time.Millisecond {
		t.Fatalf("critical publish returned too fast (%s); should have waited ~CriticalWait", elapsed)
	}
}

func TestHandlerPanicIsRecovered(t *testing.T) {
	e := New(Config{Workers: 1}, testLogger())
	done := make(chan struct{})
	e.Subscribe(core.EventMessageCreate, func(ctx context.Context, evt core.Event) error {
		defer close(done)
		panic("boom")
	})
	runEngine(t, e)

	_ = e.Publish(context.Background(), core.Event{ID: "1", Type: core.EventMessageCreate})
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("handler was not invoked")
	}
	time.Sleep(20 * time.Millisecond) // allow counter update after panic recovery
	if s := e.Snapshot(); s.Panicked != 1 {
		t.Fatalf("Panicked = %d, want 1", s.Panicked)
	}
}

func TestHandlerTimeoutIsEnforced(t *testing.T) {
	e := New(Config{Workers: 1, HandlerTimeout: 30 * time.Millisecond}, testLogger())
	var sawDeadline atomic.Bool
	done := make(chan struct{})
	e.Subscribe(core.EventMessageCreate, func(ctx context.Context, evt core.Event) error {
		defer close(done)
		<-ctx.Done()
		sawDeadline.Store(true)
		return ctx.Err()
	})
	runEngine(t, e)

	_ = e.Publish(context.Background(), core.Event{ID: "1", Type: core.EventMessageCreate})
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("handler did not observe ctx cancellation")
	}
	if !sawDeadline.Load() {
		t.Fatal("handler should have seen ctx.Done() from the per-handler timeout")
	}
}

func TestErroredHandlerIsCounted(t *testing.T) {
	e := New(Config{Workers: 1}, testLogger())
	done := make(chan struct{})
	e.Subscribe(core.EventMessageCreate, func(ctx context.Context, evt core.Event) error {
		defer close(done)
		return errors.New("handler failure")
	})
	runEngine(t, e)

	_ = e.Publish(context.Background(), core.Event{ID: "1", Type: core.EventMessageCreate})
	<-done
	time.Sleep(20 * time.Millisecond)
	if s := e.Snapshot(); s.Errored != 1 {
		t.Fatalf("Errored = %d, want 1", s.Errored)
	}
}

// fakeDeduper implements Deduper in memory for tests.
type fakeDeduper struct {
	mu   sync.Mutex
	seen map[string]bool
}

func (f *fakeDeduper) MarkSeen(_ context.Context, key string, _ time.Duration) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.seen == nil {
		f.seen = make(map[string]bool)
	}
	if f.seen[key] {
		return false, nil
	}
	f.seen[key] = true
	return true, nil
}

func TestDedupSkipsDuplicateEvent(t *testing.T) {
	dd := &fakeDeduper{}
	e := New(Config{Workers: 1, Dedup: dd}, testLogger())

	var calls atomic.Int32
	e.Subscribe(core.EventMessageCreate, func(ctx context.Context, evt core.Event) error {
		calls.Add(1)
		return nil
	})
	runEngine(t, e)

	_ = e.Publish(context.Background(), core.Event{ID: "dup-1", Type: core.EventMessageCreate})
	_ = e.Publish(context.Background(), core.Event{ID: "dup-1", Type: core.EventMessageCreate})

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if e.Snapshot().Processed+e.Snapshot().Duplicate >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if calls.Load() != 1 {
		t.Fatalf("handler called %d times, want 1 (second was a duplicate)", calls.Load())
	}
	if s := e.Snapshot(); s.Duplicate != 1 {
		t.Fatalf("Duplicate = %d, want 1", s.Duplicate)
	}
}

func TestRunStopsOnContextCancel(t *testing.T) {
	e := New(Config{Workers: 4}, testLogger())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = e.Run(ctx) }()

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run() did not return after context cancellation")
	}
}

func waitOrTimeout(t *testing.T, wg *sync.WaitGroup, d time.Duration) {
	t.Helper()
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatal("timed out waiting for WaitGroup")
	}
}
