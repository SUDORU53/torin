package config

import (
	"testing"
	"time"
)

func TestDefaults(t *testing.T) {
	t.Setenv("TORIN_ENV", "")
	t.Setenv("DISCORD_TOKEN", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.Env != EnvDevelopment {
		t.Errorf("Env = %q, want %q", cfg.Env, EnvDevelopment)
	}
	if cfg.LogLevel != "debug" {
		t.Errorf("LogLevel = %q, want debug (development default)", cfg.LogLevel)
	}
	if cfg.LogFormat != "json" {
		t.Errorf("LogFormat = %q, want json", cfg.LogFormat)
	}
	if cfg.HealthAddr != ":8080" {
		t.Errorf("HealthAddr = %q, want :8080", cfg.HealthAddr)
	}
	if cfg.ShutdownGrace != 30*time.Second {
		t.Errorf("ShutdownGrace = %s, want 30s", cfg.ShutdownGrace)
	}
	if cfg.PostgresMaxConns != 20 {
		t.Errorf("PostgresMaxConns = %d, want 20", cfg.PostgresMaxConns)
	}
	if cfg.ValkeyPoolSize != 16 {
		t.Errorf("ValkeyPoolSize = %d, want 16", cfg.ValkeyPoolSize)
	}
}

func TestEnvOverrides(t *testing.T) {
	t.Setenv("TORIN_ENV", "staging")
	t.Setenv("TORIN_LOG_LEVEL", "warn")
	t.Setenv("TORIN_LOG_FORMAT", "text")
	t.Setenv("TORIN_HEALTH_ADDR", ":9090")
	t.Setenv("TORIN_SHUTDOWN_GRACE", "5s")
	t.Setenv("TORIN_POSTGRES_MAX_CONNS", "4")
	t.Setenv("VALKEY_ADDR", "valkey:6380")
	t.Setenv("DISCORD_TOKEN", "test-token")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.Env != EnvStaging || cfg.LogLevel != "warn" || cfg.LogFormat != "text" {
		t.Errorf("basic overrides not applied: %+v", cfg)
	}
	if cfg.HealthAddr != ":9090" {
		t.Errorf("HealthAddr = %q, want :9090", cfg.HealthAddr)
	}
	if cfg.ShutdownGrace != 5*time.Second {
		t.Errorf("ShutdownGrace = %s, want 5s", cfg.ShutdownGrace)
	}
	if cfg.PostgresMaxConns != 4 {
		t.Errorf("PostgresMaxConns = %d, want 4", cfg.PostgresMaxConns)
	}
	if cfg.ValkeyAddr != "valkey:6380" {
		t.Errorf("ValkeyAddr = %q, want valkey:6380", cfg.ValkeyAddr)
	}
}

func TestProductionRequiresToken(t *testing.T) {
	t.Setenv("TORIN_ENV", "production")
	t.Setenv("DISCORD_TOKEN", "")

	if _, err := Load(); err == nil {
		t.Fatal("Load() with production env and no DISCORD_TOKEN should fail")
	}

	t.Setenv("DISCORD_TOKEN", "secret")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.IsProduction() {
		t.Error("IsProduction() = false, want true")
	}
}

func TestInvalidValues(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
	}{
		{"bad env", map[string]string{"TORIN_ENV": "chaos"}},
		{"bad log level", map[string]string{"TORIN_LOG_LEVEL": "verbose"}},
		{"bad log format", map[string]string{"TORIN_LOG_FORMAT": "yaml"}},
		{"empty health addr", map[string]string{"TORIN_HEALTH_ADDR": " "}},
		{"zero grace", map[string]string{"TORIN_SHUTDOWN_GRACE": "0s"}},
		{"negative grace", map[string]string{"TORIN_SHUTDOWN_GRACE": "-1s"}},
		{"zero pg conns", map[string]string{"TORIN_POSTGRES_MAX_CONNS": "0"}},
		{"zero valkey pool", map[string]string{"TORIN_VALKEY_POOL_SIZE": "0"}},
		{"pprof in production", map[string]string{
			"TORIN_ENV": "production", "DISCORD_TOKEN": "x", "TORIN_PPROF": "true",
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			if _, err := Load(); err == nil {
				t.Fatalf("Load() should reject %v", tc.env)
			}
		})
	}
}

func TestInvalidExplicitDurationRejected(t *testing.T) {
	// An explicitly configured but unusable value must fail fast,
	// never silently fall back to defaults.
	t.Setenv("TORIN_SHUTDOWN_GRACE", "not-a-duration")
	if _, err := Load(); err == nil {
		t.Fatal("Load() should reject an explicit unparsable TORIN_SHUTDOWN_GRACE")
	}
}
