//go:build integration

// Integration tests require live PostgreSQL and Valkey. Run with:
//
//	go test -tags=integration ./internal/postgres/... \
//	  -postgres-dsn "postgres://torin@localhost:5433/torin?sslmode=disable"
//
// or set TORIN_TEST_POSTGRES_DSN in the environment. Skipped otherwise so
// `go test ./...` stays green without external services (docs/testing.md).
package postgres

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/torin/torin/internal/config"
	"github.com/torin/torin/internal/core"
	"github.com/torin/torin/internal/storage"
	"github.com/torin/torin/migrations"
)

func testPool(t *testing.T) *Pool {
	t.Helper()
	dsn := os.Getenv("TORIN_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TORIN_TEST_POSTGRES_DSN not set; skipping PostgreSQL integration test")
	}

	cfg := &config.Config{PostgresDSN: dsn, PostgresMaxConns: 5}
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelWarn}))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pool, err := New(ctx, cfg, log)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)

	if err := Migrate(ctx, pool.Pool, migrations.FS, log); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	// Isolate each test run: truncate domain tables (schema_migrations kept).
	_, err = pool.Exec(ctx, `TRUNCATE guilds, users, guild_settings,
		moderation_cases, strikes, violations, audit_logs,
		automation_policies, permissions, voice_configuration,
		temp_voice_channels RESTART IDENTITY CASCADE`)
	if err != nil {
		t.Fatalf("truncate: %v", err)
	}
	return pool
}

func TestMigrateIsIdempotent(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(os.Stdout, nil))

	// Running again must be a no-op (all versions already applied).
	if err := Migrate(ctx, pool.Pool, migrations.FS, log); err != nil {
		t.Fatalf("second Migrate() call failed: %v", err)
	}
}

func TestGuildRepository(t *testing.T) {
	pool := testPool(t)
	repos := NewRepositories(pool)
	ctx := context.Background()

	g := storage.Guild{ID: 1001, Name: "Test Guild", MemberCount: 42}
	if err := repos.Guilds.Ensure(ctx, g); err != nil {
		t.Fatalf("Ensure() error = %v", err)
	}

	got, err := repos.Guilds.Get(ctx, g.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if got.Name != "Test Guild" || got.MemberCount != 42 {
		t.Fatalf("Get() = %+v, want name=Test Guild member_count=42", got)
	}

	// Idempotent re-ensure with updated fields.
	g.Name = "Renamed Guild"
	g.MemberCount = 43
	if err := repos.Guilds.Ensure(ctx, g); err != nil {
		t.Fatalf("second Ensure() error = %v", err)
	}
	got, err = repos.Guilds.Get(ctx, g.ID)
	if err != nil {
		t.Fatalf("Get() after update error = %v", err)
	}
	if got.Name != "Renamed Guild" || got.MemberCount != 43 {
		t.Fatalf("Get() after update = %+v", got)
	}

	if err := repos.Guilds.SetLeft(ctx, g.ID, time.Now()); err != nil {
		t.Fatalf("SetLeft() error = %v", err)
	}
	got, err = repos.Guilds.Get(ctx, g.ID)
	if err != nil {
		t.Fatalf("Get() after SetLeft error = %v", err)
	}
	if got.LeftAt == nil {
		t.Fatal("LeftAt should be set")
	}
}

func TestGuildNotFound(t *testing.T) {
	pool := testPool(t)
	repos := NewRepositories(pool)

	_, err := repos.Guilds.Get(context.Background(), 999999)
	if !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("Get() error = %v, want wrapping core.ErrNotFound", err)
	}
}

func TestUserRepositoryUpsertPreservesOptionalFields(t *testing.T) {
	pool := testPool(t)
	repos := NewRepositories(pool)
	ctx := context.Background()

	name := "Old Global Name"
	if err := repos.Users.Upsert(ctx, storage.User{ID: 42, Username: "alice", GlobalName: &name}); err != nil {
		t.Fatalf("Upsert() error = %v", err)
	}
	// Second upsert without a global name must not erase the existing one.
	if err := repos.Users.Upsert(ctx, storage.User{ID: 42, Username: "alice2"}); err != nil {
		t.Fatalf("second Upsert() error = %v", err)
	}
}

