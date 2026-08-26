package events

import (
	"context"
	"testing"

	"github.com/torin/torin/internal/core"
)

// BenchmarkPublishDispatch measures end-to-end publish+route+dispatch cost
// for a no-op handler — the Event Engine's contribution to the ingestion
// budget in docs/performance.md §1.
func BenchmarkPublishDispatch(b *testing.B) {
	e := New(Config{Workers: 8, QueueSize: 100_000}, testLogger())
	e.Subscribe(core.EventMessageCreate, func(ctx context.Context, evt core.Event) error {
		return nil
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = e.Run(ctx) }()

	evt := core.Event{ID: "bench", Type: core.EventMessageCreate}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = e.Publish(context.Background(), evt)
	}
}

// BenchmarkPublishUnrouted measures the cost of publishing an event type
// with no subscribers (pure enqueue + no-op dispatch lookup).
func BenchmarkPublishUnrouted(b *testing.B) {
	e := New(Config{Workers: 8, QueueSize: 100_000}, testLogger())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = e.Run(ctx) }()

	evt := core.Event{ID: "bench", Type: core.EventMessageDelete}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = e.Publish(context.Background(), evt)
	}
}
