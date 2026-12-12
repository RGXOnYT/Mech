package mech

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The commands are the keyboard path into everything the window can do. Each
// one has to actually do the thing its name says.

func TestRenameCommand(t *testing.T) {
	a := NewApp(NewFakeRuntime(), nil, "proj")
	a.RunSlash("/rename the exporter")
	if got := a.Manager().ActiveSession().Title; got != "the exporter" {
		t.Errorf("title = %q, want it renamed", got)
	}
	a.RunSlash("/rename")
	if !strings.Contains(lastSystemText(a), "the exporter") {
		t.Error("/rename with no name should show the current name")
	}
}

// A fork is a branch: the same history, its own tab.
func TestForkCommand(t *testing.T) {
	a := NewApp(NewFakeRuntime(), nil, "proj")
	s := a.Manager().ActiveSession()
	s.Goal = "ship it"
	s.PushEntry(TranscriptEntry{Kind: EntryUser, Text: "first question"})

	a.RunSlash("/fork")
	if len(a.Manager().Tabs) != 2 {
		t.Fatalf("tabs = %d, want the fork", len(a.Manager().Tabs))
	}
	fork := a.Manager().ActiveSession()
	if fork.ID == s.ID {
		t.Fatal("the fork must be its own session")
	}
	if len(fork.Transcript) < 1 {
		t.Errorf("the fork has %d rows, want the history", len(fork.Transcript))
	}
	found := false
	for _, e := range fork.Transcript {
		if e.Text == "first question" {
			found = true
		}
	}
	if !found {
		t.Error("the fork did not carry the conversation")
	}
	if fork.Goal != "ship it" {
		t.Errorf("the fork's goal = %q", fork.Goal)
	}
}

// The export writes the conversation out, in the format asked for.
func TestExportCommand(t *testing.T) {
	ws := testWS(t)
	a := NewApp(NewFakeRuntime(), ws, "proj")
	a.Manager().ActiveSession().PushEntry(TranscriptEntry{Kind: EntryUser, Text: "a question"})

	a.RunSlash("/export md")
	files := findFiles(t, ws.Root(), ".md")
	if len(files) == 0 {
		t.Fatal("the export wrote nothing")
	}
	body, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "a question") {
		t.Errorf("the export is missing the conversation: %q", string(body))
	}
}

// The status line says what the session is doing.
func TestStatusCommand(t *testing.T) {
	a := NewApp(NewFakeRuntime(), nil, "proj")
	s := a.Manager().ActiveSession()
	s.Goal = "ship it"
	a.RunSlash("/status")
	text := lastSystemText(a)
	for _, want := range []string{"provider", "model", "approvals", "ship it"} {
		if !strings.Contains(text, want) {
			t.Errorf("the status is missing %q: %q", want, text)
		}
	}
}

// A pinned row is marked as such in the snapshot.
func TestPinCommand(t *testing.T) {
	a := NewApp(NewFakeRuntime(), nil, "proj")
	s := a.Manager().ActiveSession()
	s.PushEntry(TranscriptEntry{Kind: EntryAssistant, Text: "an answer"})

	a.RunSlash("/pin 1")
	snap := a.Snapshot()
	if len(snap.Sessions[0].Entries) == 0 || !snap.Sessions[0].Entries[0].Pinned {
		t.Error("the row was not marked as pinned")
	}
	a.RunSlash("/pin 1")
	snap = a.Snapshot()
	if snap.Sessions[0].Entries[0].Pinned {
		t.Error("pinning again should unpin")
	}
}

// The replay shows what the last run did, without doing it again.
func TestReplayCommand(t *testing.T) {
	a := NewApp(NewFakeRuntime(), nil, "proj")
	s := a.Manager().ActiveSession()
	s.Record = []ToolRecord{{Tool: "read_file", Summary: "read a.txt", Success: true}}

	a.RunSlash("/replay")
	text := lastSystemText(a)
	if !strings.Contains(text, "read_file") || !strings.Contains(text, "read a.txt") {
		t.Errorf("the replay is missing the call: %q", text)
	}
	if !strings.Contains(text, "nothing was executed again") {
		t.Errorf("the replay must say it ran nothing: %q", text)
	}
}

