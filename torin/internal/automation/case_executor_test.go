package automation

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/torin/torin/internal/policy"
	"github.com/torin/torin/internal/storage"
)

type fakeModerationStore struct {
	created map[string]bool
	err     error
}

func (f *fakeModerationStore) CreateCaseWithStrike(_ context.Context, c storage.Case, _ *storage.Strike) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	if f.created == nil {
		f.created = make(map[string]bool)
	}
	if f.created[c.CaseRef] {
		return false, nil
	}
	f.created[c.CaseRef] = true
	return true, nil
}

func TestCaseExecutorCreatesOnFirstDelivery(t *testing.T) {
	store := &fakeModerationStore{}
	exec := CaseExecutor{Store: store}

	d := policy.Decision{CaseRef: "c1", Action: storage.ActionTimeout, Duration: time.Hour}
	if err := exec.Execute(context.Background(), d); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
}

func TestCaseExecutorReturnsAlreadyHandledOnDuplicate(t *testing.T) {
	store := &fakeModerationStore{}
	exec := CaseExecutor{Store: store}
	d := policy.Decision{CaseRef: "c1", Action: storage.ActionTimeout}

	if err := exec.Execute(context.Background(), d); err != nil {
		t.Fatalf("first Execute() error = %v", err)
	}
	err := exec.Execute(context.Background(), d)
	if !errors.Is(err, ErrAlreadyHandled) {
		t.Fatalf("second Execute() error = %v, want ErrAlreadyHandled", err)
	}
}

func TestCaseExecutorPropagatesStoreError(t *testing.T) {
	store := &fakeModerationStore{err: errors.New("db down")}
	exec := CaseExecutor{Store: store}
	if err := exec.Execute(context.Background(), policy.Decision{CaseRef: "c1"}); err == nil {
		t.Fatal("expected an error from the store")
	}
}

func TestDispatchTreatsAlreadyHandledAsSuccess(t *testing.T) {
	store := &fakeModerationStore{created: map[string]bool{"c1": true}}
	audit := &recordingAudit{}
	never := &recordingExecutor{}
	eng := New(audit, testLogger(), CaseExecutor{Store: store}, never)

	err := eng.Dispatch(context.Background(), policy.Decision{CaseRef: "c1", Action: storage.ActionTimeout})
	if err != nil {
		t.Fatalf("Dispatch() error = %v, want nil (already-handled is success)", err)
	}
	if len(never.calls) != 0 {
		t.Fatal("executor after CaseExecutor should not run when already handled")
	}
	if len(audit.entries) != 1 || audit.entries[0].Err != nil {
		t.Fatalf("audit should record success: %+v", audit.entries)
	}
}
