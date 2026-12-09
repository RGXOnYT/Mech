package mech

import (
	"strings"
	"testing"
)

// The goal the operator set must reach the model. It used to live only in the
// chrome: the model was asked a question with no idea what it was for.
func TestSubmitSendsTheSessionGoalToTheModel(t *testing.T) {
	a := NewApp(NewMockRuntime(), nil, "proj")
	s := a.Manager().ActiveSession()
	s.Goal = "ship the exporter"
	a.SetDraft("start")

	cmds := a.Submit()
	if len(cmds) != 1 || cmds[0].Kind != EffectStartRun {
		t.Fatalf("cmds = %+v, want one run", cmds)
	}
	if !strings.Contains(cmds[0].Prompt, "ship the exporter") {
		t.Errorf("prompt = %q, want the goal in it", cmds[0].Prompt)
	}
	if !strings.Contains(cmds[0].Prompt, "start") {
		t.Errorf("prompt = %q, want the prompt itself", cmds[0].Prompt)
	}
	// The transcript still shows what was typed, without the goal prefix.
	for _, e := range s.Transcript {
		if e.Kind == EntryUser && e.Text != "start" {
			t.Errorf("user row = %q, want the prompt as typed", e.Text)
		}
	}
}

// A tab that has never been used takes its name from the first prompt, so a
// workspace full of "New session" tabs is still readable.
func TestSubmitTitlesTheFirstPrompt(t *testing.T) {
	a := NewApp(NewMockRuntime(), nil, "proj")
	s := a.Manager().ActiveSession()
	a.SetDraft("rename the exporter to ships.go")

	_ = a.Submit()
	if s.Title == "Welcome" || s.Title == "New session" {
		t.Fatalf("title = %q, want it named after the prompt", s.Title)
	}
	if !strings.Contains(s.Title, "rename the exporter") {
		t.Errorf("title = %q, want it taken from the prompt", s.Title)
	}

	// A second prompt must not rename the tab again.
	s.Title = "my work"
	a.SetDraft("something else")
	_ = a.Submit()
	if s.Title != "my work" {
		t.Errorf("title = %q, want it left alone", s.Title)
	}
}

// Closing a running tab must stop the run: the provider would keep billing
// for work nobody can see any more.
func TestClosingARunningTabCancelsTheRun(t *testing.T) {
	a := NewApp(NewMockRuntime(), nil, "proj")
	a.NewSession()
	s := a.Manager().ActiveSession()
	s.ActiveTask = "task-1"

	cmds := a.closeTab()
	if len(cmds) != 1 || cmds[0].Kind != EffectCancelRun {
		t.Fatalf("cmds = %+v, want a cancel for the running task", cmds)
	}
	if cmds[0].TaskID != "task-1" || cmds[0].Session != s.ID {
		t.Errorf("cancel = %+v, want it aimed at the closed session's task", cmds[0])
	}
	if a.Manager().Session(s.ID) != nil {
		t.Error("the tab should be closed")
	}
}

// A tab with a pending approval is not closed and its run is not stopped: the
// operator still has to answer the gate.
func TestClosingATabWithAPendingApprovalKeepsIt(t *testing.T) {
	a := NewApp(NewMockRuntime(), nil, "proj")
	a.NewSession()
	s := a.Manager().ActiveSession()
	s.ActiveTask = "task-1"
	s.PendingApprovals = []PendingApproval{{CallID: "c1", Tool: "write_file", Reason: "write a.go"}}

	cmds := a.closeTab()
	if len(cmds) != 0 {
		t.Fatalf("cmds = %+v, want none while a call waits", cmds)
	}
	if a.Manager().Session(s.ID) == nil {
		t.Error("the tab should still be there")
	}
}

// The match count belongs to the transcript: clearing the transcript clears
// the count too.
func TestClearRefreshesTheSearchCount(t *testing.T) {
	a := NewApp(NewMockRuntime(), nil, "proj")
	s := a.Manager().ActiveSession()
	s.PushEntry(TranscriptEntry{Kind: EntryAssistant, Text: "find the needle"})
	a.SetSearch("needle")
	if a.SearchTotal() != 1 {
		t.Fatalf("search total = %d, want 1", a.SearchTotal())
	}

	a.RunSlash("/clear")
	if a.SearchTotal() != 0 {
		t.Errorf("search total = %d, want 0 after the transcript was cleared", a.SearchTotal())
	}
}

// A tab holding unsent text must not vanish on a stray close: the first
// request keeps the text, the second one throws it away on purpose.
func TestClosingASessionWithADraftAsksTwice(t *testing.T) {
	a := NewApp(NewMockRuntime(), nil, "proj")
	a.NewSession()
	s := a.Manager().ActiveSession()
	s.Draft = "half a thought"

	if cmds := a.CloseSession("", false); len(cmds) != 0 {
		t.Fatalf("cmds = %+v, want none while the draft is unsent", cmds)
	}
	if a.Manager().Session(s.ID) == nil {
		t.Fatal("the tab was closed with unsent text")
	}
	if !strings.Contains(a.Status(), "unsent text") {
		t.Errorf("status = %q, want it to explain the refusal", a.Status())
	}
	if s.Draft != "half a thought" {
		t.Errorf("draft = %q, it must survive the first request", s.Draft)
	}

	// Asking again closes it for real.
	a.CloseSession("", false)
	if a.Manager().Session(s.ID) != nil {
		t.Error("the second request should have closed the tab")
	}
}

