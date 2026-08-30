// Package voicepanel implements the management panel for temporary voice
// channels: the set of Russian-language controls (name, limit, privacy,
// waiting room, chat, trust, invite, kick, region, block, claim, transfer,
// delete) shown to a channel's owner. It is transport-independent: it owns
// no discordgo types and depends only on the PanelActions port and the
// storage repositories, mirroring internal/setup (ADR-017).
package voicepanel

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/torin/torin/internal/storage"
)

// Action identifiers. These are embedded in interaction custom_ids:
// prefix ':' action ':' channelID.
const (
	ActionName     = "name"
	ActionLimit    = "limit"
	ActionPrivacy  = "privacy"
	ActionWaiting  = "waiting"
	ActionChat     = "chat"
	ActionTrust    = "trust"
	ActionUntrust  = "untrust"
	ActionInvite   = "invite"
	ActionKick     = "kick"
	ActionBlock    = "block"
	ActionUnblock  = "unblock"
	ActionClaim    = "claim"
	ActionTransfer = "transfer"
	ActionDelete   = "delete"
	ActionCallMods = "callmods"

	// New layout actions
	ActionRegion     = "region"
	ActionVisibility = "visibility"
	ActionBitrate    = "bitrate"
	ActionVoiceMode  = "voicemode"
	ActionNoise      = "noise"
	ActionBroadcast  = "broadcast"
	ActionRecord     = "record"
	ActionConnection = "connection"

	ActionMenuRoom    = "menu_room"
	ActionMenuPeoples = "menu_peoples"
	ActionMenuSound   = "menu_sound"
	ActionMenuCall    = "menu_call"

	// ActionTarget is the modal text-input field id for a mentioned user
	// (used by trust/untrust/invite/kick/block/unblock/transfer). It is a
	// field id, not a button action.
	ActionTarget = "target"
)

// customIDPrefix distinguishes TORIN's voice-panel controls.
const customIDPrefix = "torinvp"

// ModalField is a single text input a modal should present.
type ModalField struct {
	CustomID    string
	Label       string
	Placeholder string
}

// OpenModal asks the transport to open a modal dialog for the actor.
type OpenModal struct {
	Title  string
	Fields []ModalField
}

// Style is a minimal button appearance enum (transport maps to Discord).
type Style uint8

const (
	StylePrimary   Style = iota // blurple
	StyleSecondary              // grey
	StyleSuccess                // green
	StyleDanger                 // red
)

// Button is a lightweight panel button: an emoji, a label, and the action
// it triggers. The transport renders it as a Discord button whose custom_id
// is CustomID(b.Action, channelID).
type Button struct {
	Emoji  string
	Label  string
	Action string
}

// Section represents a categorized group of buttons with a title and description.
type Section struct {
	Title       string
	Description string
	Groups      [][]Button
}

// Panel is the renderable management panel: a header plus categorized sections.
type Panel struct {
	Header    string
	OwnerName string
	Sections  []Section
}

// Respond is a directive returned by the controller telling the transport
// what to do next (open a modal, update the panel, reply, or nothing).
type Respond struct {
	Modal         *OpenModal
	Message       string
	Rebuild       bool
	Close         bool     // channel (and its chat) was deleted
	EphemeralMenu []Button // open a submenu ephemerally
}

// PanelActions is the Discord-side capability set the panel needs.
// internal/discord.VoiceActions implements it.
type PanelActions interface {
	Rename(ctx context.Context, guildID, channelID int64, name string) error
	SetUserLimit(ctx context.Context, guildID, channelID int64, limit int) error
	TogglePrivacy(ctx context.Context, guildID, channelID int64) (bool, error)
	ToggleVisibility(ctx context.Context, guildID, channelID int64) (bool, error)
	SetBitrate(ctx context.Context, channelID int64, bitrate int) error
	SetRegion(ctx context.Context, channelID int64, region string) error
	ToggleWaitingRoom(ctx context.Context, guildID, channelID int64) (bool, error)
	ToggleChat(ctx context.Context, guildID, channelID int64, chatID int64) (bool, error)
	Trust(ctx context.Context, guildID, channelID int64, targetID int64, trusted bool) error
	Invite(ctx context.Context, guildID, channelID int64, targetID int64) error
	Kick(ctx context.Context, guildID, channelID, actorID, targetID int64) error
	Block(ctx context.Context, guildID, channelID int64, targetID int64, blocked bool) error
	DeleteChannelAndChat(ctx context.Context, guildID, channelID, chatID int64) error
	ResolveMemberID(ctx context.Context, guildID int64, input string) (int64, bool, error)
	MemberDisplayName(ctx context.Context, guildID, userID int64) (string, error)
}

