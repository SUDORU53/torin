package automation

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/torin/torin/internal/policy"
	"github.com/torin/torin/internal/storage"
)

type fakeEnforcer struct {
	timeoutCalled, kickCalled, banCalled, unbanCalled bool
	err                                               error
}

func (f *fakeEnforcer) Timeout(context.Context, int64, int64, time.Time, string) error {
	f.timeoutCalled = true
	return f.err
}
func (f *fakeEnforcer) Kick(context.Context, int64, int64, string) error {
	f.kickCalled = true
	return f.err
}
func (f *fakeEnforcer) Ban(context.Context, int64, int64, string) error {
	f.banCalled = true
	return f.err
}
func (f *fakeEnforcer) Unban(context.Context, int64, int64, string) error {
	f.unbanCalled = true
	return f.err
}

func TestDiscordExecutorDispatchesByAction(t *testing.T) {
	cases := []struct {
		action storage.ModerationAction
		check  func(*fakeEnforcer) bool
	}{
		{storage.ActionTimeout, func(f *fakeEnforcer) bool { return f.timeoutCalled }},
		{storage.ActionKick, func(f *fakeEnforcer) bool { return f.kickCalled }},
		{storage.ActionBan, func(f *fakeEnforcer) bool { return f.banCalled }},
		{storage.ActionUnban, func(f *fakeEnforcer) bool { return f.unbanCalled }},
	}
	for _, tc := range cases {
		t.Run(string(tc.action), func(t *testing.T) {
			f := &fakeEnforcer{}
			exec := DiscordExecutor{Enforcer: f}
			if err := exec.Execute(context.Background(), policy.Decision{Action: tc.action}); err != nil {
				t.Fatalf("Execute() error = %v", err)
			}
			if !tc.check(f) {
				t.Fatalf("expected enforcer method for action %s to be called", tc.action)
			}
		})
	}
}

func TestDiscordExecutorWarnAndPurgeAreNoOps(t *testing.T) {
	f := &fakeEnforcer{}
	exec := DiscordExecutor{Enforcer: f}
	for _, a := range []storage.ModerationAction{storage.ActionWarn, storage.ActionPurge} {
		if err := exec.Execute(context.Background(), policy.Decision{Action: a}); err != nil {
			t.Fatalf("Execute(%s) error = %v", a, err)
		}
	}
	if f.timeoutCalled || f.kickCalled || f.banCalled || f.unbanCalled {
		t.Fatal("warn/purge must not call any enforcer method")
	}
}

func TestDiscordExecutorPropagatesEnforcerError(t *testing.T) {
	f := &fakeEnforcer{err: errors.New("discord api error")}
	exec := DiscordExecutor{Enforcer: f}
	if err := exec.Execute(context.Background(), policy.Decision{Action: storage.ActionBan}); err == nil {
		t.Fatal("expected error to propagate")
	}
}

func TestDiscordExecutorUnsupportedAction(t *testing.T) {
	exec := DiscordExecutor{Enforcer: &fakeEnforcer{}}
	if err := exec.Execute(context.Background(), policy.Decision{Action: "nuke"}); err == nil {
		t.Fatal("expected an error for an unsupported action")
	}
}
