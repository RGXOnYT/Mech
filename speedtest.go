package mech

import (
	"fmt"
	"time"
)

// ── Speed test: Ookla, but tok/s ────────────────────────────────────────────
//
// The famous speedtest.net gauge, pointed at the connected model instead of
// the Wi-Fi. One ASK-mode run (no tools) with a prompt built to produce a long
// stream, timed where the deltas land:
//
//	ping     → TTFT: run start → first token
//	download → generation tok/s: first token → finish
//	upload   → prefill tok/s: prompt tokens / TTFT
//
// Measured inside ApplyEvent, not on a second Subscribe(): every runtime
// hands out the same single event channel, so a second reader would steal
// events from the host pump and blank the transcript. The app already sees
// every delta; timing them there costs nothing and steals nothing.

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

// speedPrompt asks for a long, steady stream with no tool detours.
const speedPrompt = "Write a 300-word story about a robot learning to cook. " +
	"Plain prose only, no headings, no lists, no tools."

type benchState struct {
	active    bool
	sessionID string
	taskID    string
	started   time.Time
	first     time.Time
	outRunes  int
	inTokens  int
	simulated bool
}

func estTokens(text string) int { return len([]rune(text)) / 4 }

// cmdSpeedTest starts one benchmark run in the named session.
func (a *App) cmdSpeedTest(sessionID string) []Command {
	s := a.mgr.Session(sessionID)
	if s == nil {
		return nil
	}
	if _, offline := a.runtime.(*OfflineRuntime); offline {
		a.status = "No provider connected — /connect first, then /speedtest"
		return nil
	}
	if s.Status == StatusRunning || s.Status == StatusNeedsInput || s.ActiveTask != "" {
		a.status = "A run is already active — stop it before a speed test"
		return nil
	}
	a.bench = benchState{
		active:    true,
		sessionID: s.ID,
		started:   time.Now(),
		inTokens:  estTokens(speedPrompt),
	}
	a.speed = &SpeedResult{
		Running:  true,
		Label:    a.runtimeLabel(),
		InTokens: a.bench.inTokens,
	}
	s.PushEntry(TranscriptEntry{Kind: EntrySystem,
		Text: "⚡ Speed test running — measuring " + a.speed.Label + " (ping · download · upload)…"})
	return []Command{{Kind: EffectStartRun, Session: s.ID, Prompt: speedPrompt, Mode: ModeAsk}}
}

// benchEvent folds one runtime event into the live reading. Called from
// ApplyEvent for every event; a no-op unless a speed test is running.
func (a *App) benchEvent(e Event) {
	b := &a.bench
	if !b.active {
		return
	}
	switch e.Kind {
	case EvRunStarted:
		if b.taskID == "" && e.SessionID == b.sessionID {
			b.taskID = e.TaskID
			b.started = time.Now()
		}
	case EvAssistantDelta:
		if b.taskID != "" && e.TaskID != b.taskID {
			return
		}
		now := time.Now()
		if b.first.IsZero() {
			b.first = now
		}
		b.outRunes += len([]rune(e.Text))
		b.simulated = e.Simulated
		a.updateSpeed(now)
	case EvRunFinished:
		if b.taskID != "" && e.TaskID != b.taskID {
			return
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
			return
		}
		b.active = false
		if a.speed != nil {
			a.speed.Running = false
		}
		if s := a.mgr.Session(b.sessionID); s != nil {
			s.PushEntry(TranscriptEntry{Kind: EntrySystem, Text: "⚡ Speed test failed: " + e.Text})
		}
	}
}

func (a *App) updateSpeed(now time.Time) {
	r, b := a.speed, &a.bench
	if r == nil {
		return
	}
	out := b.outRunes / 4
	r.OutTokens = out
	r.Simulated = b.simulated
	r.Label = a.runtimeLabel()
	r.ElapsedMs = int(now.Sub(b.started).Milliseconds())
	genStart := b.first
	if genStart.IsZero() {
		genStart = b.started
	}
	if !b.first.IsZero() {
		r.TTFTMs = int(b.first.Sub(b.started).Milliseconds())
	}
	// ponytail: generation tok/s from the first token. A provider that
	// delivers one chunk spikes this; switch the denominator to the total
	// elapsed time if that ever matters more than the classic number.
	if genSec := now.Sub(genStart).Seconds(); genSec > 0 {
		r.TokPerSec = int(float64(out) / genSec)
	}
	if r.TTFTMs > 0 {
		r.UploadTokPerSec = int(float64(b.inTokens) / (float64(r.TTFTMs) / 1000))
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