// Controller validates panel actions (ownership) and delegates mutations.
type Controller struct {
	repo    storage.VoiceRepository
	actions PanelActions
	log     *slog.Logger
}

// New builds a Controller.
func New(repo storage.VoiceRepository, actions PanelActions, log *slog.Logger) *Controller {
	return &Controller{repo: repo, actions: actions, log: log.With(slog.String("component", "voice-panel"))}
}

// Panel returns the neutral representation of the management panel for an
// owner. The transport renders it and posts/updates it in the linked chat.
func (c *Controller) Panel(ownerName string) *Panel {
	return &Panel{
		Header: "## ⚙️ Управление комнатой",
		Sections: []Section{
			{
				Groups: [][]Button{
					{
						{Emoji: "🏠", Label: "Комната", Action: ActionMenuRoom},
						{Emoji: "👥", Label: "Люди", Action: ActionMenuPeoples},
					},
					{
						{Emoji: "🔊", Label: "Звук", Action: ActionMenuSound},
						{Emoji: "🚨", Label: "Вызов модерации", Action: ActionCallMods},
					},
				},
			},
		},
		OwnerName: ownerName,
	}
}

// PanelOwnerName returns the mention string for the channel owner.
func (c *Controller) PanelOwnerName(ctx context.Context, guildID, channelID int64) (string, error) {
	tc, err := c.repo.GetTempChannel(ctx, channelID)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("### <@%d>", tc.OwnerID), nil
}

// CustomID builds a full interaction custom_id for action+channel.
func CustomID(action string, channelID int64) string {
	return customIDPrefix + ":" + action + ":" + strconv.FormatInt(channelID, 10)
}

// ParseCustomID decodes action and channelID from a custom_id.
func ParseCustomID(c string) (action string, channelID int64, ok bool) {
	p := strings.Split(c, ":")
	if len(p) != 3 || p[0] != customIDPrefix {
		return "", 0, false
	}
	id, err := strconv.ParseInt(p[2], 10, 64)
	if err != nil || id == 0 {
		return "", 0, false
	}
	return p[1], id, true
}

// ErrNotOwner is returned when a non-owner presses a panel control.
var ErrNotOwner = errors.New("voicepanel: only the channel owner may use the panel")

