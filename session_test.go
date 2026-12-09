package mech

import (
	"testing"
	"time"
)

func TestNewSessionManagerHasWelcomeTab(t *testing.T) {
	m := NewSessionManager("/repo")
	if len(m.Tabs) != 1 {
		t.Fatalf("tabs = %d, want 1", len(m.Tabs))
	}
	a := m.ActiveSession()
	if a == nil || a.ID != m.Active {
		t.Fatalf("active %q not focused", m.Active)
	}
	if a.Title != "Welcome" || a.Workspace != "/repo" {
		t.Errorf("welcome tab = %q %q", a.Title, a.Workspace)
	}
	if len(a.Transcript) != 1 || a.Transcript[0].Kind != EntrySystem {
		t.Errorf("want one system welcome entry, got %+v", a.Transcript)
	}
	if a.Transcript[0].ID == "" || a.Transcript[0].CreatedAt.IsZero() {
		t.Error("welcome entry not stamped")
	}
}

func TestCreateFocusesNewTab(t *testing.T) {
	m := NewSessionManager("/repo")
	first := m.Active
	id := m.Create("refactor", "/other")
	if len(m.Tabs) != 2 {
		t.Fatalf("tabs = %d, want 2", len(m.Tabs))
	}
	if m.Active != id {
		t.Fatalf("active = %q, want new tab %q", m.Active, id)
	}
	s := m.Session(id)
	if s == nil || s.Title != "refactor" || s.Workspace != "/other" {
		t.Fatalf("new tab = %+v", s)
	}
	if m.Session(first) == nil {
		t.Error("welcome tab disappeared")
	}
	if m.Session("nope") != nil || m.ActiveSession() == nil {
		t.Error("unknown id should yield nil")
	}
}

func TestCloseRefusesLastTab(t *testing.T) {
	m := NewSessionManager("/repo")
	if err := m.Close(m.Active); err == nil {
		t.Fatal("closed the last tab")
	} else {
		t.Logf("last tab: %v", err)
	}
	if len(m.Tabs) != 1 {
		t.Fatalf("tabs = %d, want 1", len(m.Tabs))
	}
}

func TestCloseRefusesUnsentDraft(t *testing.T) {
	m := NewSessionManager("/repo")
	id := m.Create("drafting", "/repo")
	s := m.Session(id)
	s.Draft = "  half a thought "
	if !s.HasDraft() {
		t.Fatal("HasDraft false with text")
	}
	err := m.Close(id)
	if err == nil {
		t.Fatal("closed a tab with unsent draft")
	}
	t.Logf("draft: %v", err)
	if len(m.Tabs) != 2 || m.Session(id) == nil {
		t.Fatal("tab with draft was removed anyway")
	}
	s.Draft = "   "
	if s.HasDraft() {
		t.Error("whitespace-only draft counts as text")
	}
}

func TestCloseRefusesPendingApprovals(t *testing.T) {
	m := NewSessionManager("/repo")
	id := m.Create("running", "/repo")
	m.Session(id).PendingApprovals = []PendingApproval{{CallID: "c1", Tool: "write_file", Reason: "writes src/a.go"}}
	err := m.Close(id)
	if err == nil {
		t.Fatal("closed a tab with a pending approval")
	}
	t.Logf("approval: %v", err)
	if m.Session(id) == nil {
		t.Fatal("tab with pending approval was removed anyway")
	}
}

func TestCloseRemovesTabAndRefocuses(t *testing.T) {
	m := NewSessionManager("/repo")
	a, b, c := m.Create("a", "/repo"), m.Create("b", "/repo"), m.Create("c", "/repo")

	if err := m.Close(b); err != nil { // b is active
		t.Fatalf("close: %v", err)
	}
	if len(m.Tabs) != 3 || m.Session(b) != nil {
		t.Fatalf("tabs = %d", len(m.Tabs))
	}
	if m.Active != c {
		t.Errorf("active = %q, want successor %q", m.Active, c)
	}

	if err := m.Close(c); err != nil { // last slot: focus moves back
		t.Fatalf("close: %v", err)
	}
	if m.Active != a {
		t.Errorf("active = %q, want %q", m.Active, a)
	}
	if err := m.Close("ghost"); err == nil {
		t.Error("closing unknown id should fail")
	}
}

