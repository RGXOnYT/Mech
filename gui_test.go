package mech

import (
	"os"
	"path/filepath"
	"testing"
)

// The desktop GUI reaches the app through these calls instead of through
// key events, so they need the same guarantees the key path has.

func TestSnapshotCarriesTheLiveState(t *testing.T) {
	a := NewApp(NewFakeRuntime(), nil, "proj")
	snap := a.Snapshot()

	if snap.Provider != string(Offline) {
		t.Fatalf("provider = %q, want offline", snap.Provider)
	}
	if snap.Live {
		t.Fatal("fake runtime must not report as live")
	}
	if len(snap.Sessions) != 1 {
		t.Fatalf("sessions = %d, want 1", len(snap.Sessions))
	}
	if snap.Sessions[0].Mode != "build" {
		t.Fatalf("mode = %q, want build", snap.Sessions[0].Mode)
	}
	if len(snap.Commands) != len(slashCommands) {
		t.Fatalf("slash commands = %d, want %d", len(snap.Commands), len(slashCommands))
	}
	if snap.Workspace == "" {
		t.Fatal("workspace must not be empty")
	}
}

func TestSetModeAndSelectSession(t *testing.T) {
	a := NewApp(NewFakeRuntime(), nil, "proj")
	a.SetMode(ModeReview)
	if got := a.Snapshot().Sessions[0].Mode; got != "review" {
		t.Fatalf("mode = %q, want review", got)
	}

	second := a.NewSession()
	_ = second
	snap := a.Snapshot()
	if len(snap.Sessions) != 2 {
		t.Fatalf("sessions = %d, want 2", len(snap.Sessions))
	}
	first := snap.Sessions[0].ID
	a.SelectSession(first)
	if a.Snapshot().Active != first {
		t.Fatalf("active = %q, want %q", a.Snapshot().Active, first)
	}
}

func TestDecideResolvesTheCallItWasGiven(t *testing.T) {
	a := NewApp(NewFakeRuntime(), nil, "proj")
	s := a.Manager().ActiveSession()
	s.PendingApprovals = []PendingApproval{
		{CallID: "one", Tool: "write_file", Reason: "write a"},
		{CallID: "two", Tool: "write_file", Reason: "write b"},
	}
	s.Status = StatusNeedsInput
	cmds := a.Decide("two", true)
	if len(cmds) != 1 || cmds[0].Kind != EffectApprove || cmds[0].CallID != "two" {
		t.Fatalf("cmds = %+v, want one approve for two", cmds)
	}
	left := a.Manager().ActiveSession().PendingApprovals
	if len(left) != 1 || left[0].CallID != "one" {
		t.Fatalf("remaining approvals = %+v, want just one", left)
	}
	for _, approve := range []bool{true, false} {
		if cmds := a.Decide("two", approve); len(cmds) != 0 || len(s.PendingApprovals) != 1 || s.Status != StatusNeedsInput {
			t.Fatalf("a repeated decision changed the remaining request: cmds=%v pending=%v status=%v", cmds, s.PendingApprovals, s.Status)
		}
	}
}

func TestApprovalPreviewShowsBothSidesOfAWrite(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("old line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ws, err := NewWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp(NewFakeRuntime(), ws, "proj")
	s := a.Manager().ActiveSession()
	s.PendingApprovals = []PendingApproval{{
		CallID: "c1", Tool: "write_file", Reason: "write a.txt",
		Args: map[string]string{"path": "a.txt", "content": "new line\n"},
	}}

	snap := a.Snapshot()
	if snap.Pending == nil {
		t.Fatal("snapshot must carry the pending approval")
	}
	if snap.Pending.Path != "a.txt" {
		t.Fatalf("path = %q, want a.txt", snap.Pending.Path)
	}
	if len(snap.Pending.Old) != 1 || snap.Pending.Old[0] != "old line" {
		t.Fatalf("old side = %q, want the file as it is", snap.Pending.Old)
	}
	if len(snap.Pending.New) != 1 || snap.Pending.New[0] != "new line" {
		t.Fatalf("new side = %q, want the proposed content", snap.Pending.New)
	}
}

func TestSaveAPIKeyDoesNotEchoTheKey(t *testing.T) {
	a := NewApp(NewFakeRuntime(), nil, "proj")
	cmds := a.SaveAPIKey(OpenAI, "sk-test-not-a-real-key")
	if len(cmds) == 0 {
		t.Fatal("saving a key must ask the host to swap the runtime")
	}
	if a.APIKeyBuf() != "" {
		t.Fatal("the key must not stay in the buffer")
	}
}

// An edit is a small change inside a big file: the preview must show the file
// as it would be afterwards, not the snippet on its own.
func TestApprovalPreviewShowsBothSidesOfAnEdit(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\ntwo\nthree\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ws, err := NewWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp(NewFakeRuntime(), ws, "proj")
	s := a.Manager().ActiveSession()
	s.PendingApprovals = []PendingApproval{{
		CallID: "c1", Tool: "edit_file", Reason: "edit a.txt",
		Args: map[string]string{"path": "a.txt", "old_text": "two", "new_text": "TWO"},
	}}

	snap := a.Snapshot()
	if snap.Pending == nil {
		t.Fatal("snapshot must carry the pending approval")
	}
	if snap.Pending.Path != "a.txt" {
		t.Fatalf("path = %q, want a.txt", snap.Pending.Path)
	}
	if len(snap.Pending.Old) != 3 {
		t.Fatalf("old side = %q, want the file as it is", snap.Pending.Old)
	}
	if len(snap.Pending.New) != 3 || snap.Pending.New[1] != "TWO" {
		t.Fatalf("new side = %q, want the file as it would be", snap.Pending.New)
	}
}

func TestApprovalPreviewShowsBothSidesOfAMultiEdit(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\ntwo\nthree\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ws, err := NewWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp(NewFakeRuntime(), ws, "proj")
	s := a.Manager().ActiveSession()
	s.PendingApprovals = []PendingApproval{{
		CallID: "c1", Tool: "multi_edit", Reason: "edit a.txt (2 edits)",
		Args: map[string]string{"edits": `[{"path":"a.txt","old_text":"one","new_text":"ONE"},{"path":"a.txt","old_text":"two","new_text":"TWO"}]`},
	}}

	snap := a.Snapshot()
	if snap.Pending == nil || snap.Pending.Path != "a.txt" {
		t.Fatalf("pending = %+v, want a preview for a.txt", snap.Pending)
	}
	if len(snap.Pending.Old) != 3 || snap.Pending.Old[0] != "one" {
		t.Fatalf("old side = %q, want the file as it is", snap.Pending.Old)
	}
	if len(snap.Pending.New) != 3 || snap.Pending.New[0] != "ONE" || snap.Pending.New[1] != "TWO" {
		t.Fatalf("new side = %q, want both edits applied", snap.Pending.New)
	}
}
