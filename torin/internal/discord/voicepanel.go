package discord

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/torin/torin/internal/ratelimit"
	"github.com/torin/torin/internal/voicepanel"
)

// This file adapts internal/discord to the voice management panel: it
// renders the panel into Discord message components, posts it to a temp
// channel's linked chat, wires the per-channel button/modal handlers, and
// implements the channel mutations behind each control.

// everyOneMention is Discord's @everyone role id within any guild.
// (We resolve it via the guild state instead of hardcoding.)

// PanelActions implementation -----------------------------------------------

// Rename renames a voice channel.
func (v *VoiceActions) Rename(_ context.Context, _, channelID int64, name string) error {
	_, err := v.s.dg.ChannelEdit(i64(channelID), &discordgo.ChannelEdit{Name: name})
	return err
}

// SetUserLimit sets a voice channel's user limit (0 = unlimited).
func (v *VoiceActions) SetUserLimit(_ context.Context, _, channelID int64, limit int) error {
	_, err := v.s.dg.ChannelEdit(i64(channelID), &discordgo.ChannelEdit{UserLimit: limit})
	return err
}

// everyoneRoleID returns a guild's @everyone role id (== guild id).
func (v *VoiceActions) everyoneRoleID(guildID int64) (int64, error) {
	g, err := v.s.dg.State.Guild(i64(guildID))
	if err != nil {
		return 0, err
	}
	return mustSnowflake(g.ID), nil
}

// TogglePrivacy toggles whether @everyone can connect to the channel.
func (v *VoiceActions) TogglePrivacy(ctx context.Context, guildID, channelID int64) (bool, error) {
	everyone, err := v.everyoneRoleID(guildID)
	if err != nil {
		return false, err
	}
	private := false
	if ch, err := v.s.dg.State.Channel(i64(channelID)); err == nil {
		for _, ow := range ch.PermissionOverwrites {
			if ow.Type == discordgo.PermissionOverwriteTypeRole && mustSnowflake(ow.ID) == everyone {
				if ow.Deny&discordgo.PermissionVoiceConnect != 0 {
					private = true
				}
				break
			}
		}
	}
	target := !private
	allow, deny := int64(0), int64(0)
	if target {
		deny = discordgo.PermissionVoiceConnect
	} else {
		allow = discordgo.PermissionVoiceConnect
	}
	if err := v.s.dg.ChannelPermissionSet(i64(channelID), i64(everyone), discordgo.PermissionOverwriteTypeRole, allow, deny); err != nil {
		return false, err
	}
	return target, nil
}

// ToggleVisibility toggles whether @everyone can view the channel.
func (v *VoiceActions) ToggleVisibility(ctx context.Context, guildID, channelID int64) (bool, error) {
	everyone, err := v.everyoneRoleID(guildID)
	if err != nil {
		return false, err
	}
	hidden := false
	if ch, err := v.s.dg.State.Channel(i64(channelID)); err == nil {
		for _, ow := range ch.PermissionOverwrites {
			if ow.Type == discordgo.PermissionOverwriteTypeRole && mustSnowflake(ow.ID) == everyone {
				if ow.Deny&discordgo.PermissionViewChannel != 0 {
					hidden = true
				}
				break
			}
		}
	}
	target := !hidden
	allow, deny := int64(0), int64(0)
	if target {
		deny = discordgo.PermissionViewChannel
	} else {
		allow = discordgo.PermissionViewChannel
	}
	if err := v.s.dg.ChannelPermissionSet(i64(channelID), i64(everyone), discordgo.PermissionOverwriteTypeRole, allow, deny); err != nil {
		return false, err
	}
	return target, nil
}

// SetBitrate changes the channel's audio bitrate.
func (v *VoiceActions) SetBitrate(ctx context.Context, channelID int64, bitrate int) error {
	_, err := v.s.dg.ChannelEdit(strconv.FormatInt(channelID, 10), &discordgo.ChannelEdit{
		Bitrate: bitrate,
	})
	return err
}