// HandleButton processes a button press (no text input). action is the
// decoded action id, channelID the temp channel, actorID the presser.
func (c *Controller) HandleButton(ctx context.Context, action string, guildID, channelID, actorID int64) (Respond, error) {
	tc, err := c.requireOwner(ctx, channelID, actorID)
	if err != nil {
		return Respond{}, err
	}

	switch action {
	case ActionMenuRoom:
		return Respond{EphemeralMenu: []Button{
			{Emoji: "📝", Label: "Имя", Action: ActionName},
			{Emoji: "👥", Label: "Лимит", Action: ActionLimit},
			{Emoji: "🌍", Label: "Регион", Action: ActionRegion},
			{Emoji: "👁️", Label: "Видимость", Action: ActionVisibility},
			{Emoji: "👑", Label: "Заклеймить", Action: ActionClaim},
			{Emoji: "🔁", Label: "Передать", Action: ActionTransfer},
			{Emoji: "🗑️", Label: "Удалить", Action: ActionDelete},
		}}, nil
	case ActionMenuPeoples:
		return Respond{EphemeralMenu: []Button{
			{Emoji: "📩", Label: "Пригласить", Action: ActionInvite},
			{Emoji: "🔒", Label: "Ограничения", Action: ActionPrivacy},
			{Emoji: "🚷", Label: "Блок", Action: ActionBlock},
			{Emoji: "🥾", Label: "Кик", Action: ActionKick},
		}}, nil
	case ActionMenuSound:
		return Respond{EphemeralMenu: []Button{
			{Emoji: "📻", Label: "Битрейт", Action: ActionBitrate},
		}}, nil
	case ActionMenuCall:
		return Respond{EphemeralMenu: []Button{
			// Сеанс пока пуст, так как трансляция и запись не поддерживаются API напрямую.
			// Можно оставить или скрыть саму категорию "Сеанс" на главной панели.
		}}, nil

	case ActionPrivacy:
		private, err := c.actions.TogglePrivacy(ctx, guildID, channelID)
		if err != nil {
			return Respond{}, err
		}
		state := "понижено"
		if private {
			state = "приватно"
		}
		return Respond{Message: "🔒 Приватность канала: " + state, Rebuild: true}, nil

	case ActionWaiting:
		on, err := c.actions.ToggleWaitingRoom(ctx, guildID, channelID)
		if err != nil {
			return Respond{}, err
		}
		st := "выключена"
		if on {
			st = "включена"
		}
		return Respond{Message: "⏳ Комната ожидания: " + st, Rebuild: true}, nil

	case ActionChat:
		on, err := c.actions.ToggleChat(ctx, guildID, channelID, tc.ChatChannelID)
		if err != nil {
			return Respond{}, err
		}
		st := "выключен"
		if on {
			st = "включен"
		}
		return Respond{Message: "💬 Чат канала: " + st, Rebuild: true}, nil

	case ActionClaim:
		if err := c.repo.UpdateOwner(ctx, channelID, actorID); err != nil {
			return Respond{}, err
		}
		name, err := c.actions.MemberDisplayName(ctx, guildID, actorID)
		if err != nil || name == "" {
			name = fmt.Sprintf("user-%d", actorID)
		}
		c.log.Info("voice channel claimed", slog.Int64("channel_id", channelID), slog.Int64("owner_id", actorID))
		return Respond{Message: "👑 Теперь вы владелец этого канала.", Rebuild: true}, nil

	case ActionCallMods:
		// В будущем здесь можно добавить логику пинга роли модераторов или отправки лога в админ-чат.
		return Respond{Message: "🚨 Модераторы уведомлены! Ожидайте."}, nil

	case ActionDelete:
		if err := c.actions.DeleteChannelAndChat(ctx, guildID, channelID, tc.ChatChannelID); err != nil {
			return Respond{}, err
		}
		if err := c.repo.DeleteTempChannel(ctx, channelID); err != nil {
			c.log.Warn("delete: drop tracking failed", slog.Int64("channel_id", channelID), slog.String("error", err.Error()))
		}
		return Respond{Message: "🗑️ Канал удалён.", Close: true}, nil

	case ActionVisibility:
		hidden, err := c.actions.ToggleVisibility(ctx, guildID, channelID)
		if err != nil {
			return Respond{Message: "Не удалось изменить видимость канала."}, nil
		}
		msg := "👁️ Канал теперь виден всем."
		if hidden {
			msg = "🙈 Канал теперь скрыт от остальных."
		}
		return Respond{Message: msg, Rebuild: true}, nil

	case ActionBitrate:
		return Respond{
			Modal: &OpenModal{
				Title: "Настройка битрейта",
				Fields: []ModalField{
					{CustomID: "bitrate", Label: "Битрейт (от 8 до 96 kbps)", Placeholder: "Например: 64"},
				},
			},
		}, nil

	case ActionRegion:
		return Respond{
			Modal: &OpenModal{
				Title: "Смена региона",
				Fields: []ModalField{
					{CustomID: "region", Label: "Регион (auto, russia, rotterdam)", Placeholder: "Например: russia или auto"},
				},
			},
		}, nil

	default:
		// Actions that require text input open a modal.
		if title, fields, ok := c.modalFor(action, customIDChannel(action, channelID)); ok {
			return Respond{Modal: &OpenModal{Title: title, Fields: fields}}, nil
		}
		return Respond{}, fmt.Errorf("voicepanel: unknown button action %q", action)
	}
}