func TestTabCyclingWraps(t *testing.T) {
	m := NewSessionManager("/repo")
	first := m.Active
	a, b := m.Create("a", "/repo"), m.Create("b", "/repo")
	ids := []string{first, a, b}

	for i := 0; i < len(ids); i++ {
		m.Active = ids[0]
		m.NextTab()
		if m.Active != ids[1] {
			t.Fatalf("next #%d = %q, want %q", i, m.Active, ids[1])
		}
		m.NextTab()
		if m.Active != ids[2] {
			t.Fatalf("next #%d = %q, want %q", i, m.Active, ids[2])
		}
		m.NextTab()
		if m.Active != ids[0] {
			t.Fatalf("next wrap #%d = %q, want %q", i, m.Active, ids[0])
		}
		m.PrevTab()
		if m.Active != ids[2] {
			t.Fatalf("prev wrap #%d = %q, want %q", i, m.Active, ids[2])
		}
	}

	one := NewSessionManager("/repo")
	one.NextTab()
	one.PrevTab()
	if one.Active != one.Tabs[0].ID {
		t.Errorf("cycling one tab moved focus to %q", one.Active)
	}
}

func TestHistoryExcludesToolAndSystemRows(t *testing.T) {
	m := NewSessionManager("/repo")
	id := m.Active
	s := m.Session(id)
	s.PushEntry(TranscriptEntry{Kind: EntryUser, Text: "first prompt"})
	s.PushEntry(TranscriptEntry{Kind: EntryAssistant, Text: "first answer", Simulated: true})
	s.PushEntry(TranscriptEntry{Kind: EntryTool, Text: "write_file src/a.go", Tool: "write_file", Success: true})
	s.PushEntry(TranscriptEntry{Kind: EntrySystem, Text: "run started (SIMULATED)"})
	s.PushEntry(TranscriptEntry{Kind: EntryUser, Text: "second prompt"})
	s.PushEntry(TranscriptEntry{Kind: EntryAssistant, Text: "second answer"})
	s.PushEntry(TranscriptEntry{Kind: EntryUser, Text: "unanswered"})
	s.PushEntry(TranscriptEntry{Kind: EntryUser, Text: "   "}) // blank rows skipped

	want := []Turn{
		{User: "first prompt", Assistant: "first answer"},
		{User: "second prompt", Assistant: "second answer"},
		{User: "unanswered"},
	}
	got := m.History(id)
	if len(got) != len(want) {
		t.Fatalf("history = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i].User != want[i].User || got[i].Assistant != want[i].Assistant ||
			len(got[i].Images) != len(want[i].Images) {
			t.Errorf("turn %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if m.History("ghost") != nil {
		t.Error("unknown id should have no history")
	}
}

func TestHistoryCapsAtMaxTurns(t *testing.T) {
	m := NewSessionManager("/repo")
	s := m.ActiveSession()
	for i := range MAX_HISTORY_TURNS + 5 {
		s.PushEntry(TranscriptEntry{Kind: EntryUser, Text: string(rune('a'+i)) + " prompt"})
		s.PushEntry(TranscriptEntry{Kind: EntryAssistant, Text: string(rune('a'+i)) + " answer"})
	}
	h := m.History(s.ID)
	if len(h) != MAX_HISTORY_TURNS {
		t.Fatalf("history len = %d, want %d", len(h), MAX_HISTORY_TURNS)
	}
	if h[0].User != "f prompt" || h[len(h)-1].Assistant != "q answer" {
		t.Errorf("history window wrong: %q .. %q", h[0].User, h[len(h)-1].Assistant)
	}
}

func TestPushEntryStampsOnlyWhenMissing(t *testing.T) {
	s := &Session{ID: NewID()}
	e := TranscriptEntry{Kind: EntryAssistant, Text: "hi"}
	s.PushEntry(e)
	got := s.Transcript[0]
	if got.ID == "" || got.CreatedAt.IsZero() {
		t.Fatalf("entry not stamped: %+v", got)
	}

	when := got.CreatedAt.Add(-time.Hour)
	s.PushEntry(TranscriptEntry{Kind: EntryUser, ID: "fixed", CreatedAt: when, Text: "yo"})
	if s.Transcript[1].ID != "fixed" || !s.Transcript[1].CreatedAt.Equal(when) {
		t.Errorf("caller values overwritten: %+v", s.Transcript[1])
	}
}

func TestNewIDIsUnique(t *testing.T) {
	seen := map[string]bool{}
	for range 100 {
		id := NewID()
		if id == "" || seen[id] {
			t.Fatalf("bad or duplicate id %q", id)
		}
		seen[id] = true
	}
}
