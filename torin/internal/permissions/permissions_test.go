package permissions

import (
	"sort"
	"testing"

	"github.com/bwmarrin/discordgo"
)

func TestSufficientWhenAllGranted(t *testing.T) {
	if !Sufficient(Required) {
		t.Fatal("Sufficient(Required) should be true")
	}
}

func TestSufficientWithAdministratorSuperset(t *testing.T) {
	// Administrator implies everything at the Discord API level, but this
	// package deliberately checks explicit bits only — granting exactly
	// Required must already be sufficient without relying on Administrator.
	granted := Required | discordgo.PermissionAdministrator
	if !Sufficient(granted) {
		t.Fatal("superset of Required should be sufficient")
	}
}

func TestMissingReportsAbsentBits(t *testing.T) {
	granted := int64(discordgo.PermissionViewChannel | discordgo.PermissionSendMessages)
	missing := Missing(granted)

	if Has(granted, discordgo.PermissionBanMembers) {
		t.Fatal("granted should not include BanMembers")
	}
	if missing&discordgo.PermissionBanMembers == 0 {
		t.Fatal("Missing() should flag BanMembers as absent")
	}
	if missing&discordgo.PermissionViewChannel != 0 {
		t.Fatal("Missing() should not flag a granted bit")
	}
	if Sufficient(granted) {
		t.Fatal("partial grant should not be Sufficient")
	}
}

func TestDescribeListsHumanReadableNames(t *testing.T) {
	granted := int64(0)
	names := Describe(Missing(granted))

	want := []string{
		"Kick Members", "Ban Members", "Timeout Members", "Manage Roles",
		"Manage Channels", "Manage Messages", "View Channel", "Send Messages",
		"Move Members (Voice)",
	}
	gotSet := append([]string(nil), names...)
	wantSet := append([]string(nil), want...)
	sort.Strings(gotSet)
	sort.Strings(wantSet)

	if len(gotSet) != len(wantSet) {
		t.Fatalf("Describe() = %v (%d names), want %d names", names, len(gotSet), len(wantSet))
	}
	for i := range gotSet {
		if gotSet[i] != wantSet[i] {
			t.Fatalf("Describe() mismatch: got %v want %v", gotSet, wantSet)
		}
	}
}

func TestDescribeEmptyWhenNothingMissing(t *testing.T) {
	if names := Describe(0); names != nil {
		t.Fatalf("Describe(0) = %v, want nil", names)
	}
}
