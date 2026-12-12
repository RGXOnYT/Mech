package mech

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// AGENTS.md (and the Mech spellings) load themselves into every prompt —
// the OpenCode contract. /rules pins a copy into the session, but no
// command should be needed for the project's instructions to reach the
// model.
func TestAutoRulesLoadAgentsMd(t *testing.T) {
	useTempStore(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("use tabs, never spaces"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".mech"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".mech", "rules.md"), []byte("never touch vendor/"), 0o600); err != nil {
		t.Fatal(err)
	}
	ws, err := NewWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp(NewFakeRuntime(), nil, "proj")
	a.workspace = ws
	s := a.mgr.ActiveSession()
	if s == nil {
		t.Fatal("no active session")
	}
	if s.Rules != "" {
		t.Fatalf("session unexpectedly pinned rules %q", s.Rules)
	}
	got := a.promptWithGoal(s, "hello")
	if !strings.Contains(got, "use tabs, never spaces") {
		t.Fatalf("prompt missing AGENTS.md:\n%s", got)
	}
	if !strings.Contains(got, "never touch vendor/") {
		t.Fatalf("prompt missing .mech/rules.md:\n%s", got)
	}
	if !strings.HasSuffix(got, "hello") {
		t.Fatalf("prompt should end with the operator line, got:\n%s", got)
	}
}

// Long-term memory round-trips through one markdown file, dedupes, and
// reaches the prompt without any slash command being run first.
func TestMemoryRoundTripAndPrompt(t *testing.T) {
	useTempStore(t)
	if err := AddMemory("prefers terse answers"); err != nil {
		t.Fatal(err)
	}
	if err := AddMemory("prefers terse answers"); err != nil {
		t.Fatal(err)
	}
	if err := AddMemory("deploys on Fridays"); err != nil {
		t.Fatal(err)
	}
	mem := LoadMemory()
	if strings.Count(mem, "prefers terse answers") != 1 {
		t.Fatalf("duplicate memory entry kept:\n%s", mem)
	}
	a := NewApp(NewFakeRuntime(), nil, "proj")
	got := a.promptWithGoal(a.mgr.ActiveSession(), "hi")
	if !strings.Contains(got, "prefers terse answers") || !strings.Contains(got, "deploys on Fridays") {
		t.Fatalf("prompt missing memory:\n%s", got)
	}
	if err := ClearMemory(); err != nil {
		t.Fatal(err)
	}
	if got := LoadMemory(); got != "" {
		t.Fatalf("memory after clear = %q, want empty", got)
	}
}

// The remember tool saves through the same file, and refuses an empty fact
// instead of writing a blank bullet the model then reads as signal.
func TestRememberTool(t *testing.T) {
	useTempStore(t)
	ws, err := NewWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	out := ExecuteTool(ws, ToolCall{Name: "remember", Arguments: map[string]any{"text": "the staging DB is sqlite"}})
	if !out.Success {
		t.Fatalf("remember failed: %+v", out)
	}
	if got := LoadMemory(); !strings.Contains(got, "staging DB is sqlite") {
		t.Fatalf("memory after tool = %q", got)
	}
	out = ExecuteTool(ws, ToolCall{Name: "remember", Arguments: map[string]any{"text": "  "}})
	if out.Success {
		t.Fatal("remember with empty text succeeded, want failure")
	}
	if !ToolAllowed("remember") {
		t.Fatal("remember is not on the allow-list")
	}
}

