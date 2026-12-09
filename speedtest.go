package mech

import (
	"fmt"
	"time"
)

// ── Speed test: Ookla, but tok/s ────────────────────────────────────────────
//
// The famous speedtest.net gauge, pointed at the currently selected model
// instead of the Wi-Fi. Two ASK-mode runs (no tools), timed where the deltas
// land in ApplyEvent:
//
//	ping     → a tiny request's round trip ("Reply with exactly: ok")
//	download → generation tok/s over the whole long run
//	upload   → prompt (prefill) tok/s over that same run
//
// Mech's wire layer does not stream — a reply arrives as one delta when it is
// complete — so a true time-to-first-token cannot be measured, and dividing
// by the first→last delta gap would spike to nonsense. The tiny ping request
// is the honest latency proxy available, and tok/s is measured over the
// run's full elapsed time, the way Ookla averages over the transfer.
//
// Measured inside ApplyEvent, not on a second Subscribe(): every runtime
// hands out the same single event channel, so a second reader would steal
// events from the host pump and blank the transcript. The app already sees
// every delta; timing them there costs nothing and steals nothing. The run
// always uses whatever runtime/target is currently selected — the same one
// the composer would talk to.

// SpeedResult is the last (or live) speed-test reading, shipped to the GUI.
type SpeedResult struct {
	Running         bool   `json:"running"`
	Done            bool   `json:"done"`
	Label           string `json:"label"`
	TokPerSec       int    `json:"tokPerSec"`
	UploadTokPerSec int    `json:"uploadTokPerSec"`
	TTFTMs          int    `json:"ttftMs"`
	OutTokens       int    `json:"outTokens"`
	InTokens        int    `json:"inTokens"`
	ElapsedMs       int    `json:"elapsedMs"`
	Simulated       bool   `json:"simulated"`
}

// pingPrompt is the tiny round-trip request. speedPrompt asks for a long,
// steady stream with no tool detours. Counting, not prose: on reasoning
// models a story prompt can burn the entire output cap thinking and emit
// nothing visible (finish_reason=length, empty content) — numbers come out
// immediately and cheaply, which is all a tok/s measurement needs.
const pingPrompt = "Reply with exactly: ok"

const speedPrompt = "Count from 1 to 1000, one number per line, nothing else. No explanations, no preamble."

type benchState struct {
	active    bool
	phase     int // 1 = ping (tiny round trip), 2 = download (long run)
	sessionID string
	taskID    string
	started   time.Time // current phase's start
	pingMs    int
	outRunes  int
	inTokens  int // phase-2 prompt tokens
	simulated bool
}

func estTokens(text string) int { return len([]rune(text)) / 4 }

// targetLabel names the currently selected target as "Provider:model".
func (a *App) targetLabel() string {
	if t, ok := a.runtime.(interface{ Target() LiveTarget }); ok {
		tgt := t.Target()
		if tgt.Model != "" {
			return tgt.Preset.Label() + ":" + tgt.Model
		}
		return tgt.Preset.Label()
	}
	return a.runtimeLabel()
}

// cmdSpeedTest starts the ping phase of a benchmark in the named session.
func (a *App) cmdSpeedTest(sessionID string) []Command {
	s := a.mgr.Session(sessionID)
	if s == nil {
		return nil
	}
	if _, offline := a.runtime.(*OfflineRuntime); offline {
		msg := "⚡ Speed test needs a connected model — pick one (/connect or the model picker), then GO again"
		a.status = msg
		s.PushEntry(TranscriptEntry{Kind: EntrySystem, Text: msg})
		return nil
	}
	if s.Status == StatusRunning || s.Status == StatusNeedsInput || s.ActiveTask != "" {
		a.status = "A run is already active — stop it before a speed test"
		return nil
	}
	// Same cooldown precheck as submit(): a run refused here would never
	// emit an event, leaving the bench (and the gauge) stuck on TESTING.
	if c, ok := a.runtime.(interface {
		Cooldown() (time.Duration, string)
	}); ok {
		if left, why := c.Cooldown(); left > 0 {
			msg := fmt.Sprintf("%s is rate limiting this key — try again in %s",
				a.CurrentProvider().Label(), waitLabel(left))
			if why != "" {
				msg += ": " + why
			}
			a.status = msg
			s.PushEntry(TranscriptEntry{Kind: EntrySystem, Text: "⚡ Speed test: " + msg})
			return nil
		}
	}
	a.bench = benchState{
		active:    true,
		phase:     1,
		sessionID: s.ID,
		started:   time.Now(),
		inTokens:  estTokens(speedPrompt),
	}
	a.speed = &SpeedResult{
		Running:  true,
		Label:    a.targetLabel(),
		InTokens: a.bench.inTokens,
	}
	s.PushEntry(TranscriptEntry{Kind: EntrySystem,
		Text: "⚡ Speed test running — measuring " + a.speed.Label + " (ping · download · upload)…"})
	return []Command{{Kind: EffectStartRun, Session: s.ID, Prompt: pingPrompt, Mode: ModeAsk}}
}

