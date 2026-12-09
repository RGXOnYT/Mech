package mech

import (
	"strings"
	"testing"
	"time"
)

// The speed test is timed where deltas land in ApplyEvent, so the test drives
// ApplyEvent directly and backdates the bench clock to known offsets.
func TestSpeedTestMeasuresTokPerSec(t *testing.T) {
	a := NewApp(NewMockRuntime(), nil, "proj")
	s := a.mgr.ActiveSession()

	cmds := a.cmdSpeedTest(s.ID)
	if len(cmds) != 1 || cmds[0].Kind != EffectStartRun || cmds[0].Mode != ModeAsk {
		t.Fatalf("cmdSpeedTest = %+v, want one ASK EffectStartRun", cmds)
	}
	if a.speed == nil || !a.speed.Running {
		t.Fatalf("speed = %+v, want running reading", a.speed)
	}

	a.ApplyEvent(Event{Kind: EvRunStarted, SessionID: s.ID, TaskID: "t1"})
	// Pretend the run started 1.2s ago; first token lands at +200ms.
	a.bench.started = time.Now().Add(-1200 * time.Millisecond)
	a.ApplyEvent(Event{Kind: EvAssistantDelta, SessionID: s.ID, TaskID: "t1",
		Text: "abcd", Simulated: true})
	a.bench.first = a.bench.started.Add(200 * time.Millisecond)

	// 400 more runes = 100 tokens over ~1s of generation → ~100 tok/s.
	a.ApplyEvent(Event{Kind: EvAssistantDelta, SessionID: s.ID, TaskID: "t1",
		Text: strings.Repeat("abcd", 100), Simulated: true})
	a.ApplyEvent(Event{Kind: EvRunFinished, SessionID: s.ID, TaskID: "t1"})

	r := a.speed
	if r.Running || !r.Done {
		t.Fatalf("after finish: running=%v done=%v, want stopped+done", r.Running, r.Done)
	}
	if r.TokPerSec < 85 || r.TokPerSec > 120 {
		t.Errorf("TokPerSec = %d, want ~100 (101 tokens / ~1s)", r.TokPerSec)
	}
	if r.TTFTMs != 200 {
		t.Errorf("TTFTMs = %d, want 200", r.TTFTMs)
	}
	if r.OutTokens != 101 {
		t.Errorf("OutTokens = %d, want 101", r.OutTokens)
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