// SetRegion changes the channel's voice region (rtc_region).
func (v *VoiceActions) SetRegion(ctx context.Context, channelID int64, region string) error {
	// discordgo 0.29.0 might not have RTCRegion in ChannelEdit. Send raw JSON.
	data := struct {
		RTCRegion *string `json:"rtc_region"`
	}{}
	if region != "" {
		data.RTCRegion = &region
	}
	_, err := v.s.dg.RequestWithBucketID("PATCH", discordgo.EndpointChannel(strconv.FormatInt(channelID, 10)), data, discordgo.EndpointChannel(strconv.FormatInt(channelID, 10)))
	return err
}

// ToggleWaitingRoom toggles whether @everyone may join (connect). When a
// waiting room is "on", only the owner/trusted may connect.
func (v *VoiceActions) ToggleWaitingRoom(ctx context.Context, guildID, channelID int64) (bool, error) {
	everyone, err := v.everyoneRoleID(guildID)
	if err != nil {
		return false, err
	}
	on := false
	if ch, err := v.s.dg.State.Channel(i64(channelID)); err == nil {
		for _, ow := range ch.PermissionOverwrites {
			if ow.Type == discordgo.PermissionOverwriteTypeRole && mustSnowflake(ow.ID) == everyone {
				if ow.Deny&discordgo.PermissionVoiceConnect != 0 {
					on = true
				}
				break
			}
		}
	}
	target := !on
	allow, deny := int64(0), int64(0)
	if target {
		deny = discordgo.PermissionVoiceConnect
	} else {
		allow = discordgo.PermissionVoiceConnect
	}
	if err := v.s.dg.ChannelPermissionSet(i64(channelID), i64(everyone), discordgo.PermissionOverwriteTypeRole, allow, deny); err != nil {
		return false, err
	}
	return target, nil
}

// ToggleChat toggles the text chat within the voice channel by setting
// Send Messages permission for @everyone. Returns the new enabled state.
func (v *VoiceActions) ToggleChat(ctx context.Context, guildID, channelID, _ int64) (bool, error) {
	everyone, err := v.everyoneRoleID(guildID)
	if err != nil {
		return false, err
	}
	disabled := false
	if ch, err := v.s.dg.State.Channel(i64(channelID)); err == nil {
		for _, ow := range ch.PermissionOverwrites {
			if ow.Type == discordgo.PermissionOverwriteTypeRole && mustSnowflake(ow.ID) == everyone {
				if ow.Deny&discordgo.PermissionSendMessages != 0 {
					disabled = true
				}
				break
			}
		}
	}
	targetEnabled := disabled
	allow, deny := int64(0), int64(0)
	if targetEnabled {
		allow = discordgo.PermissionSendMessages
	} else {
		deny = discordgo.PermissionSendMessages
	}
	if err := v.s.dg.ChannelPermissionSet(i64(channelID), i64(everyone), discordgo.PermissionOverwriteTypeRole, allow, deny); err != nil {
		return false, err
	}
	return targetEnabled, nil
}

// Trust grants or revokes a member's ability to connect (trusted members
// pass the waiting-room gate).
func (v *VoiceActions) Trust(_ context.Context, _, channelID, targetID int64, trusted bool) error {
	allow, deny := int64(0), int64(0)
	if trusted {
		allow = discordgo.PermissionViewChannel | discordgo.PermissionVoiceConnect
	} else {
		deny = discordgo.PermissionViewChannel | discordgo.PermissionVoiceConnect
	}
	return v.s.dg.ChannelPermissionSet(i64(channelID), i64(targetID), discordgo.PermissionOverwriteTypeMember, allow, deny)
}

// Invite lets a member join the channel.
func (v *VoiceActions) Invite(_ context.Context, _, channelID, targetID int64) error {
	return v.s.dg.ChannelPermissionSet(i64(channelID), i64(targetID), discordgo.PermissionOverwriteTypeMember,
		discordgo.PermissionViewChannel|discordgo.PermissionVoiceConnect, 0)
}

// Kick moves a member out of the voice channel.
func (v *VoiceActions) Kick(_ context.Context, _, channelID, _, targetID int64) error {
	return v.s.dg.GuildMemberMove(i64(guildIDOfChannel(v.s, channelID)), i64(targetID), nil)
}