// Snapshots capture before-state per mutating call; /undo walks them back
// newest-first, deleting files the snapshot recorded as absent.
func TestSnapshotUndoRoundTrip(t *testing.T) {
	useTempStore(t)
	ws, err := NewWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ws.WriteFile("a.txt", "one"); err != nil {
		t.Fatal(err)
	}
	if err := CaptureSnapshot(ws, "write_file", []string{"a.txt"}); err != nil {
		t.Fatal(err)
	}
	if _, err := ws.WriteFile("a.txt", "two"); err != nil {
		t.Fatal(err)
	}
	/* Captured before the write, as the tool path does: b.txt does not
	   exist yet, so undoing this snapshot must delete it again. */
	if err := CaptureSnapshot(ws, "write_file", []string{"b.txt"}); err != nil {
		t.Fatal(err)
	}
	if _, err := ws.WriteFile("b.txt", "new"); err != nil {
		t.Fatal(err)
	}
	if got := SnapshotCount(ws); got != 2 {
		t.Fatalf("snapshots = %d, want 2", got)
	}
	if _, restored, err := RestoreLatestSnapshot(ws); err != nil || !restored {
		t.Fatalf("first restore: restored=%v err=%v", restored, err)
	}
	if _, err := ws.ReadRaw("b.txt"); err == nil {
		t.Fatal("b.txt still exists after undo of its creating snapshot")
	}
	if got, _ := ws.ReadRaw("a.txt"); got != "two" {
		t.Fatalf("a.txt = %q after first undo, want two (only newest stepped back)", got)
	}
	if _, restored, err := RestoreLatestSnapshot(ws); err != nil || !restored {
		t.Fatalf("second restore: restored=%v err=%v", restored, err)
	}
	if got, _ := ws.ReadRaw("a.txt"); got != "one" {
		t.Fatalf("a.txt = %q after second undo, want one", got)
	}
	if _, restored, err := RestoreLatestSnapshot(ws); err != nil || restored {
		t.Fatalf("third restore: restored=%v err=%v, want nothing left", restored, err)
	}
}

// The slash command drives the same machinery the GUI will call.
func TestUndoSlashRestoresFile(t *testing.T) {
	useTempStore(t)
	dir := t.TempDir()
	ws, err := NewWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ws.WriteFile("x.txt", "before"); err != nil {
		t.Fatal(err)
	}
	if err := CaptureSnapshot(ws, "edit_file", []string{"x.txt"}); err != nil {
		t.Fatal(err)
	}
	if _, err := ws.WriteFile("x.txt", "after"); err != nil {
		t.Fatal(err)
	}
	a := NewApp(NewFakeRuntime(), nil, "proj")
	a.workspace = ws
	a.RunSlash("/undo")
	if got, _ := ws.ReadRaw("x.txt"); got != "before" {
		t.Fatalf("x.txt = %q after /undo, want before", got)
	}
}

// Undo and redo toggle through separate stacks: /undo captures the
// pre-undo state onto the redo stack, /redo captures back onto undo, and
// a fresh tool snapshot clears the redo future.
func TestSnapshotRedoToggle(t *testing.T) {
	useTempStore(t)
	ws, err := NewWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ws.WriteFile("x.txt", "v1"); err != nil {
		t.Fatal(err)
	}
	if err := CaptureSnapshot(ws, "edit_file", []string{"x.txt"}); err != nil {
		t.Fatal(err)
	}
	if _, err := ws.WriteFile("x.txt", "v2"); err != nil {
		t.Fatal(err)
	}
	if _, restored, err := RestoreLatestSnapshot(ws); err != nil || !restored {
		t.Fatalf("undo: restored=%v err=%v", restored, err)
	}
	if got, _ := ws.ReadRaw("x.txt"); got != "v1" {
		t.Fatalf("after undo x.txt = %q, want v1", got)
	}
	if _, restored, err := RedoLatestSnapshot(ws); err != nil || !restored {
		t.Fatalf("redo: restored=%v err=%v", restored, err)
	}
	if got, _ := ws.ReadRaw("x.txt"); got != "v2" {
		t.Fatalf("after redo x.txt = %q, want v2", got)
	}
	// A fresh edit after undo kills the redo future.
	if _, restored, err := RestoreLatestSnapshot(ws); err != nil || !restored {
		t.Fatalf("second undo: restored=%v err=%v", restored, err)
	}
	if err := CaptureSnapshot(ws, "write_file", []string{"x.txt"}); err != nil {
		t.Fatal(err)
	}
	if _, restored, err := RedoLatestSnapshot(ws); err != nil || restored {
		t.Fatalf("redo after fresh edit: restored=%v err=%v, want nothing to redo", restored, err)
	}
}
