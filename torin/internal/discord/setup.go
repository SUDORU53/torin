package discord

import (
	"context"

	"github.com/bwmarrin/discordgo"
)

// GuildActions adapts an open Session to the setup.GuildActions port
// (internal/setup). It performs only Discord REST mutations; all
// authorization and orchestration lives in the setup package (architecture
// invariant: discord is transport-only).
type GuildActions struct{ s *Session }

// NewGuildActions wraps s for the /setup command.
func NewGuildActions(s *Session) *GuildActions { return &GuildActions{s: s} }

// CreateCategory makes a top-level category channel.
func (g *GuildActions) CreateCategory(guildID int64, name string) (int64, error) {
	ch, err := g.s.dg.GuildChannelCreateComplex(i64(guildID), discordgo.GuildChannelCreateData{
		Name: name,
		Type: discordgo.ChannelTypeGuildCategory,
	})
	if err != nil {
		return 0, err
	}
	return mustSnowflake(ch.ID), nil
}

// CreateTextChannel makes a text channel under parentID.
func (g *GuildActions) CreateTextChannel(guildID, parentID int64, name string) (int64, error) {
	ch, err := g.s.dg.GuildChannelCreateComplex(i64(guildID), discordgo.GuildChannelCreateData{
		Name:     name,
		Type:     discordgo.ChannelTypeGuildText,
		ParentID: i64(parentID),
	})
	if err != nil {
		return 0, err
	}
	return mustSnowflake(ch.ID), nil
}

// CreateVoiceChannel makes a voice channel under parentID.
func (g *GuildActions) CreateVoiceChannel(guildID, parentID int64, name string) (int64, error) {
	ch, err := g.s.dg.GuildChannelCreateComplex(i64(guildID), discordgo.GuildChannelCreateData{
		Name:     name,
		Type:     discordgo.ChannelTypeGuildVoice,
		ParentID: i64(parentID),
	})
	if err != nil {
		return 0, err
	}
	return mustSnowflake(ch.ID), nil
}

// SetChannelPrivate denies @everyone the View Channel permission so the
// moderation log stays hidden from ordinary members.
func (g *GuildActions) SetChannelPrivate(channelID, everyoneRoleID int64) error {
	return g.s.dg.ChannelPermissionSet(
		i64(channelID), i64(everyoneRoleID), discordgo.PermissionOverwriteTypeRole,
		0, discordgo.PermissionViewChannel,
	)
}

// EveryoneRoleID returns the guild's @everyone role snowflake, which equals
// the guild id on Discord.
func (g *GuildActions) EveryoneRoleID(guildID int64) (int64, error) {
	guild, err := g.s.dg.State.Guild(i64(guildID))
	if err != nil {
		return 0, err
	}
	return mustSnowflake(guild.ID), nil
}

// HasManageGuild reports whether userID may administrate guildID: guild
// owner, or a member whose resolved permissions include Manage Guild.
func (g *GuildActions) HasManageGuild(guildID, userID int64) (bool, error) {
	guild, err := g.s.dg.State.Guild(i64(guildID))
	if err != nil {
		return false, err
	}
	if mustSnowflake(guild.OwnerID) == userID {
		return true, nil
	}
	mem, err := g.s.dg.GuildMember(i64(guildID), i64(userID))
	if err != nil {
		return false, err
	}
	return mem.Permissions&discordgo.PermissionManageGuild != 0, nil
}

// CreateCommand registers a slash-command schema with Discord. Re-issuing
// an identical schema is idempotent on the command name. Called once after
// the Gateway is open (main.go).
func (s *Session) CreateCommand(ctx context.Context, cmd *discordgo.ApplicationCommand) error {
	_, err := s.dg.ApplicationCommandCreate(s.dg.State.User.ID, "", cmd)
	return err
}

// SetupCommandSchema is the registered slash-command definition for /setup.
func SetupCommandSchema() *discordgo.ApplicationCommand {
	return &discordgo.ApplicationCommand{
		Name:        "setup",
		Description: "Bootstraps TORIN: creates its category, private mod-log channel, and join-to-create voice hub.",
	}
}