// Block denies a member access to the channel.
func (v *VoiceActions) Block(_ context.Context, _, channelID, targetID int64, blocked bool) error {
	allow, deny := int64(0), int64(0)
	if blocked {
		deny = discordgo.PermissionViewChannel | discordgo.PermissionVoiceConnect | discordgo.PermissionSendMessages
	} else {
		allow = discordgo.PermissionViewChannel | discordgo.PermissionVoiceConnect
	}
	return v.s.dg.ChannelPermissionSet(i64(channelID), i64(targetID), discordgo.PermissionOverwriteTypeMember, allow, deny)
}

// DeleteChannelAndChat deletes a voice channel and its linked chat.
func (v *VoiceActions) DeleteChannelAndChat(_ context.Context, _, channelID, chatID int64) error {
	if chatID != 0 && chatID != channelID {
		if _, err := v.s.dg.ChannelDelete(i64(chatID)); err != nil {
			// continue; a stale chat id should not block channel deletion
		}
	}
	if _, err := v.s.dg.ChannelDelete(i64(channelID)); err != nil {
		return err
	}
	return nil
}

// ResolveMemberID parses a mention (@user, <@user>, <@!user>) or a raw
// snowflake into a user id.
func (v *VoiceActions) ResolveMemberID(_ context.Context, _ int64, input string) (int64, bool, error) {
	s := strings.TrimSpace(input)
	s = strings.TrimPrefix(s, "<@!")
	s = strings.TrimPrefix(s, "<@")
	s = strings.TrimSuffix(s, ">")
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false, nil
	}
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id == 0 {
		return 0, false, err
	}
	return id, true, nil
}

// MemberDisplayName returns a member's display name in a guild.
func (v *VoiceActions) MemberDisplayName(ctx context.Context, guildID, userID int64) (string, error) {
	return v.ResolveDisplayName(ctx, guildID, userID)
}

func guildIDOfChannel(s *Session, channelID int64) int64 {
	if ch, err := s.dg.State.Channel(i64(channelID)); err == nil {
		return mustSnowflake(ch.GuildID)
	}
	return 0
}

// Rendering + wiring --------------------------------------------------------

// renderPanel converts a neutral panel into a Discord Components V2 tree.
// Everything — title, header, owner and the buttons themselves — lives
// inside a single Container (the colored border box that replaces embeds in
// V2), so the buttons appear right inside the panel box rather than floating
// below it.
func (v *VoiceActions) renderPanel(panel *voicepanel.Panel, voiceChannelID int64, result string) []discordgo.MessageComponent {
	desc := panel.Header
	if panel.OwnerName != "" {
		desc += "\n" + panel.OwnerName
	}
	if result != "" {
		desc += "\n\n✅ " + result
	}
	accent := 0x3498DB // bright blue
	inner := []discordgo.MessageComponent{
		&discordgo.TextDisplay{Content: desc},
	}

	for _, sec := range panel.Sections {
		for _, group := range sec.Groups {
			row := &discordgo.ActionsRow{Components: make([]discordgo.MessageComponent, 0, len(group))}
			for _, b := range group {
				style := buttonStyle(b.Action)
				if b.Action == voicepanel.ActionMenuRoom || b.Action == voicepanel.ActionMenuPeoples || b.Action == voicepanel.ActionMenuSound {
					style = discordgo.PrimaryButton
				}

				row.Components = append(row.Components, &discordgo.Button{
					CustomID: voicepanel.CustomID(b.Action, voiceChannelID),
					Label:    b.Label,
					Emoji:    renderEmoji(b.Action, b.Emoji),
					Style:    style,
				})
			}
			inner = append(inner, row)
		}
	}

	return []discordgo.MessageComponent{
		&discordgo.Container{
			AccentColor: &accent,
			Components:  inner,
		},
	}
}

func buttonStyle(action string) discordgo.ButtonStyle {
	switch action {
	case voicepanel.ActionDelete, voicepanel.ActionKick, voicepanel.ActionBlock, voicepanel.ActionCallMods:
		return discordgo.DangerButton
	case voicepanel.ActionClaim, voicepanel.ActionTransfer, voicepanel.ActionWaiting, voicepanel.ActionChat:
		return discordgo.PrimaryButton
	default:
		return discordgo.SuccessButton
	}
}

