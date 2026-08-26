// Package permissions defines the Discord permission bits TORIN requires
// to operate autonomously and provides pure checks against a granted
// bitmask. These bits are a protocol-level concept (Discord permission
// flags), not business policy, which is why this package may reference
// them directly without violating the transport/business boundary.
package permissions

import "github.com/bwmarrin/discordgo"

// Required is the minimal permission set for full autonomous operation:
// moderation (kick/ban/timeout/purge), role and channel management for
// temp-voice and safe-default provisioning, and baseline read/send access
// for control-surface responses and audit visibility.
const Required int64 = discordgo.PermissionKickMembers |
	discordgo.PermissionBanMembers |
	discordgo.PermissionModerateMembers |
	discordgo.PermissionManageRoles |
	discordgo.PermissionManageChannels |
	discordgo.PermissionManageMessages |
	discordgo.PermissionViewChannel |
	discordgo.PermissionSendMessages |
	discordgo.PermissionVoiceMoveMembers

// bitNames maps individual permission bits to human-readable labels for
// admin-facing diagnostics (onboarding output, Phase 9).
var bitNames = []struct {
	bit  int64
	name string
}{
	{discordgo.PermissionKickMembers, "Kick Members"},
	{discordgo.PermissionBanMembers, "Ban Members"},
	{discordgo.PermissionModerateMembers, "Timeout Members"},
	{discordgo.PermissionManageRoles, "Manage Roles"},
	{discordgo.PermissionManageChannels, "Manage Channels"},
	{discordgo.PermissionManageMessages, "Manage Messages"},
	{discordgo.PermissionViewChannel, "View Channel"},
	{discordgo.PermissionSendMessages, "Send Messages"},
	{discordgo.PermissionVoiceMoveMembers, "Move Members (Voice)"},
}

// Has reports whether granted contains every bit set in required.
func Has(granted, required int64) bool {
	return granted&required == required
}

// Missing returns the subset of Required absent from granted.
func Missing(granted int64) int64 {
	return Required &^ granted
}

// Describe renders missing permission bits as human-readable names, in a
// stable order, for onboarding diagnostics and admin-facing messages.
func Describe(missingBits int64) []string {
	if missingBits == 0 {
		return nil
	}
	var names []string
	for _, b := range bitNames {
		if missingBits&b.bit != 0 {
			names = append(names, b.name)
		}
	}
	return names
}

// Sufficient reports whether granted satisfies Required in full. Callers
// use this before attempting any moderation/automation action so failures
// are diagnosed proactively rather than surfacing as opaque Discord API
// errors (plan §4: TORIN checks permissions autonomously after install).
func Sufficient(granted int64) bool {
	return Has(granted, Required)
}