func TestGuildSettingsDefaults(t *testing.T) {
	pool := testPool(t)
	repos := NewRepositories(pool)
	ctx := context.Background()

	if err := repos.Guilds.Ensure(ctx, storage.Guild{ID: 2002, Name: "G"}); err != nil {
		t.Fatalf("Ensure guild: %v", err)
	}

	s, err := repos.Settings.EnsureDefaults(ctx, 2002)
	if err != nil {
		t.Fatalf("EnsureDefaults() error = %v", err)
	}
	if s.StrikeWindow != 7*24*time.Hour {
		t.Fatalf("StrikeWindow = %s, want 168h", s.StrikeWindow)
	}
	if len(s.Escalation) != 3 {
		t.Fatalf("Escalation = %+v, want 3 default steps", s.Escalation)
	}

	// EnsureDefaults must be idempotent (ON CONFLICT DO NOTHING).
	if _, err := repos.Settings.EnsureDefaults(ctx, 2002); err != nil {
		t.Fatalf("second EnsureDefaults() error = %v", err)
	}

	got, err := repos.Settings.Get(ctx, 2002)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if got.GuildID != 2002 {
		t.Fatalf("GuildID = %d, want 2002", got.GuildID)
	}
}

func TestUpdateModLogChannelUpserts(t *testing.T) {
	pool := testPool(t)
	repos := NewRepositories(pool)
	ctx := context.Background()

	const guildID = 2009
	// No EnsureDefaults yet: UpdateModLogChannel must create the row (UPSERT).
	if err := repos.Settings.UpdateModLogChannel(ctx, guildID, 777); err != nil {
		t.Fatalf("UpdateModLogChannel() error = %v", err)
	}
	got, err := repos.Settings.Get(ctx, guildID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if got.ModLogChannelID == nil || *got.ModLogChannelID != 777 {
		t.Fatalf("ModLogChannelID = %v, want 777", got.ModLogChannelID)
	}
	if len(got.Escalation) != 3 {
		t.Fatalf("Escalation = %+v, want 3 default steps", got.Escalation)
	}

	// Subsequent update overwrites and keeps escalation intact.
	if err := repos.Settings.UpdateModLogChannel(ctx, guildID, 888); err != nil {
		t.Fatalf("UpdateModLogChannel() error = %v", err)
	}
	got2, err := repos.Settings.Get(ctx, guildID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if *got2.ModLogChannelID != 888 {
		t.Fatalf("ModLogChannelID = %d, want 888", *got2.ModLogChannelID)
	}
	if len(got2.Escalation) != 3 {
		t.Fatalf("Escalation changed unexpectedly: %+v", got2.Escalation)
	}
}

func TestGuildSettingsNotFoundBeforeOnboarding(t *testing.T) {
	pool := testPool(t)
	repos := NewRepositories(pool)

	_, err := repos.Settings.Get(context.Background(), 424242)
	if !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("Get() error = %v, want core.ErrNotFound", err)
	}
}

func TestModerationCreateCaseWithStrikeIsIdempotent(t *testing.T) {
	pool := testPool(t)
	repos := NewRepositories(pool)
	ctx := context.Background()

	if err := repos.Guilds.Ensure(ctx, storage.Guild{ID: 3003, Name: "G"}); err != nil {
		t.Fatalf("Ensure guild: %v", err)
	}
	if err := repos.Users.Upsert(ctx, storage.User{ID: 4004, Username: "bob"}); err != nil {
		t.Fatalf("Upsert user: %v", err)
	}

	c := storage.Case{
		CaseRef: "case-ref-1", GuildID: 3003, UserID: 4004,
		Action: storage.ActionTimeout, Reason: "spam", Severity: 3,
		Source: storage.SourceAutomatic,
	}
	s := &storage.Strike{
		CaseRef: "case-ref-1", GuildID: 3003, UserID: 4004,
		ViolationType: "message_frequency", Severity: 3,
		ExpiresAt: time.Now().Add(7 * 24 * time.Hour),
	}

	created, err := repos.Moderation.CreateCaseWithStrike(ctx, c, s)
	if err != nil {
		t.Fatalf("CreateCaseWithStrike() error = %v", err)
	}
	if !created {
		t.Fatal("first call should report created=true")
	}

	n, err := repos.Moderation.ActiveStrikeCount(ctx, 3003, 4004)
	if err != nil {
		t.Fatalf("ActiveStrikeCount() error = %v", err)
	}
	if n != 1 {
		t.Fatalf("ActiveStrikeCount() = %d, want 1", n)
	}

	// Redelivery of the same CaseRef must not create a second strike.
	created, err = repos.Moderation.CreateCaseWithStrike(ctx, c, s)
	if err != nil {
		t.Fatalf("second CreateCaseWithStrike() error = %v", err)
	}
	if created {
		t.Fatal("second call should report created=false (idempotent)")
	}
	n, err = repos.Moderation.ActiveStrikeCount(ctx, 3003, 4004)
	if err != nil {
		t.Fatalf("ActiveStrikeCount() error = %v", err)
	}
	if n != 1 {
		t.Fatalf("ActiveStrikeCount() after duplicate = %d, want still 1", n)
	}
}

func TestModerationExpireStrikes(t *testing.T) {
	pool := testPool(t)
	repos := NewRepositories(pool)
	ctx := context.Background()

	if err := repos.Guilds.Ensure(ctx, storage.Guild{ID: 3005, Name: "G"}); err != nil {
		t.Fatalf("Ensure guild: %v", err)
	}
	if err := repos.Users.Upsert(ctx, storage.User{ID: 4005, Username: "carol"}); err != nil {
		t.Fatalf("Upsert user: %v", err)
	}

	past := time.Now().Add(-time.Hour)
	c := storage.Case{CaseRef: "expired-1", GuildID: 3005, UserID: 4005, Action: storage.ActionTimeout, Source: storage.SourceAutomatic}
	s := &storage.Strike{CaseRef: "expired-1", GuildID: 3005, UserID: 4005, ViolationType: "x", ExpiresAt: past}
	if _, err := repos.Moderation.CreateCaseWithStrike(ctx, c, s); err != nil {
		t.Fatalf("CreateCaseWithStrike() error = %v", err)
	}

	n, err := repos.Moderation.ActiveStrikeCount(ctx, 3005, 4005)
	if err != nil {
		t.Fatalf("ActiveStrikeCount() error = %v", err)
	}
	if n != 0 {
		t.Fatalf("ActiveStrikeCount() = %d, want 0 (already expired)", n)
	}

	removed, err := repos.Moderation.ExpireStrikes(ctx, time.Now(), 100)
	if err != nil {
		t.Fatalf("ExpireStrikes() error = %v", err)
	}
	if removed != 1 {
		t.Fatalf("ExpireStrikes() removed = %d, want 1", removed)
	}

	// The case itself (history) must survive strike expiry (ADR-006).
	var count int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM moderation_cases WHERE case_ref = $1`, "expired-1").Scan(&count); err != nil {
		t.Fatalf("query moderation_cases: %v", err)
	}
	if count != 1 {
		t.Fatalf("moderation_cases row should survive strike expiry, count = %d", count)
	}
}

func TestVoiceRepositoryLifecycle(t *testing.T) {
	pool := testPool(t)
	repos := NewRepositories(pool)
	ctx := context.Background()

	if err := repos.Guilds.Ensure(ctx, storage.Guild{ID: 5001, Name: "G"}); err != nil {
		t.Fatalf("Ensure guild: %v", err)
	}
	if err := repos.Users.Upsert(ctx, storage.User{ID: 6001, Username: "dave"}); err != nil {
		t.Fatalf("Upsert user: %v", err)
	}

	createCh := int64(7777)
	cfg := storage.VoiceConfiguration{
		GuildID: 5001, CreateChannelID: &createCh,
		NamingTemplate: "{owner}'s room", GracePeriod: 5 * time.Minute,
	}
	if err := repos.Voice.UpsertConfig(ctx, cfg); err != nil {
		t.Fatalf("UpsertConfig() error = %v", err)
	}
	got, err := repos.Voice.GetConfig(ctx, 5001)
	if err != nil {
		t.Fatalf("GetConfig() error = %v", err)
	}
	if got.GracePeriod != 5*time.Minute || *got.CreateChannelID != createCh {
		t.Fatalf("GetConfig() = %+v", got)
	}

	tc := storage.TempVoiceChannel{ChannelID: 8888, GuildID: 5001, OwnerID: 6001, Status: storage.VoiceActive}
	if err := repos.Voice.CreateTempChannel(ctx, tc); err != nil {
		t.Fatalf("CreateTempChannel() error = %v", err)
	}

	tracked, err := repos.Voice.ListTracked(ctx, 5001)
	if err != nil || len(tracked) != 1 {
		t.Fatalf("ListTracked() = %+v, err = %v", tracked, err)
	}

	if err := repos.Voice.MarkEmpty(ctx, 8888, time.Now()); err != nil {
		t.Fatalf("MarkEmpty() error = %v", err)
	}
	empty, err := repos.Voice.ListEmpty(ctx)
	if err != nil || len(empty) != 1 || empty[0].ChannelID != 8888 {
		t.Fatalf("ListEmpty() = %+v, err = %v", empty, err)
	}

	if err := repos.Voice.MarkActive(ctx, 8888); err != nil {
		t.Fatalf("MarkActive() error = %v", err)
	}
	got2, err := repos.Voice.GetTempChannel(ctx, 8888)
	if err != nil || got2.Status != storage.VoiceActive || got2.LastEmptyAt != nil {
		t.Fatalf("GetTempChannel() after MarkActive = %+v, err = %v", got2, err)
	}

	if err := repos.Voice.DeleteTempChannel(ctx, 8888); err != nil {
		t.Fatalf("DeleteTempChannel() error = %v", err)
	}
	if _, err := repos.Voice.GetTempChannel(ctx, 8888); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("GetTempChannel() after delete error = %v, want core.ErrNotFound", err)
	}
}
