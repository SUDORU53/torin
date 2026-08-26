//go:build integration

package valkey

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"testing"
	"time"
)

func addrFromEnv() string { return os.Getenv("TORIN_TEST_VALKEY_ADDR") }

func benchClient(b *testing.B, addr string) *Client {
	b.Helper()
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelWarn}))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := New(ctx, addr, 16, "", log)
	if err != nil {
		b.Fatalf("New() error = %v", err)
	}
	b.Cleanup(c.Close)
	return c
}

// BenchmarkIncrementWindow measures the real round-trip cost of the
// anti-spam hot path (performance.md §3 budget: p99 < 5ms).
func BenchmarkIncrementWindow(b *testing.B) {
	addr := requireAddr(b)
	c := benchClient(b, addr)
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		key := fmt.Sprintf("bench:incr:%d", i%1000)
		if _, err := c.IncrementWindow(ctx, key, time.Second); err != nil {
			b.Fatalf("IncrementWindow() error = %v", err)
		}
	}
}

// BenchmarkMarkSeen measures the dedup/idempotency hot path cost — this
// call sits on the Event Engine's per-event dispatch path (ADR-005).
func BenchmarkMarkSeen(b *testing.B) {
	addr := requireAddr(b)
	c := benchClient(b, addr)
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		key := fmt.Sprintf("bench:seen:%d", i)
		if _, err := c.MarkSeen(ctx, key, time.Minute); err != nil {
			b.Fatalf("MarkSeen() error = %v", err)
		}
	}
}

func requireAddr(b *testing.B) string {
	b.Helper()
	addr := addrFromEnv()
	if addr == "" {
		b.Skip("TORIN_TEST_VALKEY_ADDR not set; skipping benchmark")
	}
	return addr
}
