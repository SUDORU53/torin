package policy

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/torin/torin/internal/core"
	"github.com/torin/torin/internal/storage"
)

func testLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// ---- RuleEngine ----

func TestRuleEngineFiresRegisteredRule(t *testing.T) {
	re := NewRuleEngine(testLogger())
	re.Register(core.EventMessageCreate, func(ctx context.Context, e core.Event) (Violation, bool, error) {
		return Violation{Type: "test"}, true, nil
	})

	vs := re.Evaluate(context.Background(), core.Event{Type: core.EventMessageCreate})
	if len(vs) != 1 || vs[0].Type != "test" {
		t.Fatalf("Evaluate() = %+v, want one 'test' violation", vs)
	}
}

func TestRuleEngineMultipleRulesAllRun(t *testing.T) {
	re := NewRuleEngine(testLogger())
	re.Register(core.EventMessageCreate, func(ctx context.Context, e core.Event) (Violation, bool, error) {
		return Violation{Type: "a"}, true, nil
	})
	re.Register(core.EventMessageCreate, func(ctx context.Context, e core.Event) (Violation, bool, error) {
		return Violation{Type: "b"}, true, nil
	})

	vs := re.Evaluate(context.Background(), core.Event{Type: core.EventMessageCreate})
	if len(vs) != 2 {
		t.Fatalf("Evaluate() returned %d violations, want 2", len(vs))
	}
}

func TestRuleEngineSkipsNonFiring(t *testing.T) {
	re := NewRuleEngine(testLogger())
	re.Register(core.EventMessageCreate, func(ctx context.Context, e core.Event) (Violation, bool, error) {
		return Violation{}, false, nil
	})
	if vs := re.Evaluate(context.Background(), core.Event{Type: core.EventMessageCreate}); vs != nil {
		t.Fatalf("Evaluate() = %v, want nil", vs)
	}
}

func TestRuleEngineErrorIsSkippedNotFatal(t *testing.T) {
	re := NewRuleEngine(testLogger())
	re.Register(core.EventMessageCreate, func(ctx context.Context, e core.Event) (Violation, bool, error) {
		return Violation{}, false, errors.New("boom")
	})
	re.Register(core.EventMessageCreate, func(ctx context.Context, e core.Event) (Violation, bool, error) {
		return Violation{Type: "ok"}, true, nil
	})
	vs := re.Evaluate(context.Background(), core.Event{Type: core.EventMessageCreate})
	if len(vs) != 1 || vs[0].Type != "ok" {
		t.Fatalf("Evaluate() = %+v, want the second rule's violation despite the first erroring", vs)
	}
}

func TestRuleEngineUnregisteredTypeReturnsNil(t *testing.T) {
	re := NewRuleEngine(testLogger())
	if vs := re.Evaluate(context.Background(), core.Event{Type: core.EventMessageDelete}); vs != nil {
		t.Fatalf("Evaluate() = %v, want nil for unregistered type", vs)
	}
}

// ---- MessageFrequencyRule ----

type fakeCounter struct{ n int64 }

func (f *fakeCounter) IncrementWindow(context.Context, string, time.Duration) (int64, error) {
	f.n++
	return f.n, nil
}

func TestMessageFrequencyRuleFiresOverThreshold(t *testing.T) {
	c := &fakeCounter{}
	rule := NewMessageFrequencyRule(c, 3, time.Second)
	evt := core.Event{
		ID: "e1", Type: core.EventMessageCreate, GuildID: 1, UserID: 2,
		Payload: core.MessageCreatePayload{},
	}

	for i := 0; i < 3; i++ {
		if _, ok, err := rule(context.Background(), evt); ok || err != nil {
			t.Fatalf("message %d: ok=%v err=%v, want no violation yet", i+1, ok, err)
		}
	}
	v, ok, err := rule(context.Background(), evt)
	if err != nil || !ok {
		t.Fatalf("4th message: ok=%v err=%v, want violation", ok, err)
	}
	if v.Type != "message_frequency" || v.GuildID != 1 || v.UserID != 2 {
		t.Fatalf("violation = %+v", v)
	}
	if v.DedupKey == "" {
		t.Error("DedupKey must not be empty")
	}
}

func TestMessageFrequencyRuleIgnoresBots(t *testing.T) {
	c := &fakeCounter{n: 100}
	rule := NewMessageFrequencyRule(c, 1, time.Second)
	evt := core.Event{
		Type: core.EventMessageCreate, GuildID: 1, UserID: 2,
		Payload: core.MessageCreatePayload{AuthorBot: true},
	}
	if _, ok, err := rule(context.Background(), evt); ok || err != nil {
		t.Fatalf("bot message should never fire: ok=%v err=%v", ok, err)
	}
}

func TestMessageFrequencyRuleIgnoresOtherPayloads(t *testing.T) {
	c := &fakeCounter{n: 100}
	rule := NewMessageFrequencyRule(c, 1, time.Second)
	evt := core.Event{Type: core.EventMessageCreate, GuildID: 1, UserID: 2, Payload: core.BanPayload{}}
	if _, ok, _ := rule(context.Background(), evt); ok {
		t.Fatal("wrong payload type should never fire")
	}
}

// ---- Decide ----

func TestDecideFirstStrikeIsOneHourTimeout(t *testing.T) {
	v := Violation{GuildID: 1, UserID: 2, Type: "message_frequency", Severity: 3, DedupKey: "k1"}
	d, ok := Decide(v, 0, nil) // activeStrikes=0 -> this becomes strike #1
	if !ok {
		t.Fatal("expected a decision")
	}
	if d.Action != storage.ActionTimeout || d.Duration != time.Hour {
		t.Fatalf("decision = %+v, want 1h timeout", d)
	}
	if d.Source != storage.SourceAutomatic {
		t.Errorf("Source = %v, want automatic", d.Source)
	}
	if d.CaseRef == "" {
		t.Error("CaseRef must not be empty (idempotency key)")
	}
}

func TestDecideEscalatesWithActiveStrikes(t *testing.T) {
	v := Violation{GuildID: 1, UserID: 2, Type: "message_frequency", DedupKey: "k1"}

	d1, _ := Decide(v, 1, nil) // becomes strike #2
	if d1.Duration != 24*time.Hour {
		t.Fatalf("strike 2 duration = %s, want 24h", d1.Duration)
	}

	d2, _ := Decide(v, 2, nil) // becomes strike #3
	if d2.Duration != 7*24*time.Hour {
		t.Fatalf("strike 3 duration = %s, want 168h", d2.Duration)
	}
}

func TestDecideUsesGuildOverrideEscalation(t *testing.T) {
	v := Violation{GuildID: 1, UserID: 2, Type: "x", DedupKey: "k1"}
	settings := &storage.GuildSettings{
		Escalation: []storage.EscalationStep{
			{Strikes: 1, Action: storage.ActionWarn, Duration: "1h"},
		},
	}
	d, ok := Decide(v, 0, settings)
	if !ok {
		t.Fatal("expected a decision")
	}
	if d.Action != storage.ActionWarn {
		t.Fatalf("Action = %v, want warn (guild override)", d.Action)
	}
}

func TestDecideCaseRefIsDeterministic(t *testing.T) {
	v := Violation{GuildID: 1, UserID: 2, Type: "x", DedupKey: "same-key"}
	d1, _ := Decide(v, 0, nil)
	d2, _ := Decide(v, 0, nil)
	if d1.CaseRef != d2.CaseRef {
		t.Fatalf("CaseRef not deterministic: %q vs %q", d1.CaseRef, d2.CaseRef)
	}
}