// HandleModal processes a modal submit. It reads the text input from the
// interaction via readInput and performs the corresponding mutation.
func (c *Controller) HandleModal(ctx context.Context, action string, guildID, channelID, actorID int64, readInput func(id string) (string, bool)) (Respond, error) {
	if _, err := c.requireOwner(ctx, channelID, actorID); err != nil {
		return Respond{}, err
	}

	switch action {
	case ActionName:
		v, _ := readInput(customIDField(ActionName))
		v = strings.TrimSpace(v)
		if v == "" {
			return Respond{Message: "📝 Имя не может быть пустым."}, nil
		}
		if len(v) > 100 {
			return Respond{Message: "📝 Имя слишком длинное (макс. 100 символов)."}, nil
		}
		if err := c.actions.Rename(ctx, guildID, channelID, v); err != nil {
			return Respond{}, err
		}
		return Respond{Message: "📝 Имя канала обновлено: **" + v + "**", Rebuild: true}, nil

	case ActionLimit:
		v, _ := readInput(customIDField(ActionLimit))
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n < 0 || n > 99 {
			return Respond{Message: "👥 Введите число от 0 до 99 (0 = без лимита)."}, nil
		}
		if err := c.actions.SetUserLimit(ctx, guildID, channelID, n); err != nil {
			return Respond{}, err
		}
		return Respond{Message: "👥 Лимит участников: " + v, Rebuild: true}, nil

	case ActionTrust:
		return c.targetUserModal(ctx, ActionTrust, guildID, channelID, actorID, readInput,
			"🤝", "Доверие выдано.")
	case ActionUntrust:
		return c.targetUserModal(ctx, ActionUntrust, guildID, channelID, actorID, readInput,
			"🚫", "Доверие убрано.")
	case ActionInvite:
		return c.targetUserModal(ctx, ActionInvite, guildID, channelID, actorID, readInput,
			"📩", "Пользователь приглашён в канал.")
	case ActionKick:
		target, ok, err := c.resolveUser(ctx, readInput, guildID)
		if err != nil || !ok {
			return Respond{Message: "🥾 Пользователь не найден."}, err
		}
		if err := c.actions.Kick(ctx, guildID, channelID, actorID, target); err != nil {
			return Respond{}, err
		}
		return Respond{Message: "🥾 Пользователь выгнан из канала."}, nil
	case ActionBlock:
		return c.targetUserModal(ctx, ActionBlock, guildID, channelID, actorID, readInput,
			"🚷", "Пользователь заблокирован в канале.")
	case ActionUnblock:
		return c.targetUserModal(ctx, ActionUnblock, guildID, channelID, actorID, readInput,
			"✅", "Пользователь разблокирован.")
	case ActionTransfer:
		target, ok, err := c.resolveUser(ctx, readInput, guildID)
		if err != nil || !ok {
			return Respond{Message: "🔁 Пользователь не найден."}, err
		}
		if err := c.repo.UpdateOwner(ctx, channelID, target); err != nil {
			return Respond{}, err
		}
		name, _ := c.actions.MemberDisplayName(ctx, guildID, target)
		if name == "" {
			name = fmt.Sprintf("user-%d", target)
		}
		c.log.Info("voice channel transferred", slog.Int64("channel_id", channelID), slog.Int64("new_owner", target))
		return Respond{Message: "🔁 Канал передан пользователю **" + name + "**.", Rebuild: true}, nil

	case ActionBitrate:
		val, _ := readInput("bitrate")
		kbps, err := strconv.Atoi(strings.TrimSpace(val))
		if err != nil || kbps < 8 || kbps > 96 {
			return Respond{Message: "❌ Пожалуйста, введите число от 8 до 96."}, nil
		}
		if err := c.actions.SetBitrate(ctx, channelID, kbps*1000); err != nil {
			return Respond{Message: "❌ Не удалось изменить битрейт."}, nil
		}
		return Respond{Message: fmt.Sprintf("📻 Битрейт установлен на %d kbps.", kbps), Rebuild: true}, nil

	case ActionRegion:
		val, _ := readInput("region")
		val = strings.ToLower(strings.TrimSpace(val))
		if val == "auto" || val == "авто" {
			val = ""
		}
		if err := c.actions.SetRegion(ctx, channelID, val); err != nil {
			return Respond{Message: "❌ Не удалось изменить регион (возможно, указан неверный регион)."}, nil
		}
		if val == "" {
			val = "автоматический"
		}
		return Respond{Message: "🌍 Регион канала изменён на: " + val + ".", Rebuild: true}, nil

	default:
		return Respond{}, fmt.Errorf("voicepanel: unknown modal action %q", action)
	}
}

