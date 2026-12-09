package mech

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
)

func TestPumpReceivesFirstEventAfterConnecting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		offline := NewOfflineRuntime()
		a := NewApp(offline, nil, "proj")
		s := a.Manager().ActiveSession()
		h := NewHost(a, offline)
		done := make(chan struct{})
		defer close(done)
		go h.Pump(done)
		synctest.Wait() // already listening to the silent offline runtime

		next := NewMockRuntime()
		h.Do(func() { a.SetRuntime(next) })
		h.Run(Command{Kind: EffectShutdown})
		next.send(Event{Kind: EvRunStarted, SessionID: s.ID, TaskID: "first-run"})
		synctest.Wait()
		if s.ActiveTask != "first-run" {
			t.Fatal("the window missed the new runtime's first event")
		}
	})
}

// Finishing a run used to spawn the save in a goroutine while the window
// polled the same transcript. That race could kill the process right after a
// message was sent. The save must be done before ApplyEvent returns.
func TestRunFinishedSavesSessionsBeforeReturning(t *testing.T) {
	useTempStore(t)
	dir := t.TempDir()
	t.Setenv("LOCALAPPDATA", dir)

	a := NewApp(NewMockRuntime(), nil, "proj")
	s := a.Manager().ActiveSession()
	s.PushEntry(TranscriptEntry{Kind: EntryUser, Text: "keep this message"})

	a.ApplyEvent(Event{Kind: EvRunFinished, SessionID: s.ID, TaskID: "task-1"})

	path := filepath.Join(dir, "mech", "sessions.json")
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("sessions were not saved before ApplyEvent returned: %v", err)
	}
	if !strings.Contains(string(body), "keep this message") {
		t.Fatalf("saved sessions do not contain the transcript: %s", body)
	}
}
