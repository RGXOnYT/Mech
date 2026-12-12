package mech

import (
	"strings"
	"testing"
)

// Quitting is a close. The draft the close guard protects has to survive it
// too, along with the per-session settings that shape the next prompt.
func TestResumeRestoresTheDraftAndSessionSettings(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())

	a := NewApp(NewFakeRuntime(), nil, "proj")
	s := a.Manager().ActiveSession()
	s.PushEntry(TranscriptEntry{Kind: EntryUser, Text: "keep me"})
	s.Draft = "half a thought"
	s.Style = "terse"
	s.Rules = "use tabs"
	s.Autonomy = "high"
	s.Budget = 4321
	if err := SaveSessions(a.Manager()); err != nil {
		t.Fatal(err)
	}

	list := SavedSessionList()
	if len(list) != 1 {
		t.Fatalf("saved list = %d, want 1", len(list))
	}
	if !list[0].Draft {
		t.Error("the saved summary does not mention the draft")
	}

	b := NewApp(NewFakeRuntime(), nil, "proj")
	b.Resume(1)
	got := b.Manager().ActiveSession()
	if got.Draft != "half a thought" {
		t.Errorf("draft = %q, want the unsent text back", got.Draft)
	}
	if got.Style != "terse" || got.Rules != "use tabs" || got.Autonomy != "high" || got.Budget != 4321 {
		t.Errorf("resumed settings = %q/%q/%q/%d", got.Style, got.Rules, got.Autonomy, got.Budget)
	}

	// The window's switcher resumes by stable id, not by a list position that
	// may have shifted when another conversation was saved.
	c := NewApp(NewFakeRuntime(), nil, "proj")
	c.ResumeSaved(list[0].ID)
	if got := c.Manager().ActiveSession(); got.Draft != "half a thought" {
		t.Errorf("resume by id draft = %q, want the unsent text back", got.Draft)
	}
	c.ResumeSaved("no-such-id")
	if !strings.Contains(c.Status(), "gone") {
		t.Errorf("status after a stale id = %q, want it to say the conversation is gone", c.Status())
	}
}

// A tab where the operator typed but never ran anything is still worth
// keeping: losing it on quit contradicts the close guard's promise.
func TestDraftOnlySessionIsSaved(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())

	m := NewSessionManager("proj")
	m.Tabs[0].Transcript = nil
	m.Tabs[0].Draft = "unfinished"
	if err := SaveSessions(m); err != nil {
		t.Fatal(err)
	}

	list := SavedSessionList()
	if len(list) != 1 {
		t.Fatalf("saved list = %d, want the draft-only session", len(list))
	}
	if !list[0].Draft || list[0].Count != 0 {
		t.Errorf("summary = %+v, want a draft with no transcript", list[0])
	}
}
