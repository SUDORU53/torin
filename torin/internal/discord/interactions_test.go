package discord

import (
	"testing"

	"github.com/bwmarrin/discordgo"
)

func TestInteractionPermissions(t *testing.T) {
	t.Run("nil member yields zero permissions and denies", func(t *testing.T) {
		ix := &Interaction{ic: &discordgo.InteractionCreate{}}
		if got := ix.Permissions(); got != 0 {
			t.Fatalf("Permissions() = %d, want 0", got)
		}
		if ix.HasPermission(discordgo.PermissionManageGuild) {
			t.Fatal("HasPermission(ManageGuild) = true, want false for absent member")
		}
	})

	t.Run("returns and tests server-computed permissions", func(t *testing.T) {
		const admin = discordgo.PermissionAdministrator
		ix := &Interaction{ic: &discordgo.InteractionCreate{
			Interaction: &discordgo.Interaction{
				Member: &discordgo.Member{Permissions: admin | discordgo.PermissionManageGuild},
			},
		}}
		if got := ix.Permissions(); got != admin|discordgo.PermissionManageGuild {
			t.Fatalf("Permissions() = %d", got)
		}
		if !ix.HasPermission(discordgo.PermissionManageGuild) {
			t.Fatal("HasPermission(ManageGuild) = false, want true")
		}
		if ix.HasPermission(discordgo.PermissionBanMembers) {
			t.Fatal("HasPermission(BanMembers) = true, want false")
		}
	})

	t.Run("manage guild or administrator gates setup", func(t *testing.T) {
		const manageGuild = discordgo.PermissionManageGuild
		for name, perms := range map[string]int64{
			"none":          0,
			"manage-guild":  discordgo.PermissionManageGuild,
			"administrator": discordgo.PermissionAdministrator,
		} {
			ix := &Interaction{ic: &discordgo.InteractionCreate{
				Interaction: &discordgo.Interaction{
					Member: &discordgo.Member{Permissions: perms},
				},
			}}
			p := ix.Permissions()
			allowed := p&discordgo.PermissionAdministrator == discordgo.PermissionAdministrator ||
				p&manageGuild == manageGuild
			want := perms != 0
			if allowed != want {
				t.Errorf("%s: allowed = %v, want %v", name, allowed, want)
			}
		}
	})
}