// panelEmoji maps each panel action to the user's custom emoji (by Discord
// emoji ID + name) shown on its button. Rows have 4 buttons each.
var panelEmoji = map[string]struct{ id, name string }{
	voicepanel.ActionName:     {"1542582280134860891", "01_name"},
	voicepanel.ActionLimit:    {"1542582282475536394", "02_limit"},
	voicepanel.ActionPrivacy:  {"1542582283557412865", "03_privacy"},
	voicepanel.ActionWaiting:  {"1542582284970893482", "04_waiting_room"},
	voicepanel.ActionChat:     {"1542582286569054258", "05_chat"},
	voicepanel.ActionTrust:    {"1542582288926253166", "07_trust"},
	voicepanel.ActionUntrust:  {"1542582290058707087", "08_untrust"},
	voicepanel.ActionInvite:   {"1542582291866452088", "09_invite"},
	voicepanel.ActionKick:     {"1542582293057769653", "11_kick"},
	voicepanel.ActionBlock:    {"1542582297814106212", "14_block"},
	voicepanel.ActionUnblock:  {"1542582299785433139", "15_unblock"},
	voicepanel.ActionClaim:    {"1542582301249114274", "16_claim"},
	voicepanel.ActionTransfer: {"1542582302494949476", "18_transfer"},
	voicepanel.ActionDelete:   {"1542582304344375296", "20_delete"},
}

// renderEmoji returns the custom emoji component for an action, falling
// back to the panel's Unicode emoji if the action has no custom mapping.
func renderEmoji(action, unicode string) *discordgo.ComponentEmoji {
	if e, ok := panelEmoji[action]; ok && e.id != "" {
		return &discordgo.ComponentEmoji{ID: e.id, Name: e.name}
	}
	return &discordgo.ComponentEmoji{Name: unicode}
}

// CleanOldPanels deletes existing panel messages posted by the bot in chatID.
func (v *VoiceActions) CleanOldPanels(chatID int64) {
	if chatID == 0 {
		return
	}
	msgs, err := v.s.dg.ChannelMessages(i64(chatID), 50, "", "", "")
	if err != nil {
		return
	}
	var botID string
	if v.s.dg.State != nil && v.s.dg.State.User != nil {
		botID = v.s.dg.State.User.ID
	}
	for _, m := range msgs {
		if botID != "" && m.Author != nil && m.Author.ID == botID {
			if len(m.Components) > 0 || (m.Flags&discordgo.MessageFlagsIsComponentsV2 != 0) {
				_ = v.s.dg.ChannelMessageDelete(i64(chatID), m.ID)
			}
		}
	}
}

// PostPanel renders the management panel, posts it into chatID, and wires
// the per-channel button and modal handlers for voiceChannelID.
func (v *VoiceActions) PostPanel(ctx context.Context, guildID, chatID, voiceChannelID int64, ownerName string) error {
	if v.panelCtrl == nil {
		return fmt.Errorf("voice panel controller not wired")
	}
	v.CleanOldPanels(chatID)
	panel := v.panelCtrl.Panel(ownerName)
	components := v.renderPanel(panel, voiceChannelID, "")
	if _, err := v.s.dg.ChannelMessageSendComplex(i64(chatID), &discordgo.MessageSend{
		Components: components,
		Flags:      discordgo.MessageFlagsIsComponentsV2,
	}); err != nil {
		return fmt.Errorf("post voice panel: %w", err)
	}
	v.registerChannelPanel(guildID, voiceChannelID)
	return nil
}

// registerChannelPanel wires every button and modal custom_id for a temp
// voice channel to the shared panel controller.
func (v *VoiceActions) registerChannelPanel(guildID, voiceChannelID int64) {
	if v.panelCtrl == nil {
		return
	}
	for _, action := range allActions() {
		customID := voicepanel.CustomID(action, voiceChannelID)
		v.s.RegisterComponent(customID, func(ctx context.Context, ix *Interaction, cid string) error {
			return v.handleComponentPress(ctx, guildID, cid, ix)
		})
		// text-input actions also register a modal handler
		if isModalAction(action) {
			v.s.RegisterModal(customID, func(ctx context.Context, ix *Interaction, cid string) error {
				return v.handleModalSubmit(ctx, guildID, cid, ix)
			})
		}
	}
}

