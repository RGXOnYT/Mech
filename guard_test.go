package mech

import "testing"

func TestProgressGuardStopsRepeatedCalls(t *testing.T) {
	g := newProgressGuard()
	call := ToolCall{Name: "read_file", Arguments: map[string]any{"path": "main.go"}}
	for i := 1; i < maxRepeatedCall; i++ {
		if _, blocked := g.before(call); blocked {
			t.Fatalf("blocked on call %d", i)
		}
	}
	warn, blocked := g.before(call)
	if !blocked || warn == "" {
		t.Fatalf("expected block on call %d, got blocked=%v warn=%q", maxRepeatedCall+1, blocked, warn)
	}
	// Different arguments are a different call and are allowed through.
	other := ToolCall{Name: "read_file", Arguments: map[string]any{"path": "other.go"}}
	if _, blocked := g.before(other); blocked {
		t.Fatal("different arguments were blocked")
	}
}

func TestProgressGuardWarnsThenStopsOnFailures(t *testing.T) {
	g := newProgressGuard()
	warned := false
	stopped := false
	for i := 0; i < maxFailuresStop+2; i++ {
		w, stop := g.after(false)
		if w != "" && !warned {
			warned = true
		}
		if stop {
			stopped = true
			break
		}
	}
	if !warned || !stopped {
		t.Fatalf("warned=%v stopped=%v", warned, stopped)
	}
	// One success clears the failure streak.
	g2 := newProgressGuard()
	for i := 0; i < maxFailuresWarn-1; i++ {
		g2.after(false)
	}
	if _, stop := g2.after(true); stop {
		t.Fatal("success should reset the failure streak")
	}
	for i := 0; i < maxFailuresWarn-1; i++ {
		if _, stop := g2.after(false); stop {
			t.Fatal("premature stop after reset")
		}
	}
}

func TestProgressGuardDetectsRoundOscillation(t *testing.T) {
	g := newProgressGuard()
	calls := []ToolCall{
		{Name: "grep", Arguments: map[string]any{"pattern": "foo"}},
		{Name: "read_file", Arguments: map[string]any{"path": "a.go"}},
	}
	var warning string
	for i := 0; i < maxRepeatedRound+1; i++ {
		if w := g.round(calls); w != "" {
			warning = w
		}
	}
	if warning == "" {
		t.Fatal("expected oscillation warning")
	}
}