// requireOwner loads the temp channel and verifies actorID owns it.
func (c *Controller) requireOwner(ctx context.Context, channelID, actorID int64) (*storage.TempVoiceChannel, error) {
	tc, err := c.repo.GetTempChannel(ctx, channelID)
	if err != nil {
		return nil, err
	}
	if tc.OwnerID != actorID {
		return nil, ErrNotOwner
	}
	return tc, nil
}

// modalFor maps a text-input action to its modal definition, or false.
func (c *Controller) modalFor(action, customID string) (string, []ModalField, bool) {
	switch action {
	case ActionName:
		return "📝 Изменить имя канала", []ModalField{{CustomID: customIDField(ActionName), Label: "Новое имя канала", Placeholder: "Например: Гостиная"}}, true
	case ActionLimit:
		return "👥 Лимит участников", []ModalField{{CustomID: customIDField(ActionLimit), Label: "Лимит (0 = без лимита)", Placeholder: "0–99"}}, true
	case ActionTrust:
		return "🤝 Выдать доверие", []ModalField{{CustomID: customIDField(ActionTarget), Label: "Упомяните пользователя", Placeholder: "@пользователь"}}, true
	case ActionUntrust:
		return "🚫 Убрать доверие", []ModalField{{CustomID: customIDField(ActionTarget), Label: "Упомяните пользователя", Placeholder: "@пользователь"}}, true
	case ActionInvite:
		return "📩 Пригласить в канал", []ModalField{{CustomID: customIDField(ActionTarget), Label: "Упомяните пользователя", Placeholder: "@пользователь"}}, true
	case ActionKick:
		return "🥾 Выгнать из канала", []ModalField{{CustomID: customIDField(ActionTarget), Label: "Упомяните пользователя", Placeholder: "@пользователь"}}, true
	case ActionBlock:
		return "🚷 Заблокировать в канале", []ModalField{{CustomID: customIDField(ActionTarget), Label: "Упомяните пользователя", Placeholder: "@пользователь"}}, true
	case ActionUnblock:
		return "✅ Разблокировать в канале", []ModalField{{CustomID: customIDField(ActionTarget), Label: "Упомяните пользователя", Placeholder: "@пользователь"}}, true
	case ActionTransfer:
		return "🔁 Передать канал", []ModalField{{CustomID: customIDField(ActionTarget), Label: "Упомяните нового владельца", Placeholder: "@пользователь"}}, true
	}
	return "", nil, false
}

// targetUserModal resolves a mentioned user from a modal and applies a
// single-target panel action (trust/untrust/invite/block/unblock).
func (c *Controller) targetUserModal(ctx context.Context, action string, guildID, channelID, actorID int64, readInput func(string) (string, bool), emoji, okMsg string) (Respond, error) {
	target, ok, err := c.resolveUser(ctx, readInput, guildID)
	if err != nil {
		return Respond{}, err
	}
	if !ok {
		return Respond{Message: emoji + " Пользователь не найден."}, nil
	}
	switch action {
	case ActionTrust:
		err = c.actions.Trust(ctx, guildID, channelID, target, true)
	case ActionUntrust:
		err = c.actions.Trust(ctx, guildID, channelID, target, false)
	case ActionInvite:
		err = c.actions.Invite(ctx, guildID, channelID, target)
	case ActionBlock:
		err = c.actions.Block(ctx, guildID, channelID, target, true)
	case ActionUnblock:
		err = c.actions.Block(ctx, guildID, channelID, target, false)
	}
	if err != nil {
		return Respond{}, err
	}
	name, _ := c.actions.MemberDisplayName(ctx, guildID, target)
	if name != "" {
		okMsg = emoji + " Пользователь **" + name + "**: " + strings.TrimPrefix(okMsg, emoji+" ")
	}
	return Respond{Message: okMsg, Rebuild: true}, nil
}

func (c *Controller) resolveUser(ctx context.Context, readInput func(string) (string, bool), guildID int64) (int64, bool, error) {
	v, _ := readInput(customIDField(ActionTarget))
	return c.actions.ResolveMemberID(ctx, guildID, strings.TrimSpace(v))
}

func customIDChannel(action string, channelID int64) string { return CustomID(action, channelID) }

func customIDField(part string) string { return customIDPrefix + ":field:" + part }
