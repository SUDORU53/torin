//go:build loadtest

// Package loadtest drives the real Event → Rule → Policy → Automation
// pipeline with synthetic load, bypassing Discord entirely (performance.md
// §5: "synthetic event injector feeding the Event Engine directly").
// Requires live Valkey (TORIN_TEST_VALKEY_ADDR); the moderation-burst
// scenario additionally requires PostgreSQL (TORIN_TEST_POSTGRES_DSN).
//
// Run: go test -tags=loadtest ./internal/loadtest/... -v -timeout 120s
package loadtest

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/torin/torin/internal/automation"
	"github.com/torin/torin/internal/config"
	"github.com/torin/torin/internal/core"
	"github.com/torin/torin/internal/events"
	"github.com/torin/torin/internal/policy"
	"github.com/torin/torin/internal/postgres"
	"github.com/torin/torin/internal/storage"
	"github.com/torin/torin/internal/valkey"
	"github.com/torin/torin/migrations"
)

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// runNonce disambiguates event IDs across repeated test runs so a prior
// run's still-live dedup TTL in Valkey never masquerades as redelivery.
var runNonce = time.Now().UnixNano()

// latencyRecorder collects handler-observed latencies for percentile
// reporting. Mutex-guarded: contention here is test overhead, not part of
// the measured path (OccurredAt is stamped before Publish).
type latencyRecorder struct {
	mu      sync.Mutex
	samples []time.Duration
}

func (r *latencyRecorder) add(d time.Duration) {
	r.mu.Lock()
	r.samples = append(r.samples, d)
	r.mu.Unlock()
}

func percentile(samples []time.Duration, p float64) time.Duration {
	if len(samples) == 0 {
		return 0
	}
	idx := int(float64(len(samples)-1) * p)
	return samples[idx]
}

func (r *latencyRecorder) report(t *testing.T, label string) {
	r.mu.Lock()
	samples := append([]time.Duration(nil), r.samples...)
	r.mu.Unlock()

	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	t.Logf("%s: n=%d p50=%s p95=%s p99=%s max=%s",
		label, len(samples),
		percentile(samples, 0.50), percentile(samples, 0.95),
		percentile(samples, 0.99), percentile(samples, 1.0))
}

func requireValkey(t *testing.T) string {
	t.Helper()
	addr := os.Getenv("TORIN_TEST_VALKEY_ADDR")
	if addr == "" {
		t.Skip("TORIN_TEST_VALKEY_ADDR not set; skipping load test")
	}
	return addr
}

