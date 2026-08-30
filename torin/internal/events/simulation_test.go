package events_test

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/torin/torin/internal/core"
	"github.com/torin/torin/internal/events"
)

// Test10kSimulation blasts the Event Engine with massive concurrency
func Test10kSimulation(t *testing.T) {
	const burstSize = 10000

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelWarn}))
	cfg := events.Config{
		Workers:      100,
		QueueSize:    2000,
		CriticalWait: 50 * time.Millisecond,
		Critical:     map[core.EventType]bool{core.EventGuildMemberAdd: true},
	}
	engine := events.New(cfg, logger)

	var spamProcessed, criticalProcessed int64

	engine.Subscribe(core.EventMessageCreate, func(ctx context.Context, e core.Event) error {
		time.Sleep(2 * time.Millisecond)
		atomic.AddInt64(&spamProcessed, 1)
		return nil
	})
	engine.Subscribe(core.EventGuildMemberAdd, func(ctx context.Context, e core.Event) error {
		time.Sleep(5 * time.Millisecond)
		atomic.AddInt64(&criticalProcessed, 1)
		return nil
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		engine.Run(ctx)
	}()

	start := time.Now()
	var publishWg sync.WaitGroup
	publishWg.Add(burstSize)

	for i := 0; i < burstSize; i++ {
		go func(id int) {
			defer publishWg.Done()
			evt := core.Event{ID: fmt.Sprintf("evt-%d", id), GuildID: 1001, UserID: 2002}
			if id%10 == 0 {
				evt.Type = core.EventGuildMemberAdd
			} else {
				evt.Type = core.EventMessageCreate
			}
			_ = engine.Publish(ctx, evt)
		}(i)
	}
	publishWg.Wait()
	time.Sleep(500 * time.Millisecond)
	cancel()
	wg.Wait()

	stats := engine.Snapshot()
	t.Logf("Completed in %v", time.Since(start))
	t.Logf("Published: %d, Processed: %d, Shed: %d", stats.Published, stats.Processed, stats.Shed)

	if stats.Published != burstSize {
		t.Errorf("Expected %d published, got %d", burstSize, stats.Published)
	}
	if stats.Processed+stats.Shed != burstSize {
		t.Errorf("Accountability failed: processed (%d) + shed (%d) != %d", stats.Processed, stats.Shed, burstSize)
	}
}
