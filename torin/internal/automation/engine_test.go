package automation

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"

	"github.com/torin/torin/internal/policy"
	"github.com/torin/torin/internal/storage"
)

func testLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

type recordingExecutor struct {
	mu    sync.Mutex
	calls []policy.Decision
	err   error
}

func (r *recordingExecutor) Execute(_ context.Context, d policy.Decision) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, d)
	return r.err
}

type recordingAudit struct {
	mu      sync.Mutex
	entries []AuditEntry
}

func (r *recordingAudit) Record(_ context.Context, e AuditEntry) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = append(r.entries, e)
	return nil
}

func TestDispatchCallsExecutorAndRecordsAudit(t *testing.T) {
	exec := &recordingExecutor{}
	audit := &recordingAudit{}
	eng := New(audit, testLogger(), exec)

	d := policy.Decision{GuildID: 1, UserID: 2, Action: storage.ActionTimeout, CaseRef: "c1"}
	if err := eng.Dispatch(context.Background(), d); err != nil {
		t.Fatalf("Dispatch() error = %v", err)
	}

	if len(exec.calls) != 1 || exec.calls[0].CaseRef != "c1" {
		t.Fatalf("executor calls = %+v", exec.calls)
	}
	if len(audit.entries) != 1 || audit.entries[0].Err != nil {
		t.Fatalf("audit entries = %+v", audit.entries)
	}
	if s := eng.Snapshot(); s.Dispatched != 1 || s.Succeeded != 1 || s.Failed != 0 || s.AlreadyHandled != 0 {
		t.Fatalf("Snapshot() = %+v, want one success", s)
	}
}

func TestSnapshotCountsFailuresAndAlreadyHandled(t *testing.T) {
	audit := &recordingAudit{}
	failing := New(audit, testLogger(), &recordingExecutor{err: errors.New("x")})
	_ = failing.Dispatch(context.Background(), policy.Decision{CaseRef: "f1"})
	if s := failing.Snapshot(); s.Failed != 1 || s.Succeeded != 0 {
		t.Fatalf("Snapshot() = %+v, want one failure", s)
	}

	store := &fakeModerationStore{created: map[string]bool{"c1": true}}
	dup := New(audit, testLogger(), CaseExecutor{Store: store})
	_ = dup.Dispatch(context.Background(), policy.Decision{CaseRef: "c1", Action: storage.ActionTimeout})
	if s := dup.Snapshot(); s.AlreadyHandled != 1 || s.Succeeded != 0 || s.Failed != 0 {
		t.Fatalf("Snapshot() = %+v, want one already-handled", s)
	}
}

func TestDispatchStopsAtFirstFailingExecutorAndRecordsError(t *testing.T) {
	failing := &recordingExecutor{err: errors.New("discord api down")}
	never := &recordingExecutor{}
	audit := &recordingAudit{}
	eng := New(audit, testLogger(), failing, never)

	d := policy.Decision{CaseRef: "c2"}
	err := eng.Dispatch(context.Background(), d)
	if err == nil {
		t.Fatal("Dispatch() should return the executor error")
	}
	if len(never.calls) != 0 {
		t.Fatal("second executor should not run after the first fails")
	}
	if len(audit.entries) != 1 || audit.entries[0].Err == nil {
		t.Fatalf("audit should record the failure: %+v", audit.entries)
	}
}

func TestDispatchRunsMultipleExecutorsInOrder(t *testing.T) {
	var order []string
	mkExec := func(name string) Executor {
		return execFunc(func(_ context.Context, _ policy.Decision) error {
			order = append(order, name)
			return nil
		})
	}
	audit := &recordingAudit{}
	eng := New(audit, testLogger(), mkExec("persist"), mkExec("enforce"))

	_ = eng.Dispatch(context.Background(), policy.Decision{CaseRef: "c3"})
	if len(order) != 2 || order[0] != "persist" || order[1] != "enforce" {
		t.Fatalf("execution order = %v, want [persist enforce]", order)
	}
}

func TestLogAuditRecorderNeverErrors(t *testing.T) {
	r := LogAuditRecorder{Log: testLogger()}
	if err := r.Record(context.Background(), AuditEntry{Decision: policy.Decision{CaseRef: "c4"}}); err != nil {
		t.Fatalf("Record() error = %v", err)
	}
	if err := r.Record(context.Background(), AuditEntry{Err: errors.New("x")}); err != nil {
		t.Fatalf("Record() error = %v", err)
	}
}

// execFunc adapts a function to the Executor interface for test wiring.
type execFunc func(ctx context.Context, d policy.Decision) error

func (f execFunc) Execute(ctx context.Context, d policy.Decision) error { return f(ctx, d) }
