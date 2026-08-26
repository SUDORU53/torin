//go:build integration

// Requires a real bot token with the Gateway reachable. Run with:
//
//	$env:TORIN_TEST_DISCORD_TOKEN = "..."
//	go test -tags=integration ./internal/discord/... -run TestLiveGatewayConnect -v
package discord

import (
	"context"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/torin/torin/internal/core"
)

// TestLiveGatewayConnect validates the full Gateway handshake against
// Discord's real infrastructure: identify, receive READY, observe our own
// bot user, then close cleanly. This is the only test in the suite that
// talks to an external network service by design.
func TestLiveGatewayConnect(t *testing.T) {
	token := os.Getenv("TORIN_TEST_DISCORD_TOKEN")
	if token == "" {
		t.Skip("TORIN_TEST_DISCORD_TOKEN not set; skipping live Gateway test")
	}

	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	var gotReady bool
	handler := func(_ context.Context, e core.Event) {
		if e.Type == core.EventReady {
			gotReady = true
		}
	}

	s, err := New(token, log, handler)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := s.Open(ctx); err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	}()

	if !gotReady {
		t.Error("expected a READY event to be emitted")
	}
	if id := s.BotUserID(); id == 0 {
		t.Error("BotUserID() = 0 after READY, want a real snowflake")
	}
	if status := s.Checker()(ctx); status != "ok" {
		t.Errorf("Checker() = %v, want ok", status)
	}

	t.Logf("connected as bot user id=%d", s.BotUserID())
}
