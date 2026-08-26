# ADR-017: `/setup` Slash Command for Server Bootstrap

## Status

Accepted (Phase 13).

## Context

TORIN needs Discord-side scaffolding to function: a category to group its
channels, a private moderation-log channel (written to by the audit path),
and a "join-to-create" voice hub (consumed by the Voice Manager). Before
this command, an operator had to create those channels by hand and then
manually record their IDs — error-prone and undocumented.

## Problem

How should TORIN provision its required Discord channels on a server it has
just been invited to, without exposing moderation capabilities to ordinary
members and without hardcoding any server-specific identifiers?

## Decision

Add a single slash command, `/setup`, available only in guilds, that:

1. Authorizes the invoker (guild owner **or** holder of Manage Guild).
2. Creates a `TORIN` category.
3. Creates a `torin-mod-log` text channel under it and denies `@everyone`
   the View Channel permission (private audit log).
4. Creates a `➕ ┊ Join to Create` voice channel under it.
5. Persists the mod-log channel ID in `guild_settings.mod_log_channel_id`
   and the voice hub ID in `voice_configuration` (via `UpsertConfig`).

The Discord-mutating calls live in `internal/discord.GuildActions` (transport
only). The authorization, ordering, and persistence live in a new,
transport-free `internal/setup` package that depends only on a `GuildActions`
port and the storage repositories — so the orchestration is unit-testable
without a live Gateway. The command schema is registered with Discord on
startup via `Session.CreateCommand` (idempotent on the command name).

Re-running `/setup` recreates the scaffolding and overwrites the stored IDs;
previous channels are left in place (TORIN tracks only the latest IDs).

## Alternatives

- **Web dashboard / onboarding API**: richer UX but a large new surface with
  its own auth; out of scope for an autonomous bot MVP.
- **Auto-create on first event (GUILD_CREATE)**: would run with arbitrary
  permissions and surprise admins; explicit `/setup` keeps a human in the
  loop and satisfies least-privilege/auditability (security.md §2).
- **Hardcode channel names/IDs per guild**: rejected — violates the
  configuration-by-exception invariant and the no-hardcode rule.

## Consequences

- New package `internal/setup` and a `GuildActions` port implemented by
  `internal/discord`.
- `GuildSettingsRepository` gains `UpdateModLogChannel`.
- The bot now registers a global slash command; Discord shows it to all
  guilds the bot is in (still gated by the in-handler permission check).
- `mod_log_channel_id` becomes meaningful; future work can post audit
  entries there.

## Risks

- A user with Manage Guild who runs `/setup` twice litters the server with
  duplicate categories/channels (old ones orphaned). Acceptable for MVP; a
  future improvement could detect existing TORIN scaffolding and no-op.
- Channel-permission call depends on the bot having `Manage Channels` and
  `Manage Roles`; if missing, the command fails closed with a logged error
  (no partial mute of security).

## Revisit Conditions

- When a web dashboard or richer onboarding flow is built.
- When idempotent re-run (detect-and-skip existing scaffolding) is required
  to avoid channel litter.
- When additional bootstrap artifacts (e.g., reaction-role setup, welcome
  channel) are added to the same command.