func allActions() []string {
	return []string{
		voicepanel.ActionName, voicepanel.ActionLimit, voicepanel.ActionPrivacy,
		voicepanel.ActionWaiting, voicepanel.ActionChat, voicepanel.ActionTrust,
		voicepanel.ActionUntrust, voicepanel.ActionInvite, voicepanel.ActionKick,
		voicepanel.ActionBlock, voicepanel.ActionUnblock,
		voicepanel.ActionClaim, voicepanel.ActionTransfer, voicepanel.ActionDelete, voicepanel.ActionCallMods,
		voicepanel.ActionRegion, voicepanel.ActionVisibility, voicepanel.ActionBitrate,
		voicepanel.ActionMenuRoom, voicepanel.ActionMenuPeoples,
		voicepanel.ActionMenuSound,
	}
}

func isModalAction(action string) bool {
	switch action {
	case voicepanel.ActionName, voicepanel.ActionLimit, voicepanel.ActionTrust,
		voicepanel.ActionUntrust, voicepanel.ActionInvite, voicepanel.ActionKick,
		voicepanel.ActionBlock, voicepanel.ActionUnblock,
		voicepanel.ActionTransfer:
		return true
	}
	return false
}

// handleComponentPress routes one button press to the controller and
// performs the appropriate Discord response.
func (v *VoiceActions) handleComponentPress(ctx context.Context, guildID int64, customID string, ix *Interaction) error {
	actorID := ix.UserID()
	if !ratelimit.Check(fmt.Sprintf("btn:%d", actorID), 2*time.Second) {
		return ix.Reply("⚠️ Вы нажимаете кнопки слишком быстро. Подождите пару секунд.")
	}

	action, channelID, ok := voicepanel.ParseCustomID(customID)
	if !ok {
		return fmt.Errorf("malformed voice panel custom id %q", customID)
	}
	if guildID == 0 {
		guildID = ix.GuildID()
	}

	// Binding check: actor must currently be inside the target voice channel.
	userVC, err := v.UserVoiceChannel(guildID, actorID)
	if err != nil || userVC != channelID {
		return ix.Reply("❌ Вы должны находиться в этом голосовом канале, чтобы управлять им.")
	}

	resp, err := v.panelCtrl.HandleButton(ctx, action, guildID, channelID, actorID)
	if err != nil {
		if errors.Is(err, voicepanel.ErrNotOwner) {
			return ix.Reply("❌ Только владелец канала может использовать эту панель.")
		}
		return err
	}

	if len(resp.EphemeralMenu) > 0 {
		var rows []discordgo.MessageComponent
		// Break the ephemeral menu buttons into rows of 4 (or 5).
		var currentRow []discordgo.MessageComponent
		for _, b := range resp.EphemeralMenu {
			currentRow = append(currentRow, &discordgo.Button{
				CustomID: voicepanel.CustomID(b.Action, channelID),
				Label:    b.Label,
				Emoji:    renderEmoji(b.Action, b.Emoji),
				Style:    buttonStyle(b.Action),
			})
			if len(currentRow) == 2 {
				rows = append(rows, &discordgo.ActionsRow{Components: currentRow})
				currentRow = nil
			}
		}
		if len(currentRow) > 0 {
			rows = append(rows, &discordgo.ActionsRow{Components: currentRow})
		}

		accent := 0x3498DB // bright blue
		inner := []discordgo.MessageComponent{
			&discordgo.TextDisplay{Content: "## Меню управления\nВыберите нужное действие ниже:"},
		}
		inner = append(inner, rows...)

		container := []discordgo.MessageComponent{
			&discordgo.Container{
				AccentColor: &accent,
				Components:  inner,
			},
		}

		return ix.dg.InteractionRespond(ix.ic.Interaction, &discordgo.InteractionResponse{
			Type: discordgo.InteractionResponseChannelMessageWithSource,
			Data: &discordgo.InteractionResponseData{
				Flags:      discordgo.MessageFlagsEphemeral | discordgo.MessageFlagsIsComponentsV2,
				Components: container,
			},
		})
	}

	if resp.Close {
		if err := ix.Ack(); err != nil {
			return err
		}
		// Reply after ack so the user sees a confirmation.
		return ix.UpdateMessage("", nil)
	}

	if resp.Modal != nil {
		return ix.ShowModal(customID, resp.Modal.Title, textInputs(customID, resp.Modal.Fields)...)
	}

	if resp.Rebuild {
		if err := ix.Ack(); err != nil {
			return err
		}
		if err := v.rebuildPanel(ctx, ix, guildID, channelID, resp.Message); err != nil {
			return err
		}
		return nil
	}

	if resp.Message != "" {
		return ix.Reply(resp.Message)
	}
	return nil
}

