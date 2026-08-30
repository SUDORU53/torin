// Command torin is the TORIN composition root. It wires configuration,
// logging, health and subsystem lifecycles, and owns the process shutdown
// sequence defined in docs/architecture.md §8:
//
//	stop intake → cancel work → finish in-flight → close deps → exit
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/torin/torin/internal/automation"
	"github.com/torin/torin/internal/config"
	"github.com/torin/torin/internal/core"
	"github.com/torin/torin/internal/discord"
	"github.com/torin/torin/internal/events"
	"github.com/torin/torin/internal/health"
	"github.com/torin/torin/internal/observability"
	"github.com/torin/torin/internal/policy"
	"github.com/torin/torin/internal/postgres"
	"github.com/torin/torin/internal/scheduler"
	"github.com/torin/torin/internal/setup"
	"github.com/torin/torin/internal/storage"
	"github.com/torin/torin/internal/valkey"
	"github.com/torin/torin/internal/voice"
	"github.com/torin/torin/internal/voicepanel"

	"github.com/torin/torin/migrations"
)

// version is set via ldflags at build time.
var version = "0.0.0-phase1"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "fatal:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("torin", flag.ContinueOnError)
	showVersion := fs.Bool("version", false, "print version and exit")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parse flags: %w", err)
	}
	if *showVersion {
		fmt.Println("torin", version)
		return nil
	}

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	logger := observability.NewLogger(cfg)
	slog.SetDefault(logger)

	// Root context cancels on SIGINT/SIGTERM; every long-running component
	// must derive from it so cancellation propagates.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	registry := health.NewRegistry()

	metrics := observability.NewRegistry()

	pgPool, err := postgres.New(ctx, cfg, logger)
	if err != nil {
		return fmt.Errorf("connect postgres: %w", err)
	}
	// Reverse-order close on exit matches the shutdown sequence
	// (architecture.md §8): Valkey closes before PostgreSQL because this
	// defer is registered first and defers run LIFO.
	defer pgPool.Close()

	if err := postgres.Migrate(ctx, pgPool.Pool, migrations.FS, logger); err != nil {
		return fmt.Errorf("run migrations: %w", err)
	}
	registry.Register("postgresql", pgPool.Checker())

	repos := postgres.NewRepositories(pgPool)

	vkClient, err := valkey.New(ctx, cfg.ValkeyAddr, cfg.ValkeyPoolSize, cfg.ValkeyPassword, logger)
	if err != nil {
		return fmt.Errorf("connect valkey: %w", err)
	}
	defer vkClient.Close()
	registry.Register("valkey", vkClient.Checker())

	// Event Engine: bounded, backpressured routing (architecture.md §4).
	// Ban/member-join are marked critical so moderation-relevant bursts
	// block briefly under saturation instead of being shed immediately.
	engine := events.New(events.Config{
		Dedup:    vkClient,
		Critical: map[core.EventType]bool{core.EventGuildBanAdd: true, core.EventGuildMemberAdd: true},
	}, logger)
	observability.RegisterEventEngine(metrics, engine)

	// Debug-level observability sink for every routable event, independent
	// of the Rule/Policy/Automation pipeline registered below.
	logSink := func(_ context.Context, e core.Event) error {
		logger.Debug("event routed",
			slog.String("type", string(e.Type)),
			slog.Int64("guild_id", e.GuildID),
			slog.Int64("channel_id", e.ChannelID),
			slog.Int64("user_id", e.UserID))
		return nil
	}
	for _, t := range core.AllEventTypes {
		engine.Subscribe(t, logSink)
	}

	// Rule + Policy + Automation pipeline (architecture.md pipeline).
	// Message-frequency is the first concrete rule; Phase 7 (Anti-Spam)
	// adds the remaining rule types onto the same RuleEngine.
	ruleEngine := policy.NewRuleEngine(logger)
	ruleEngine.Register(core.EventMessageCreate,
		policy.NewMessageFrequencyRule(vkClient, 5, 10*time.Second))
	ruleEngine.Register(core.EventMessageCreate,
		policy.NewRepeatedMessageRule(vkClient, 2, 30*time.Second))
	ruleEngine.Register(core.EventMessageCreate, policy.NewMentionSpamRule(5))
	ruleEngine.Register(core.EventMessageCreate, policy.NewCapsSpamRule(12, 0.7))
	ruleEngine.Register(core.EventMessageCreate, policy.NewLinkSpamRule(3))
	ruleEngine.Register(core.EventMessageCreate, policy.NewInviteSpamRule())
	ruleEngine.Register(core.EventMessageCreate, policy.NewEmojiSpamRule(6))

	// Raid detection is guild-scoped, not user-scoped: the Nth joiner did
	// nothing wrong individually, so this does not flow through
	// Decide/escalation. It is an alert until a dedicated Raid Response
	// capability (invite lockdown, verification bump) is built.
	raidRule := policy.NewRaidJoinRule(vkClient, 10, time.Minute)
	engine.Subscribe(core.EventGuildMemberAdd, func(ctx context.Context, e core.Event) error {
		v, ok, err := raidRule(ctx, e)
		if err != nil {
			logger.Warn("raid rule evaluation failed", slog.String("error", err.Error()))
			return nil
		}
		if ok {
			logger.Warn("possible raid detected: abnormal join burst",
				slog.Int64("guild_id", v.GuildID), slog.Int("severity", v.Severity))
		}
		return nil
	})

	// CaseExecutor persists first (authoritative record before any
	// external effect); DiscordExecutor is attached below once/if a
	// Gateway session is available, so decisions still get durably
	// recorded even in DISCORD_TOKEN-less development runs.
	autoEngine := automation.New(automation.LogAuditRecorder{Log: logger}, logger,
		automation.CaseExecutor{Store: repos.Moderation})

	// Prometheus metrics (plan §29) read existing atomic counters from the
	// engines on scrape — no separate update loop needed. Event Engine
	// metrics are owned by observability.RegisterEventEngine above; only
	// the automation counters are registered here (duplicate fqNames with
	// a different help string panic the registry at startup).
	metrics.MustRegister(
		observability.NewCounterFunc("torin_automation_dispatched_total", "Total automation dispatches", func() float64 {
			return float64(autoEngine.Snapshot().Dispatched)
		}),
		observability.NewCounterFunc("torin_automation_succeeded_total", "Total successful automation dispatches", func() float64 {
			return float64(autoEngine.Snapshot().Succeeded)
		}),
		observability.NewCounterFunc("torin_automation_already_handled_total", "Total dispatches short-circuited as already-handled (idempotency)", func() float64 {
			return float64(autoEngine.Snapshot().AlreadyHandled)
		}),
		observability.NewCounterFunc("torin_automation_failed_total", "Total failed automation dispatches", func() float64 {
			return float64(autoEngine.Snapshot().Failed)
		}),
	)

	engine.Subscribe(core.EventMessageCreate, func(ctx context.Context, e core.Event) error {
		for _, v := range ruleEngine.Evaluate(ctx, e) {
			settings, err := repos.Settings.EnsureDefaults(ctx, v.GuildID)
			if err != nil {
				logger.Error("load guild settings failed",
					slog.Int64("guild_id", v.GuildID), slog.String("error", err.Error()))
				continue
			}
			activeStrikes, err := repos.Moderation.ActiveStrikeCount(ctx, v.GuildID, v.UserID)
			if err != nil {
				logger.Error("load active strikes failed",
					slog.Int64("guild_id", v.GuildID), slog.Int64("user_id", v.UserID),
					slog.String("error", err.Error()))
				continue
			}
			d, ok := policy.Decide(v, activeStrikes, settings)
			if !ok {
				continue
			}
			if err := autoEngine.Dispatch(ctx, d); err != nil {
				logger.Error("automation dispatch failed",
					slog.String("case_ref", d.CaseRef), slog.String("error", err.Error()))
			}
		}
		return nil
	})

	engineDone := make(chan error, 1)
	go func() { engineDone <- engine.Run(ctx) }()

	// Autonomous Operations (plan §9, §28): periodic maintenance guarded by
	// a Valkey leader lock so multiple TORIN instances never double-run a
	// job (ADR-011). Strike expiry needs no Discord connection; the voice
	// sweep is registered below once a session (and thus a Voice Manager)
	// exists.
	sched := scheduler.New(vkClient, logger)
	sched.Register(scheduler.Job{
		Name: "strike-expiry", Interval: 5 * time.Minute, Jitter: 30 * time.Second,
		Run: func(ctx context.Context) error {
			// 24h buffer past expiry before physical deletion (database.md §6).
			n, err := repos.Moderation.ExpireStrikes(ctx, time.Now().Add(-24*time.Hour), 500)
			if err != nil {
				return err
			}
			if n > 0 {
				logger.Info("expired strikes swept", slog.Int64("count", n))
			}
			return nil
		},
	})

	if cfg.DiscordToken != "" {
		publishToEngine := func(pctx context.Context, e core.Event) {
			if err := engine.Publish(pctx, e); err != nil {
				logger.Debug("event publish declined",
					slog.String("type", string(e.Type)), slog.String("error", err.Error()))
			}
		}

		session, err := discord.New(cfg.DiscordToken, logger, publishToEngine)
		if err != nil {
			return fmt.Errorf("create discord session: %w", err)
		}
		if err := session.Open(ctx); err != nil {
			return fmt.Errorf("open discord gateway: %w", err)
		}
		defer func() {
			if err := session.Close(); err != nil {
				logger.Warn("discord close error", slog.String("error", err.Error()))
			}
		}()
		registry.Register("discord", session.Checker())
		autoEngine.AddExecutor(automation.DiscordExecutor{Enforcer: discord.NewEnforcer(session)})

		// /setup slash command: one-shot server bootstrap (ADR-017).
		if err := session.CreateCommand(ctx, discord.SetupCommandSchema()); err != nil {
			return fmt.Errorf("register /setup command: %w", err)
		}
		setupSvc := setup.New(discord.NewGuildActions(session), repos.Settings, repos.Voice, logger)
		session.RegisterCommand("setup", func(ctx context.Context, ix *discord.Interaction) error {
			if !session.AuthorizeManageGuild(ix) {
				return ix.Reply("You need **Manage Guild** permission (or be the server owner) to run /setup.")
			}
			res, err := setupSvc.Run(ctx, ix.GuildID(), ix.UserID())
			if err != nil {
				if errors.Is(err, setup.ErrNotAuthorized) {
					return ix.Reply("You need **Manage Guild** permission (or be the server owner) to run /setup.")
				}
				return err
			}
			return ix.Reply(fmt.Sprintf(
				"Setup complete. Created TORIN category, mod-log channel <#%d>, and join-to-create voice hub <#%d>.",
				res.ModLogChanID, res.VoiceHubID))
		})

		// Voice Manager (Phase 8): join-to-create, cleanup, restart
		// reconciliation. GUILD_CREATE fires for every guild on connect,
		// which is exactly when reconciliation against Discord truth
		// (plan §26) needs to run.
		voiceActions := discord.NewVoiceActions(session)
		voicePanel := voicepanel.New(repos.Voice, voiceActions, logger)
		voiceActions.SetPanelController(voicePanel)

		voiceManager := voice.New(repos.Voice, voiceActions, logger)

		// /random slash command: jump to a random voice channel.
		if err := session.CreateCommand(ctx, discord.RandomCommandSchema()); err != nil {
			return fmt.Errorf("register /random command: %w", err)
		}
		session.RegisterCommand("random", func(ctx context.Context, ix *discord.Interaction) error {
			err := voiceManager.RandomVoice(ctx, ix.GuildID(), ix.UserID())
			if err != nil {
				if errors.Is(err, core.ErrNotFound) {
					return ix.Reply("❌ Нет доступных случайных комнат (или все заполнены).")
				}
				return ix.Reply("❌ Ошибка при перемещении в случайную комнату.")
			}
			return ix.Reply("🎲 Вы перемещены в случайную комнату!")
		})

		engine.Subscribe(core.EventVoiceStateUpdate, voiceManager.HandleVoiceState)
		engine.Subscribe(core.EventGuildCreate, func(ctx context.Context, e core.Event) error {
			// Register the guild so foreign-key-bearing rows (settings,
			// voice, moderation) never fail on a missing parent, and fill
			// in its real name (ensureGuild at the write sites also covers
			// ordering edge cases).
			p, _ := e.Payload.(core.GuildCreatePayload)
			if err := repos.Guilds.Ensure(ctx, storage.Guild{
				ID: e.GuildID, Name: p.Name, MemberCount: int32(p.MemberCount),
			}); err != nil {
				logger.Warn("guild onboarding failed",
					slog.Int64("guild_id", e.GuildID), slog.String("error", err.Error()))
			}
			if err := voiceManager.ReconcileGuild(ctx, e.GuildID); err != nil {
				logger.Warn("voice reconciliation failed",
					slog.Int64("guild_id", e.GuildID), slog.String("error", err.Error()))
			}
			return nil
		})

		sched.Register(scheduler.Job{
			Name: "voice-sweep", Interval: time.Minute, Jitter: 10 * time.Second,
			Run: func(ctx context.Context) error {
				n, err := voiceManager.SweepEmptyChannels(ctx)
				if err != nil {
					return err
				}
				if n > 0 {
					logger.Info("voice sweep removed empty channels", slog.Int("count", n))
				}
				return nil
			},
		})

		logger.Info("discord gateway connected", slog.Int64("bot_user_id", session.BotUserID()))
	} else {
		logger.Warn("DISCORD_TOKEN not set; running without Discord connectivity (development only)")
	}

	schedDone := make(chan error, 1)
	go func() { schedDone <- sched.Run(ctx) }()

	healthServer := health.NewServer(cfg.HealthAddr, registry, logger, cfg.PprofEnabled, metrics)
	healthDone := make(chan error, 1)
	go func() { healthDone <- healthServer.Run(ctx) }()

	logger.Info("torin started",
		slog.String("version", version),
		slog.String("health_addr", cfg.HealthAddr),
		slog.String("env", cfg.Env),
	)

	var runErr error
	select {
	case <-ctx.Done():
		logger.Info("shutdown signal received")
	case err := <-healthDone:
		runErr = err
		if err != nil && !errors.Is(err, context.Canceled) {
			logger.Error("component failed; initiating shutdown",
				slog.String("error", err.Error()))
			stop()
		}
	}

	// Bounded grace period for in-flight work to finish.
	shCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownGrace)
	defer cancel()

	if runErr == nil {
		select {
		case err := <-healthDone:
			if err != nil && !errors.Is(err, context.Canceled) {
				runErr = err
			}
		case <-shCtx.Done():
			logger.Warn("graceful shutdown deadline exceeded; forcing exit")
		}
	}

	select {
	case <-engineDone:
	case <-shCtx.Done():
		logger.Warn("event engine did not stop within grace period")
	}

	select {
	case <-schedDone:
	case <-shCtx.Done():
		logger.Warn("scheduler did not stop within grace period")
	}

	logger.Info("torin stopped")
	return runErr
}
