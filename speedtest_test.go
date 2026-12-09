package mech

import (
	"strings"
	"testing"
	"time"
)

// The speed test is timed where deltas land in ApplyEvent, so the test drives
// ApplyEvent directly and backdates the bench clock to known offsets. Phase 1
// is the tiny ping request; phase 2 is the long tok/s run.
func TestSpeedTestMeasuresTokPerSec(t *testing.T) {
	a := NewApp(NewMockRuntime(), nil, "proj")
	s := a.mgr.ActiveSession()

	cmds := a.cmdSpeedTest(s.ID)
	if len(cmds) != 1 || cmds[0].Kind != EffectStartRun || cmds[0].Mode != ModeAsk || cmds[0].Prompt != pingPrompt {
		t.Fatalf("cmdSpeedTest = %+v, want the ping ASK EffectStartRun", cmds)
	}
	if a.speed == nil || !a.speed.Running {
		t.Fatalf("speed = %+v, want running reading", a.speed)
	}

	// Phase 1 (ping): pretend the tiny request took 200ms.
	a.ApplyEvent(Event{Kind: EvRunStarted, SessionID: s.ID, TaskID: "t1"})
	a.bench.started = time.Now().Add(-200 * time.Millisecond)
	a.ApplyEvent(Event{Kind: EvAssistantDelta, SessionID: s.ID, TaskID: "t1",
		Text: "ok", Simulated: true})
	cmds = a.ApplyEvent(Event{Kind: EvRunFinished, SessionID: s.ID, TaskID: "t1"})
	if len(cmds) != 1 || cmds[0].Kind != EffectStartRun || cmds[0].Prompt != speedPrompt {
		t.Fatalf("after ping, cmds = %+v, want the download run chained", cmds)
	}
	if a.speed.TTFTMs < 190 || a.speed.TTFTMs > 400 {
		t.Fatalf("ping = %d ms, want ~200", a.speed.TTFTMs)
	}

	// Phase 2 (download): 400 runes = 100 tokens over ~1s → ~100 tok/s over
	// the whole run (Mech does not stream, so there is no gen-only window).
	a.ApplyEvent(Event{Kind: EvRunStarted, SessionID: s.ID, TaskID: "t2"})
	a.bench.started = time.Now().Add(-1 * time.Second)
	a.ApplyEvent(Event{Kind: EvAssistantDelta, SessionID: s.ID, TaskID: "t2",
		Text: strings.Repeat("abcd", 100), Simulated: true})
	a.ApplyEvent(Event{Kind: EvRunFinished, SessionID: s.ID, TaskID: "t2"})

	r := a.speed
	if r.Running || !r.Done {
		t.Fatalf("after finish: running=%v done=%v, want stopped+done", r.Running, r.Done)
	}
	if r.TokPerSec < 85 || r.TokPerSec > 120 {
		t.Errorf("TokPerSec = %d, want ~100 (100 tokens / ~1s)", r.TokPerSec)
	}
	if r.OutTokens != 100 {
		t.Errorf("OutTokens = %d, want 100", r.OutTokens)
	}
	if !r.Simulated {
		t.Error("mock deltas must stay labelled Simulated")
	}
	last := s.Transcript[len(s.Transcript)-1]
	if !strings.Contains(last.Text, "tok/s down") {
		t.Errorf("result row = %q, want a SPEED TEST line with tok/s", last.Text)
	}
	if snap := a.Snapshot(); snap.Speed == nil || snap.Speed.TokPerSec != r.TokPerSec {
		t.Errorf("snapshot speed = %+v, want the finished reading", snap.Speed)
	}
}

func TestSpeedTestSlashAndOfflineGuard(t *testing.T) {
	a := NewApp(NewMockRuntime(), nil, "proj")
	s := a.mgr.ActiveSession()
	s.Draft = "/speedtest"
	cmds := a.Submit()
	if len(cmds) != 1 || cmds[0].Kind != EffectStartRun {
		t.Fatalf("/speedtest submit = %+v, want EffectStartRun", cmds)
	}

	off := NewApp(NewOfflineRuntime(), nil, "proj")
	if cmds := off.cmdSpeedTest(off.mgr.ActiveSession().ID); cmds != nil {
		t.Errorf("offline /speedtest = %+v, want nil (no run)", cmds)
	}
	if !strings.Contains(off.status, "/connect") {
		t.Errorf("offline status = %q, want a /connect hint", off.status)
	}
}

// The selected provider/model/effort must survive a relaunch: saved on
// selection (rememberTarget), restored at boot through PickRuntime — the
// same shape as Hermes's saved model config.
func TestRememberTargetPersistsSelection(t *testing.T) {
	dir := t.TempDir()
	old := localAppDataOverride
	localAppDataOverride = dir
	t.Cleanup(func() { localAppDataOverride = old })

	rt, err := NewLiveRuntime(map[ProviderID]string{}, Ollama, "ornith-1.0-9b", EffortHigh, nil)
	if err != nil {
		t.Fatalf("NewLiveRuntime: %v", err)
	}
	a := NewApp(rt, nil, "proj")
	a.rememberTarget()

	s := LoadSettings()
	if s.Provider != "ollama" || s.Model != "ornith-1.0-9b" || s.Effort != "high" {
		t.Fatalf("saved = %+v, want ollama/ornith-1.0-9b/high", s)
	}
	// The boot path: PickRuntime with the saved pair boots the same target.
	rt2, _ := PickRuntime(map[ProviderID]string{}, s.Provider, s.Model, nil)
	tgt := rt2.(interface{ Target() LiveTarget }).Target()
	if tgt.Preset != Ollama || tgt.Model != "ornith-1.0-9b" {
		t.Errorf("PickRuntime restored %+v, want ollama/ornith-1.0-9b", tgt)
	}

	// A mock session must never clobber the saved live selection.
	a2 := NewApp(NewMockRuntime(), nil, "proj")
	a2.rememberTarget()
	if got := LoadSettings().Provider; got != "ollama" {
		t.Errorf("mock rememberTarget clobbered provider to %q", got)
	}
}
