package mech

import (
	"strings"
	"testing"
	"time"
)

// One run per session: a second prompt must not enter the transcript, because
// the runtime refuses to start it and the row would claim work never done.
func TestSubmitRefusesASecondRunInOneSession(t *testing.T) {
	a := NewApp(NewFakeRuntime(), nil, "proj")
	s := a.Manager().ActiveSession()
	s.Status = StatusRunning
	s.ActiveTask = "task-1"
	a.SetDraft("second prompt")

	if cmds := a.Submit(); len(cmds) != 0 {
		t.Fatalf("cmds = %+v, want none while a run is active", cmds)
	}
	// The session opens with a welcome row; what must not appear is a USER row
	// for a prompt the runtime refused to start.
	for _, e := range s.Transcript {
		if e.Kind == EntryUser {
			t.Fatalf("a refused prompt must not be echoed: %+v", e)
		}
	}
	if !strings.Contains(a.Status(), "already active") {
		t.Fatalf("status = %q, want it to explain the refusal", a.Status())
	}
	if s.Draft != "second prompt" {
		t.Fatalf("draft = %q, the prompt must stay in the composer", s.Draft)
	}
}

// A slash command is still reachable while a run is live: /model, /help and
// friends are the window's own actions, not provider requests.
func TestSubmitStillRunsSlashCommandsDuringARun(t *testing.T) {
	a := NewApp(NewFakeRuntime(), nil, "proj")
	a.Manager().ActiveSession().Status = StatusRunning
	a.SetDraft("/tools")

	_ = a.Submit()
	s := a.Manager().ActiveSession()
	found := false
	for _, e := range s.Transcript {
		if strings.Contains(e.Text, "subagent") {
			found = true
		}
	}
	if !found {
		t.Error("/tools did not list the tools")
	}
}

// A rate-limit pause is spent in the composer: no request, no transcript row
// for work that never left the machine.
func TestSubmitRefusesDuringACooldown(t *testing.T) {
	rt := testLiveRuntime(t, nil)
	rt.block(30*time.Second, "free-models-per-day")

	a := NewApp(rt, nil, "proj")
	a.SetDraft("hi again")
	if cmds := a.Submit(); len(cmds) != 0 {
		t.Fatalf("cmds = %+v, want none during a cooldown", cmds)
	}
	if !strings.Contains(a.Status(), "try again in") {
		t.Fatalf("status = %q, want the remaining pause", a.Status())
	}
	if a.Manager().ActiveSession().Draft != "hi again" {
		t.Fatal("the prompt must stay in the composer")
	}
	if rt.registry.HasRun(a.Manager().Active) {
		t.Fatal("a cooldown must not start a run")
	}
}
