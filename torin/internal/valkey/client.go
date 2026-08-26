// Package valkey wraps the Valkey client with TORIN's hot-path primitives:
// TTL-bound counters, distributed locks and dedup markers. Every key this
// package writes carries a TTL — Valkey is never authoritative (ADR-002).
package valkey

import (
	"context"
	"log/slog"
	"time"

	vk "github.com/valkey-io/valkey-go"

	"github.com/torin/torin/internal/health"
)

// Client wraps a valkey-go client with TORIN-specific helpers.
type Client struct {
	raw vk.Client
	log *slog.Logger
}

// New connects to a single Valkey node. Blocking commands (locks, pub/sub)
// get their own pool sized by poolSize; regular commands are pipelined
// over multiplexed connections managed internally by the driver. password
// is optional (empty when the node is network-isolated without auth).
func New(ctx context.Context, addr string, poolSize int, password string, log *slog.Logger) (*Client, error) {
	raw, err := vk.NewClient(vk.ClientOption{
		InitAddress:      []string{addr},
		BlockingPoolSize: poolSize,
		Password:         password,
		DisableCache:     true, // no client-side caching for ephemeral, fast-changing keys
	})
	if err != nil {
		return nil, err
	}

	c := &Client{raw: raw, log: log.With(slog.String("component", "valkey"))}

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := c.raw.Do(pingCtx, c.raw.B().Ping().Build()).Error(); err != nil {
		raw.Close()
		return nil, err
	}
	c.log.Info("valkey connected", slog.String("addr", addr))
	return c, nil
}

// Close releases all connections (shutdown sequence step).
func (c *Client) Close() {
	c.log.Info("closing valkey client")
	c.raw.Close()
}

// Checker returns a health component for the registry.
func (c *Client) Checker() health.Checker {
	return func(ctx context.Context) health.Status {
		cctx, cancel := context.WithTimeout(ctx, health.CheckTimeout)
		defer cancel()
		if err := c.raw.Do(cctx, c.raw.B().Ping().Build()).Error(); err != nil {
			c.log.Warn("valkey health check failed", slog.String("error", err.Error()))
			return health.StatusFail
		}
		return health.StatusOK
	}
}

// IncrementWindow increments a counter, creating it with ttl on first use.
// It is the primitive behind anti-spam sliding windows (performance.md §3):
// one pipelined round-trip, TTL only applied at creation so the window
// slides from first message, not from every message.
func (c *Client) IncrementWindow(ctx context.Context, key string, ttl time.Duration) (int64, error) {
	resps := c.raw.DoMulti(ctx,
		c.raw.B().Set().Key(key).Value("0").Nx().Px(ttl).Build(),
		c.raw.B().Incr().Key(key).Build(),
	)
	if err := resps[0].Error(); err != nil && !vk.IsValkeyNil(err) {
		return 0, err
	}
	return resps[1].ToInt64()
}

// MarkSeen atomically records that key has been observed for ttl and
// reports whether this call is the first (true) or a duplicate (false).
// Used for event/action idempotency at the cache layer (ADR-005 defense
// in depth; the database unique constraint remains authoritative).
func (c *Client) MarkSeen(ctx context.Context, key string, ttl time.Duration) (bool, error) {
	err := c.raw.Do(ctx,
		c.raw.B().Set().Key(key).Value("1").Nx().Px(ttl).Build(),
	).Error()
	if err == nil {
		return true, nil // first time we saw this key
	}
	if vk.IsValkeyNil(err) {
		return false, nil // key already existed: duplicate
	}
	return false, err
}

// AcquireLock attempts a short-lived distributed lock (scheduler leadership,
// cross-instance action dedup). Returns false without error if held by
// another holder. Release is intentionally omitted here: the scheduler
// (Phase 9) releases via a token-checked Lua script to avoid releasing a
// lock acquired by a different holder after expiry.
func (c *Client) AcquireLock(ctx context.Context, key string, ttl time.Duration) (bool, error) {
	return c.MarkSeen(ctx, "lock:"+key, ttl)
}
