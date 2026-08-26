// Package config loads TORIN runtime configuration from the environment
// and applies smart defaults so that a bare deployment works with zero
// manual configuration (Configuration by Exception principle).
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Env identifies the deployment environment.
const (
	EnvDevelopment = "development"
	EnvStaging     = "staging"
	EnvProduction  = "production"
)

// Config is the fully resolved runtime configuration.
type Config struct {
	// Env selects environment-specific behavior (log defaults, strictness).
	Env string

	// LogLevel is one of: debug, info, warn, error.
	LogLevel string
	// LogFormat is "json" or "text".
	LogFormat string

	// HealthAddr is the listen address for health/readiness endpoints.
	HealthAddr string
	// PprofEnabled exposes net/http/pprof on the health listener
	// (must stay internal-only; never publish this port).
	PprofEnabled bool

	// ShutdownGrace bounds the graceful shutdown of in-flight work.
	ShutdownGrace time.Duration

	// DiscordToken authenticates against Discord. Required in production;
	// never hardcoded anywhere.
	DiscordToken string

	// PostgresDSN is the authoritative store connection string.
	PostgresDSN string
	// PostgresMaxConns caps the pgx pool size.
	PostgresMaxConns int32

	// ValkeyAddr points at the ephemeral state node.
	ValkeyAddr string
	// ValkeyPoolSize caps the Valkey connection pool.
	ValkeyPoolSize int
	// ValkeyPassword authenticates to Valkey when ACL/auth is enabled.
	// Empty when the node is network-isolated without auth (security.md §1).
	ValkeyPassword string
}

// Load reads configuration from process environment variables,
// applies smart defaults and validates the result.
func Load() (*Config, error) {
	cfg := &Config{
		Env:           envString("TORIN_ENV", EnvDevelopment),
		LogLevel:      envString("TORIN_LOG_LEVEL", levelDefault(envString("TORIN_ENV", EnvDevelopment))),
		LogFormat:     envString("TORIN_LOG_FORMAT", "json"),
		HealthAddr:    envString("TORIN_HEALTH_ADDR", ":8080"),
		PprofEnabled:  envBool("TORIN_PPROF", false),
		ShutdownGrace: envDuration("TORIN_SHUTDOWN_GRACE", 30*time.Second),
		DiscordToken:  envString("DISCORD_TOKEN", ""),
		PostgresDSN: envString("POSTGRES_DSN",
			"postgres://torin:torin@localhost:5432/torin?sslmode=disable"),
		PostgresMaxConns: int32(envInt("TORIN_POSTGRES_MAX_CONNS", 20)),
		ValkeyAddr:       envString("VALKEY_ADDR", "localhost:6379"),
		ValkeyPoolSize:   envInt("TORIN_VALKEY_POOL_SIZE", 16),
		ValkeyPassword:   envString("VALKEY_PASSWORD", ""),
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Validate enforces invariants; it fails fast rather than allowing a
// misconfigured instance to start.
func (c *Config) Validate() error {
	switch c.Env {
	case EnvDevelopment, EnvStaging, EnvProduction:
	default:
		return fmt.Errorf("config: TORIN_ENV must be one of development|staging|production, got %q", c.Env)
	}

	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("config: TORIN_LOG_LEVEL must be one of debug|info|warn|error, got %q", c.LogLevel)
	}

	switch c.LogFormat {
	case "json", "text":
	default:
		return fmt.Errorf("config: TORIN_LOG_FORMAT must be json or text, got %q", c.LogFormat)
	}

	if strings.TrimSpace(c.HealthAddr) == "" {
		return fmt.Errorf("config: TORIN_HEALTH_ADDR must not be empty")
	}

	if c.ShutdownGrace <= 0 {
		return fmt.Errorf("config: TORIN_SHUTDOWN_GRACE must be positive, got %s", c.ShutdownGrace)
	}

	if c.PostgresMaxConns < 1 {
		return fmt.Errorf("config: TORIN_POSTGRES_MAX_CONNS must be >= 1, got %d", c.PostgresMaxConns)
	}

	if c.ValkeyPoolSize < 1 {
		return fmt.Errorf("config: TORIN_VALKEY_POOL_SIZE must be >= 1, got %d", c.ValkeyPoolSize)
	}

	if c.Env == EnvProduction && strings.TrimSpace(c.DiscordToken) == "" {
		return fmt.Errorf("config: DISCORD_TOKEN is required when TORIN_ENV=production")
	}

	if c.PprofEnabled && c.Env == EnvProduction {
		return fmt.Errorf("config: TORIN_PPROF must not be enabled in production")
	}

	return nil
}

// IsProduction reports whether hardening rules apply.
func (c *Config) IsProduction() bool { return c.Env == EnvProduction }

func envString(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

func envBool(key string, def bool) bool {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return def
	}
	return b
}

func envDuration(key string, def time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		// Signal an unusable explicit value as negative so Validate()
		// rejects it instead of silently substituting the default.
		return -1
	}
	return d
}

func levelDefault(env string) string {
	if env == EnvProduction {
		return "info"
	}
	return "debug"
}
