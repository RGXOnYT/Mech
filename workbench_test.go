package mech

import (
	"os"
	"path/filepath"
	"testing"
)

// Quitting is not the only way a window ends. The workbench file records the
// open tab order and focus after every tab change, so a crash reopens the same
// conversations instead of a blank Welcome tab.
func TestWorkbenchRestoresOpenTabsInOrder(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())

	a := NewApp(NewFakeRuntime(), nil, "proj")
	first := a.Manager().ActiveSession()
	first.Title = "first"
	first.PushEntry(TranscriptEntry{Kind: EntryUser, Text: "keep this"})
	first.Draft = "half typed"

	a.NewSession()
	second := a.Manager().ActiveSession()
	second.Title = "second"
	second.PushEntry(TranscriptEntry{Kind: EntryUser, Text: "and this"})

	// Focus the first tab last, so the workbench's active tab is not merely
	// the most recently created one.
	a.SelectSession(first.ID)
	if err := SaveSessions(a.Manager()); err != nil {
		t.Fatal(err)
	}
	if err := SaveWorkbench(a.Manager()); err != nil {
		t.Fatal(err)
	}

	b := NewApp(NewFakeRuntime(), nil, "proj")
	if got := b.RestoreWorkbench(); got != 2 {
		t.Fatalf("restored %d tabs, want 2", got)
	}
	m := b.Manager()
	if len(m.Tabs) != 2 {
		t.Fatalf("tabs = %d, want 2 (the Welcome tab must be gone)", len(m.Tabs))
	}
	if m.Tabs[0].ID != first.ID || m.Tabs[1].ID != second.ID {
		t.Errorf("tab order = %q, %q; want %q, %q", m.Tabs[0].ID, m.Tabs[1].ID, first.ID, second.ID)
	}
	if m.Active != first.ID {
		t.Errorf("active = %q, want the last focused tab %q", m.Active, first.ID)
	}
	got := m.Session(first.ID)
	if got == nil || got.Title != "first" || got.Draft != "half typed" {
		t.Fatalf("first tab = %+v", got)
	}
	if len(got.Transcript) == 0 || got.Transcript[len(got.Transcript)-1].Text != "keep this" {
		t.Errorf("transcript = %+v", got.Transcript)
	}
}

// A fresh or renamed tab with no transcript must still come back: the
// workbench stores open tabs themselves, not just pointers into sessions.json.
func TestWorkbenchRestoresEmptyAndRenamedTabs(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())

	a := NewApp(NewFakeRuntime(), nil, "proj")
	a.NewSession()
	second := a.Manager().ActiveSession()
	a.RenameSession(second.ID, "Investigate audio")
	second.Draft = "untyped note"
	a.NewSession()
	third := a.Manager().ActiveSession()
	third.Title = "Blank tab"
	a.SelectSession(second.ID)
	if err := SaveWorkbench(a.Manager()); err != nil {
		t.Fatal(err)
	}

	b := NewApp(NewFakeRuntime(), nil, "proj")
	if got := b.RestoreWorkbench(); got != 3 {
		t.Fatalf("restored %d tabs, want 3", got)
	}
	m := b.Manager()
	if len(m.Tabs) != 3 || m.Active != second.ID {
		t.Fatalf("tabs = %+v, active = %q", m.Tabs, m.Active)
	}
	got := m.Session(second.ID)
	if got == nil || got.Title != "Investigate audio" || got.Draft != "untyped note" {
		t.Fatalf("empty draft tab lost: %+v", got)
	}
	if m.Session(third.ID) == nil || m.Session(third.ID).Title != "Blank tab" {
		t.Fatalf("blank renamed tab lost: %+v", m.Session(third.ID))
	}
}

func TestWorkbenchIgnoresUnknownIDs(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LOCALAPPDATA", dir)
	path := filepath.Join(dir, "mech", "workbench.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"open":["missing"],"active":"missing"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	a := NewApp(NewFakeRuntime(), nil, "proj")
	if got := a.RestoreWorkbench(); got != 0 {
		t.Fatalf("restored %d tabs from a stale workbench", got)
	}
	m := a.Manager()
	if len(m.Tabs) != 1 || m.Tabs[0].Title != "Welcome" {
		t.Errorf("a stale workbench replaced the Welcome tab: %+v", m.Tabs)
	}
}

// Resuming a saved conversation keeps its id, so the open tab updates the
// same saved row instead of creating a duplicate on the next save.
func TestResumeKeepsTheSavedID(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())

	a := NewApp(NewFakeRuntime(), nil, "proj")
	a.Manager().ActiveSession().PushEntry(TranscriptEntry{Kind: EntryUser, Text: "saved"})
	if err := SaveSessions(a.Manager()); err != nil {
		t.Fatal(err)
	}
	list := SavedSessionList()
	if len(list) != 1 {
		t.Fatalf("saved list = %d", len(list))
	}

	b := NewApp(NewFakeRuntime(), nil, "proj")
	b.ResumeSaved(list[0].ID)
	if got := b.Manager().Active; got != list[0].ID {
		t.Errorf("resumed id = %q, want %q", got, list[0].ID)
	}
}