// handleModalSubmit routes a modal submission to the controller.
func (v *VoiceActions) handleModalSubmit(ctx context.Context, guildID int64, customID string, ix *Interaction) error {
	actorID := ix.UserID()
	if !ratelimit.Check(fmt.Sprintf("modal:%d", actorID), 3*time.Second) {
		return ix.Reply("⚠️ Вы отправляете данные слишком быстро. Подождите пару секунд.")
	}

	action, channelID, ok := voicepanel.ParseCustomID(customID)
	if !ok {
		return fmt.Errorf("malformed voice panel modal id %q", customID)
	}
	if guildID == 0 {
		guildID = ix.GuildID()
	}

	// Binding check: actor must currently be inside the target voice channel.
	userVC, err := v.UserVoiceChannel(guildID, actorID)
	if err != nil || userVC != channelID {
		return ix.Reply("❌ Вы должны находиться в этом голосовом канале, чтобы управлять им.")
	}

	resp, err := v.panelCtrl.HandleModal(ctx, action, guildID, channelID, actorID, ix.ModalInput)
	if err != nil {
		if errors.Is(err, voicepanel.ErrNotOwner) {
			return ix.Reply("❌ Только владелец канала может использовать эту панель.")
		}
		return err
	}

	if resp.Rebuild {
		if err := ix.Ack(); err != nil {
			return err
		}
		return v.rebuildPanel(ctx, ix, guildID, channelID, resp.Message)
	}

	if resp.Message != "" {
		return ix.Reply(resp.Message)
	}
	return ix.Ack()
}

// rebuildPanel edits the panel message in place to reflect new state and
// reports the outcome to the actor.
func (v *VoiceActions) rebuildPanel(ctx context.Context, ix *Interaction, guildID, channelID int64, result string) error {
	// 1. Update the ephemeral submenu / modal-submit message to show success and remove buttons.
	msgText := result
	if msgText == "" {
		msgText = "✅ Выполнено"
	}
	_ = ix.UpdateMessage(msgText, make([]discordgo.MessageComponent, 0))

	// 2. Rebuild the main panel state
	owner, err := v.panelCtrl.PanelOwnerName(ctx, guildID, channelID)
	if err != nil {
		owner = ""
	}
	panel := v.panelCtrl.Panel(owner)
	components := v.renderPanel(panel, channelID, "") // Keep main panel clean of ephemeral success messages

	// 3. Find the main panel in the channel history and edit it
	msgs, err := v.s.dg.ChannelMessages(strconv.FormatInt(channelID, 10), 50, "", "", "")
	if err == nil {
		for _, m := range msgs {
			if m.Author != nil && m.Author.Bot && len(m.Components) > 0 {
				_, _ = v.s.dg.ChannelMessageEditComplex(&discordgo.MessageEdit{
					ID:         m.ID,
					Channel:    strconv.FormatInt(channelID, 10),
					Components: &components,
				})
				break
			}
		}
	}
	return nil
}

// textInputs maps neutral modal fields to Discord text input components.
func textInputs(customID string, fields []voicepanel.ModalField) []*discordgo.TextInput {
	out := make([]*discordgo.TextInput, 0, len(fields))
	for i, f := range fields {
		out = append(out, &discordgo.TextInput{
			CustomID:    f.CustomID,
			Label:       f.Label,
			Placeholder: f.Placeholder,
			Required:    true,
			Style:       discordgo.TextInputShort,
			MinLength:   1,
			MaxLength:   100,
		})
		_ = customID
		_ = i
	}
	return out
}
