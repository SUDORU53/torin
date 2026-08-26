//go:build integration

package valkey

import (
	"context"
	"log/slog"
	"os"
	"testing"
	"time"
)

func testClient(t *testing.T) *Client {
	t.Helper()
	addr := os.Getenv("TORIN_TEST_VALKEY_ADDR")
	if addr == "" {
		t.Skip("TORIN_TEST_VALKEY_ADDR not set; skipping Valkey integration test")
	}

	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelWarn}))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	c, err := New(ctx, addr, 8, "", log)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(c.Close)
	return c
}

func TestIncrementWindow(t *testing.T) {
	c := testClient(t)
	ctx := context.Background()
	key := "test:incr:" + t.Name()

	n, err := c.IncrementWindow(ctx, key, 2*time.Second)
	if err != nil {
		t.Fatalf("IncrementWindow() error = %v", err)
	}
	if n != 1 {
		t.Fatalf("first increment = %d, want 1", n)
	}

	n, err = c.IncrementWindow(ctx, key, 2*time.Second)
	if err != nil {
		t.Fatalf("IncrementWindow() error = %v", err)
	}
	if n != 2 {
		t.Fatalf("second increment = %d, want 2", n)
	}
}

func TestIncrementWindowExpires(t *testing.T) {
	c := testClient(t)
	ctx := context.Background()
	key := "test:incr-ttl:" + t.Name()

	if _, err := c.IncrementWindow(ctx, key, 500*time.Millisecond); err != nil {
		t.Fatalf("IncrementWindow() error = %v", err)
	}
	time.Sleep(700 * time.Millisecond)

	n, err := c.IncrementWindow(ctx, key, 500*time.Millisecond)
	if err != nil {
		t.Fatalf("IncrementWindow() after expiry error = %v", err)
	}
	if n != 1 {
		t.Fatalf("counter after TTL expiry = %d, want 1 (window reset)", n)
	}
}

func TestMarkSeenDedup(t *testing.T) {
	c := testClient(t)
	ctx := context.Background()
	key := "test:dedup:" + t.Name()

	first, err := c.MarkSeen(ctx, key, 2*time.Second)
	if err != nil {
		t.Fatalf("MarkSeen() error = %v", err)
	}
	if !first {
		t.Fatal("first MarkSeen() should report true")
	}

	second, err := c.MarkSeen(ctx, key, 2*time.Second)
	if err != nil {
		t.Fatalf("MarkSeen() error = %v", err)
	}
	if second {
		t.Fatal("second MarkSeen() should report false (duplicate)")
	}
}

func TestAcquireLockMutualExclusion(t *testing.T) {
	c := testClient(t)
	ctx := context.Background()
	key := "test:lock:" + t.Name()

	got, err := c.AcquireLock(ctx, key, 2*time.Second)
	if err != nil {
		t.Fatalf("AcquireLock() error = %v", err)
	}
	if !got {
		t.Fatal("first AcquireLock() should succeed")
	}

	got, err = c.AcquireLock(ctx, key, 2*time.Second)
	if err != nil {
		t.Fatalf("AcquireLock() error = %v", err)
	}
	if got {
		t.Fatal("second AcquireLock() should fail while lock is held")
	}
}

func TestChecker(t *testing.T) {
	c := testClient(t)
	if status := c.Checker()(context.Background()); status != "ok" {
		t.Fatalf("Checker() = %v, want ok", status)
	}
}