// TestLoadNormalWorkload publishes one MESSAGE_CREATE from each of 10,000
// distinct users (plan §38 scenario 1 + "10,000 simulated users").
func TestLoadNormalWorkload(t *testing.T) {
	addr := requireValkey(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	vk, err := valkey.New(ctx, addr, 32, quietLogger())
	if err != nil {
		t.Fatalf("valkey.New() error = %v", err)
	}
	defer vk.Close()

	const totalUsers = 10_000
	lat := &latencyRecorder{}
	var processed atomic.Int64

	engine := events.New(events.Config{Workers: 64, QueueSize: 20_000, Dedup: vk}, quietLogger())
	ruleEngine := policy.NewRuleEngine(quietLogger())
	ruleEngine.Register(core.EventMessageCreate, policy.NewMessageFrequencyRule(vk, 5, 10*time.Second))

	engine.Subscribe(core.EventMessageCreate, func(ctx context.Context, e core.Event) error {
		lat.add(time.Since(e.OccurredAt))
		_ = ruleEngine.Evaluate(ctx, e) // one message per user never trips frequency
		processed.Add(1)
		return nil
	})

	go func() { _ = engine.Run(ctx) }()

	start := time.Now()
	var wg sync.WaitGroup
	for i := 0; i < totalUsers; i++ {
		wg.Add(1)
		go func(uid int64) {
			defer wg.Done()
			_ = engine.Publish(context.Background(), core.Event{
				ID: fmt.Sprintf("normal-%d-%d", runNonce, uid), Type: core.EventMessageCreate,
				GuildID: 1, UserID: uid, OccurredAt: time.Now(),
				Payload: core.MessageCreatePayload{Content: "hello"},
			})
		}(int64(i))
	}
	wg.Wait()
	publishElapsed := time.Since(start)

	deadline := time.Now().Add(10 * time.Second)
	for processed.Load() < totalUsers && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	snap := engine.Snapshot()
	t.Logf("published %d events in %s (%.0f events/sec)",
		totalUsers, publishElapsed, float64(totalUsers)/publishElapsed.Seconds())
	t.Logf("engine stats: %+v", snap)
	lat.report(t, "normal-workload dispatch latency")

	if processed.Load() != totalUsers {
		t.Fatalf("processed = %d, want %d (some events lost or shed unexpectedly)", processed.Load(), totalUsers)
	}
	if snap.Shed != 0 {
		t.Errorf("Shed = %d, want 0 under normal (non-burst) load", snap.Shed)
	}
}

// TestLoadSpamBurst has 200 users each send 20 rapid messages (4,000
// events), well over the message-frequency threshold, driving real
// violations through Decide and CaseExecutor against live PostgreSQL
// (plan §38 scenarios 2/3/5: message burst, spam burst, moderation burst).
func TestLoadSpamBurst(t *testing.T) {
	addr := requireValkey(t)
	dsn := os.Getenv("TORIN_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TORIN_TEST_POSTGRES_DSN not set; skipping moderation-burst load test")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	vk, err := valkey.New(ctx, addr, 32, quietLogger())
	if err != nil {
		t.Fatalf("valkey.New() error = %v", err)
	}
	defer vk.Close()

	pool, err := postgres.New(ctx, &config.Config{PostgresDSN: dsn, PostgresMaxConns: 20}, quietLogger())
	if err != nil {
		t.Fatalf("postgres.New() error = %v", err)
	}
	defer pool.Close()
	if err := postgres.Migrate(ctx, pool.Pool, migrations.FS, quietLogger()); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	repos := postgres.NewRepositories(pool)

	const guildID = int64(90001)
	if err := repos.Guilds.Ensure(ctx, storage.Guild{ID: guildID, Name: "load-test"}); err != nil {
		t.Fatalf("Ensure guild: %v", err)
	}

	const (
		users           = 200
		messagesPerUser = 20
	)
	// Seed users so FK constraints on moderation_cases/strikes are satisfied.
	for i := 0; i < users; i++ {
		if err := repos.Users.Upsert(ctx, storage.User{ID: int64(90_000_000 + i), Username: "loadbot"}); err != nil {
			t.Fatalf("Upsert user: %v", err)
		}
	}

	lat := &latencyRecorder{}
	var processed, decisions, dispatchErrs atomic.Int64

	engine := events.New(events.Config{Workers: 64, QueueSize: 20_000, Dedup: vk}, quietLogger())
	ruleEngine := policy.NewRuleEngine(quietLogger())
	ruleEngine.Register(core.EventMessageCreate, policy.NewMessageFrequencyRule(vk, 5, 30*time.Second))
	autoEngine := automation.New(automation.LogAuditRecorder{Log: quietLogger()}, quietLogger(),
		automation.CaseExecutor{Store: repos.Moderation})

	engine.Subscribe(core.EventMessageCreate, func(ctx context.Context, e core.Event) error {
		defer func() { lat.add(time.Since(e.OccurredAt)); processed.Add(1) }()
		for _, v := range ruleEngine.Evaluate(ctx, e) {
			n, err := repos.Moderation.ActiveStrikeCount(ctx, v.GuildID, v.UserID)
			if err != nil {
				dispatchErrs.Add(1)
				continue
			}
			d, ok := policy.Decide(v, n, nil)
			if !ok {
				continue
			}
			decisions.Add(1)
			if err := autoEngine.Dispatch(ctx, d); err != nil {
				dispatchErrs.Add(1)
			}
		}
		return nil
	})

	go func() { _ = engine.Run(ctx) }()

	total := users * messagesPerUser
	start := time.Now()
	var wg sync.WaitGroup
	for u := 0; u < users; u++ {
		wg.Add(1)
		go func(uid int64) {
			defer wg.Done()
			for m := 0; m < messagesPerUser; m++ {
				_ = engine.Publish(context.Background(), core.Event{
					ID: fmt.Sprintf("spam-%d-%d-%d", runNonce, uid, m), Type: core.EventMessageCreate,
					GuildID: guildID, UserID: uid, OccurredAt: time.Now(),
					Payload: core.MessageCreatePayload{Content: "spam spam spam"},
				})
			}
		}(int64(90_000_000 + u))
	}
	wg.Wait()
	publishElapsed := time.Since(start)

	deadline := time.Now().Add(30 * time.Second)
	for int(processed.Load()) < total && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}

	t.Logf("published %d events (%d users x %d msgs) in %s (%.0f events/sec)",
		total, users, messagesPerUser, publishElapsed, float64(total)/publishElapsed.Seconds())
	t.Logf("engine stats: %+v", engine.Snapshot())
	t.Logf("violations decided=%d dispatch_errors=%d", decisions.Load(), dispatchErrs.Load())
	lat.report(t, "spam-burst dispatch latency (includes PostgreSQL round-trip)")

	if int(processed.Load()) != total {
		t.Fatalf("processed = %d, want %d", processed.Load(), total)
	}
	if dispatchErrs.Load() != 0 {
		t.Errorf("dispatch_errors = %d, want 0", dispatchErrs.Load())
	}
	if decisions.Load() == 0 {
		t.Error("expected at least one escalation decision under a 20-message burst with threshold 5")
	}
}

// TestLoadDuplicateEvents verifies exactly-once effect (ADR-005) under
// redelivery pressure (plan §38 scenario 10).
func TestLoadDuplicateEvents(t *testing.T) {
	addr := requireValkey(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	vk, err := valkey.New(ctx, addr, 16, quietLogger())
	if err != nil {
		t.Fatalf("valkey.New() error = %v", err)
	}
	defer vk.Close()

	const uniqueEvents = 2_000
	var calls atomic.Int64

	engine := events.New(events.Config{Workers: 32, QueueSize: 10_000, Dedup: vk}, quietLogger())
	engine.Subscribe(core.EventMessageCreate, func(context.Context, core.Event) error {
		calls.Add(1)
		return nil
	})
	go func() { _ = engine.Run(ctx) }()

	var wg sync.WaitGroup
	for i := 0; i < uniqueEvents; i++ {
		id := fmt.Sprintf("dup-%d-%d", runNonce, i)
		for r := 0; r < 3; r++ { // simulate 3x redelivery
			wg.Add(1)
			go func(id string) {
				defer wg.Done()
				_ = engine.Publish(context.Background(), core.Event{
					ID: id, Type: core.EventMessageCreate, GuildID: 1, UserID: 1,
					Payload: core.MessageCreatePayload{Content: "x"},
				})
			}(id)
		}
	}
	wg.Wait()

	deadline := time.Now().Add(10 * time.Second)
	for engine.Snapshot().Processed+engine.Snapshot().Duplicate < uniqueEvents*3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	if got := calls.Load(); got != uniqueEvents {
		t.Fatalf("handler invoked %d times, want exactly %d (3x redelivery must dedup to 1x each)", got, uniqueEvents)
	}
	t.Logf("engine stats: %+v", engine.Snapshot())
}