// benchEvent folds one runtime event into the live reading and returns any
// follow-up command (the phase-2 start). Called from ApplyEvent for every
// event; a no-op unless a speed test is running.
func (a *App) benchEvent(e Event) []Command {
	b := &a.bench
	if !b.active {
		return nil
	}
	switch e.Kind {
	case EvRunStarted:
		if b.taskID == "" && e.SessionID == b.sessionID {
			b.taskID = e.TaskID
			b.started = time.Now()
		}
	case EvAssistantDelta:
		if b.taskID != "" && e.TaskID != b.taskID {
			return nil
		}
		b.outRunes += len([]rune(e.Text))
		b.simulated = e.Simulated
		a.updateSpeed(time.Now())
	case EvRunFinished:
		if b.taskID != "" && e.TaskID != b.taskID {
			return nil
		}
		if b.phase == 1 {
			// Ping done: its round trip is the latency reading. Chain the
			// long download run immediately, in the same session.
			b.pingMs = int(time.Since(b.started).Milliseconds())
			if a.speed != nil {
				a.speed.TTFTMs = b.pingMs
			}
			b.phase = 2
			b.taskID = ""
			b.started = time.Now()
			b.outRunes = 0
			return []Command{{Kind: EffectStartRun, Session: b.sessionID, Prompt: speedPrompt, Mode: ModeAsk}}
		}
		a.updateSpeed(time.Now())
		if a.speed != nil {
			a.speed.Running = false
			a.speed.Done = true
		}
		b.active = false
		if s := a.mgr.Session(b.sessionID); s != nil && a.speed != nil {
			s.PushEntry(TranscriptEntry{Kind: EntrySystem, Text: speedLine(a.speed)})
		}
	case EvRunFailed:
		if b.taskID != "" && e.TaskID != b.taskID {
			return nil
		}
		b.active = false
		if a.speed != nil {
			a.speed.Running = false
		}
		if s := a.mgr.Session(b.sessionID); s != nil {
			s.PushEntry(TranscriptEntry{Kind: EntrySystem, Text: "⚡ Speed test failed: " + e.Text})
		}
	}
	return nil
}

func (a *App) updateSpeed(now time.Time) {
	r, b := a.speed, &a.bench
	if r == nil {
		return
	}
	r.OutTokens = b.outRunes / 4
	r.Simulated = b.simulated
	r.Label = a.targetLabel()
	if b.pingMs > 0 {
		r.TTFTMs = b.pingMs
	}
	r.ElapsedMs = int(now.Sub(b.started).Milliseconds())
	if b.phase < 2 {
		return // tok/s is only meaningful on the long run
	}
	if sec := now.Sub(b.started).Seconds(); sec > 0 {
		r.TokPerSec = int(float64(r.OutTokens) / sec)
		r.UploadTokPerSec = int(float64(b.inTokens) / sec)
	}
}

func speedLine(r *SpeedResult) string {
	line := fmt.Sprintf("⚡ SPEED TEST · %s — %d tok/s down · %d tok/s up · ping %d ms · %d tokens out in %.1fs",
		r.Label, r.TokPerSec, r.UploadTokPerSec, r.TTFTMs, r.OutTokens, float64(r.ElapsedMs)/1000)
	if r.Simulated {
		line += " · SIMULATED (mock)"
	}
	return line
}
