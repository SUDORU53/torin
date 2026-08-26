// Package postgres implements storage ports on top of PostgreSQL using
// pgxpool. It owns connection lifecycle, migration execution and the
// health check for the authoritative store.
package postgres

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/torin/torin/internal/config"
	"github.com/torin/torin/internal/health"
)

// Pool wraps pgxpool with TORIN defaults and lifecycle helpers.
type Pool struct {
	*pgxpool.Pool
	log *slog.Logger
}

// Tuned pool defaults; made configurable only when measurements demand it.
const (
	minConns         = 2
	maxConnLifetime  = 30 * time.Minute
	maxConnIdleTime  = 5 * time.Minute
	healthCheckEvery = 30 * time.Second
	connectTimeout   = 10 * time.Second
)

// New connects a configured pool. It does not run migrations; call Migrate.
func New(ctx context.Context, cfg *config.Config, log *slog.Logger) (*Pool, error) {
	pcfg, err := pgxpool.ParseConfig(cfg.PostgresDSN)
	if err != nil {
		return nil, err
	}
	pcfg.MaxConns = cfg.PostgresMaxConns
	pcfg.MinConns = minConns
	pcfg.MaxConnLifetime = maxConnLifetime
	pcfg.MaxConnIdleTime = maxConnIdleTime
	pcfg.HealthCheckPeriod = healthCheckEvery

	cctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()

	pool, err := pgxpool.NewWithConfig(cctx, pcfg)
	if err != nil {
		return nil, err
	}

	p := &Pool{Pool: pool, log: log.With(slog.String("component", "postgres"))}
	if err := p.Ping(cctx); err != nil {
		pool.Close()
		return nil, err
	}
	p.log.Info("postgres connected",
		slog.Int("max_conns", int(cfg.PostgresMaxConns)))
	return p, nil
}

// Checker returns a health component for the registry.
func (p *Pool) Checker() health.Checker {
	return func(ctx context.Context) health.Status {
		cctx, cancel := context.WithTimeout(ctx, health.CheckTimeout)
		defer cancel()
		if err := p.Ping(cctx); err != nil {
			p.log.Warn("postgres health check failed", slog.String("error", err.Error()))
			return health.StatusFail
		}
		return health.StatusOK
	}
}

// Close terminates all pooled connections (shutdown sequence step).
func (p *Pool) Close() {
	p.log.Info("closing postgres pool")
	p.Pool.Close()
}
