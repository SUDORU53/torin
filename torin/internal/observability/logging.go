// Package observability provides structured logging and (in later phases)
// metrics and profiling hooks. Logging is slog-based, JSON by default,
// suitable for machine ingestion in production.
package observability

import (
	"log/slog"
	"os"

	"github.com/torin/torin/internal/config"
)

// NewLogger builds the process-wide logger according to configuration.
func NewLogger(cfg *config.Config) *slog.Logger {
	var level slog.Level
	switch cfg.LogLevel {
	case "debug":
		level = slog.LevelDebug
	case "info":
		level = slog.LevelInfo
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	default:
		level = slog.LevelInfo
	}

	opts := &slog.HandlerOptions{Level: level}

	var handler slog.Handler
	if cfg.LogFormat == "text" && !cfg.IsProduction() {
		handler = slog.NewTextHandler(os.Stdout, opts)
	} else {
		handler = slog.NewJSONHandler(os.Stdout, opts)
	}

	logger := slog.New(handler).With(
		slog.String("service", "torin"),
		slog.String("env", cfg.Env),
	)
	return logger
}
