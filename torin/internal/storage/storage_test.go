package storage

import "testing"

func TestResolveEscalation(t *testing.T) {
	steps := DefaultEscalation

	cases := []struct {
		name    string
		strikes int
		want    ModerationAction
		wantOk  bool
	}{
		{"zero strikes: no policy applies", 0, "", false},
		{"first strike: 1h timeout", 1, ActionTimeout, true},
		{"second strike: 24h timeout", 2, ActionTimeout, true},
		{"third strike: 7d timeout", 3, ActionTimeout, true},
		{"beyond configured ladder stays at last step", 10, ActionTimeout, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			step, ok := ResolveEscalation(tc.strikes, steps)
			if ok != tc.wantOk {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOk)
			}
			if ok && step.Action != tc.want {
				t.Fatalf("action = %v, want %v", step.Action, tc.want)
			}
		})
	}
}

func TestResolveEscalationDurations(t *testing.T) {
	step, ok := ResolveEscalation(3, DefaultEscalation)
	if !ok {
		t.Fatal("expected a match for 3 strikes")
	}
	d, err := ParsePolicyDuration(step.Duration)
	if err != nil {
		t.Fatalf("ParsePolicyDuration(%q) error = %v", step.Duration, err)
	}
	if d.Hours() != 168 {
		t.Fatalf("duration = %s, want 168h (7d)", d)
	}
}

func TestParsePolicyDuration(t *testing.T) {
	cases := []struct {
		in      string
		wantH   float64
		wantErr bool
	}{
		{"1h", 1, false},
		{"24h", 24, false},
		{"7d", 168, false},
		{"1D", 24, false}, // case-insensitive
		{"0d", 0, true},
		{"-1h", 0, true},
		{"garbage", 0, true},
		{"", 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			d, err := ParsePolicyDuration(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q", tc.in)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", tc.in, err)
			}
			if d.Hours() != tc.wantH {
				t.Fatalf("ParsePolicyDuration(%q) = %s, want %gh", tc.in, d, tc.wantH)
			}
		})
	}
}

func TestModerationActionValid(t *testing.T) {
	valid := []ModerationAction{ActionWarn, ActionTimeout, ActionKick, ActionBan, ActionUnban, ActionPurge}
	for _, a := range valid {
		if !a.Valid() {
			t.Errorf("%q should be valid", a)
		}
	}
	if ModerationAction("nuke").Valid() {
		t.Error(`"nuke" should not be valid`)
	}
}