// The display preferences are the operator's, and the window reads them.
func TestDisplayPreferences(t *testing.T) {
	a := NewApp(NewFakeRuntime(), nil, "proj")
	a.RunSlash("/theme light")
	if a.Snapshot().Prefs.Theme != "light" {
		t.Errorf("theme = %q, want light", a.Snapshot().Prefs.Theme)
	}
	a.RunSlash("/theme nonsense")
	if a.Snapshot().Prefs.Theme != "light" {
		t.Error("an unknown theme must not change the theme")
	}
	a.RunSlash("/compact")
	if !a.Snapshot().Prefs.Compact {
		t.Error("compact mode did not turn on")
	}
	a.RunSlash("/font 16")
	if a.Snapshot().Prefs.FontSize != 16 {
		t.Errorf("font = %d, want 16", a.Snapshot().Prefs.FontSize)
	}
	a.RunSlash("/font 99")
	if a.Snapshot().Prefs.FontSize != 16 {
		t.Error("a silly font size must be refused")
	}
	a.RunSlash("/layout focus")
	if a.Snapshot().Prefs.Layout != "focus" {
		t.Errorf("layout = %q, want focus", a.Snapshot().Prefs.Layout)
	}
}

// The style, the rules and the autonomy ride along with the prompt.
func TestSessionInstructionsRideWithThePrompt(t *testing.T) {
	a := NewApp(NewFakeRuntime(), nil, "proj")
	s := a.Manager().ActiveSession()
	s.Style = "use tabs"
	s.Rules = "never touch the vendor folder"
	s.Autonomy = "high"

	a.SetDraft("go")
	cmds := a.Submit()
	if len(cmds) != 1 {
		t.Fatalf("cmds = %+v", cmds)
	}
	prompt := cmds[0].Prompt
	for _, want := range []string{"use tabs", "never touch the vendor folder", "Autonomy: high", "go"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the prompt is missing %q: %q", want, prompt)
		}
	}
}

// A budget stops the session before the request, not after.
func TestBudgetStopsTheSession(t *testing.T) {
	a := NewApp(NewFakeRuntime(), nil, "proj")
	s := a.Manager().ActiveSession()
	a.RunSlash("/budget 10")
	s.Spent = 10
	a.SetDraft("go")
	if cmds := a.Submit(); len(cmds) != 0 {
		t.Fatalf("cmds = %+v, want the budget to stop the run", cmds)
	}
	if !strings.Contains(a.Status(), "budget") {
		t.Errorf("status = %q, want it to explain the budget", a.Status())
	}
}

// The notes live in the project, not in the conversation.
func TestNotesCommand(t *testing.T) {
	ws := testWS(t)
	a := NewApp(NewFakeRuntime(), ws, "proj")
	a.RunSlash("/notes add the exporter needs a rewrite")
	body, err := os.ReadFile(filepath.Join(ws.Root(), ".mech", "notes.md"))
	if err != nil {
		t.Fatalf("the note was not written: %v", err)
	}
	if !strings.Contains(string(body), "exporter needs a rewrite") {
		t.Errorf("the note is wrong: %q", string(body))
	}
	a.RunSlash("/notes")
	if !strings.Contains(lastSystemText(a), "exporter needs a rewrite") {
		t.Error("/notes should show the notes")
	}
}

// The compare shows what changed between two files.
func TestCompareCommand(t *testing.T) {
	ws := testWS(t)
	if _, err := ws.WriteFile("a.txt", "one\ntwo\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := ws.WriteFile("b.txt", "one\nTWO\n"); err != nil {
		t.Fatal(err)
	}
	a := NewApp(NewFakeRuntime(), ws, "proj")
	a.RunSlash("/compare a.txt b.txt")
	text := lastSystemText(a)
	if !strings.Contains(text, "-two") || !strings.Contains(text, "+TWO") {
		t.Errorf("the diff is wrong: %q", text)
	}
}

// lastSystemText is the last system row's text.
func lastSystemText(a *App) string {
	s := a.Manager().ActiveSession()
	for i := len(s.Transcript) - 1; i >= 0; i-- {
		if s.Transcript[i].Kind == EntrySystem {
			return s.Transcript[i].Text
		}
	}
	return ""
}

// findFiles lists the files under a root with an extension.
func findFiles(t *testing.T, root, ext string) []string {
	t.Helper()
	var out []string
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return nil
		}
		if strings.HasSuffix(path, ext) {
			out = append(out, path)
		}
		return nil
	})
	return out
}