func TestCloseConfirmationBelongsToOneTab(t *testing.T) {
	a := NewApp(NewMockRuntime(), nil, "proj")
	first := a.Manager().ActiveSession()
	a.SetDraft("first draft")
	a.NewSession()
	second := a.Manager().ActiveSession()
	a.SetDraft("second draft")
	a.CloseSession(first.ID, false) // tab menu, without changing focus
	a.RunSlash("/close")
	if a.Manager().Session(second.ID) == nil || second.Draft != "second draft" {
		t.Fatal("confirming a different tab's close discarded this draft")
	}
}

func TestRefusedSlashCloseKeepsDraft(t *testing.T) {
	a := NewApp(NewMockRuntime(), nil, "proj")
	a.SetDraft("keep this draft")
	a.RunSlash("/close")
	a.RunSlash("/close") // the last tab cannot close, even after confirmation
	if got := a.Manager().ActiveSession().Draft; got != "keep this draft" {
		t.Fatalf("draft after refused /close = %q", got)
	}
}

// Typing after a refused close means the operator changed their mind.
func TestTypingAfterARefusedCloseDisarmsIt(t *testing.T) {
	a := NewApp(NewMockRuntime(), nil, "proj")
	a.NewSession()
	s := a.Manager().ActiveSession()
	s.Draft = "half a thought"

	a.CloseSession("", false)
	a.SetDraft("something else")
	a.CloseSession("", false)
	if a.Manager().Session(s.ID) == nil {
		t.Error("new text should have disarmed the close")
	}
}

// The window renders one transcript at a time, so the snapshot carries one.
// Shipping every session's rows made each poll heavy enough to make the app
// feel laggy, and the tab switch with it.
func TestSnapshotCarriesOnlyTheActiveTranscript(t *testing.T) {
	a := NewApp(NewMockRuntime(), nil, "proj")
	a.NewSession()
	second := a.Manager().ActiveSession().ID
	first := a.Manager().ActiveSession()
	first.PushEntry(TranscriptEntry{Kind: EntryAssistant, Text: "the first session's answer"})
	a.Manager().Session(second).PushEntry(TranscriptEntry{Kind: EntryAssistant, Text: "the second session's answer"})

	snap := a.Snapshot()
	for _, s := range snap.Sessions {
		if s.ID == snap.Active {
			if len(s.Entries) == 0 {
				t.Error("the active session must carry its transcript")
			}
			continue
		}
		if len(s.Entries) != 0 {
			t.Errorf("session %q carried %d entries, want none", s.Title, len(s.Entries))
		}
	}
}

// A tab can be renamed, and the name is what the tab strip shows.
func TestRenameSession(t *testing.T) {
	a := NewApp(NewMockRuntime(), nil, "proj")
	s := a.Manager().ActiveSession()
	a.RenameSession(s.ID, "  the exporter  ")
	if s.Title != "the exporter" {
		t.Errorf("title = %q, want it trimmed", s.Title)
	}
	a.RenameSession(s.ID, "   ")
	if s.Title != "the exporter" {
		t.Errorf("title = %q, an empty name must be ignored", s.Title)
	}
	a.RenameSession("nope", "x")
}

// A tool's output is kept in the transcript, but not the whole file: the
// window only needs enough to recognise it, and the poll carries this text
// four times a second.
func TestToolOutputIsClippedInTheTranscript(t *testing.T) {
	a := NewApp(NewMockRuntime(), nil, "proj")
	s := a.Manager().ActiveSession()
	huge := strings.Repeat("x", MaxTranscriptToolText*3)
	a.ApplyEvent(Event{Kind: EvToolOutput, SessionID: s.ID, Tool: "read_file", Text: huge})

	last := s.Transcript[len(s.Transcript)-1]
	if len([]rune(last.Text)) > MaxTranscriptToolText+80 {
		t.Errorf("the transcript kept %d runes, want it clipped", len([]rune(last.Text)))
	}
	if !strings.Contains(last.Text, "truncated") {
		t.Errorf("the clipped text must say so: %q", last.Text[:60])
	}
}

// The model gets the whole tool output even though the transcript does not.
func TestClippedToolOutputKeepsTheModelInformed(t *testing.T) {
	if got := clipTranscriptText("short"); got != "short" {
		t.Errorf("short text was changed: %q", got)
	}
	long := strings.Repeat("y", MaxTranscriptToolText+10)
	got := clipTranscriptText(long)
	if !strings.HasPrefix(got, strings.Repeat("y", 20)) {
		t.Error("the beginning of the text must survive")
	}
}

// /tools says what the model may call, so the operator does not have to
// guess from a transcript.
func TestToolsCommandListsTheTools(t *testing.T) {
	a := NewApp(NewMockRuntime(), nil, "proj")
	a.RunSlash("/tools")

	s := a.Manager().ActiveSession()
	if len(s.Transcript) == 0 {
		t.Fatal("the command said nothing")
	}
	var said string
	for _, e := range s.Transcript {
		said += e.Text + "\n"
		// A system row with an embedded newline would break the terminal's
		// row arithmetic.
		if strings.Contains(e.Text, "\n") {
			t.Errorf("a system row carries a newline: %q", e.Text)
		}
	}
	for _, name := range AllowedTools {
		if !strings.Contains(said, name) {
			t.Errorf("the tool list is missing %q: %q", name, said)
		}
	}
}
