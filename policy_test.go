package mech

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The policy is the answer to "why do I have to approve reading a file?".
// Each mode has to mean what it says.
func TestApprovalPolicyModes(t *testing.T) {
	read := map[string]string{"path": "a.txt"}
	write := map[string]string{"path": "a.txt", "content": "x"}

	zero := ApprovalPolicyZero()
	if zero.Allows("read_file", read) {
		t.Error("Zero must ask about reads")
	}
	if zero.Allows("write_file", write) {
		t.Error("Zero must ask about writes")
	}

	balanced := ApprovalPolicyBalanced()
	if !balanced.Allows("read_file", read) {
		t.Error("Balanced must not ask about reads")
	}
	if balanced.Allows("write_file", write) {
		t.Error("Balanced must ask about writes")
	}
	if !balanced.Allows("grep", nil) {
		t.Error("Balanced must not ask about a search")
	}
	if balanced.Allows("powershell", map[string]string{"command": "dir"}) {
		t.Error("Balanced must ask about the shell")
	}
	// A subagent that may write is a write; one that only reads is not.
	if balanced.Allows("subagent", map[string]string{"write": "true"}) {
		t.Error("Balanced must ask about a writing subagent")
	}
	if !balanced.Allows("subagent", map[string]string{"write": "false"}) {
		t.Error("Balanced must not ask about a read-only subagent")
	}

	full := ApprovalPolicyFull()
	if !full.Allows("write_file", write) || !full.Allows("powershell", nil) {
		t.Error("Full must approve everything")
	}

	custom := ApprovalPolicy{Mode: ApprovalCustom, Tools: map[string]bool{"read_file": true}}
	if !custom.Allows("read_file", read) {
		t.Error("Custom must allow the tool it was given")
	}
	if custom.Allows("write_file", write) {
		t.Error("Custom must ask about a tool it was not given")
	}
}

// A call the policy allows must not stop and wait for the operator.
func TestAllowedCallsAreApprovedWithoutAsking(t *testing.T) {
	a := NewApp(NewFakeRuntime(), nil, "proj")
	a.SetApprovalMode(ApprovalFull)
	s := a.Manager().ActiveSession()

	cmds := a.ApplyEvent(Event{
		Kind: EvApprovalRequired, SessionID: s.ID, CallID: "c1",
		Tool: "write_file", Reason: "write a.txt", Args: map[string]string{"path": "a.txt"},
	})
	if len(cmds) != 1 || cmds[0].Kind != EffectApprove || cmds[0].CallID != "c1" {
		t.Fatalf("cmds = %+v, want the call approved", cmds)
	}
	if len(s.PendingApprovals) != 0 {
		t.Error("an auto-approved call must not sit in the approval queue")
	}
	// And the operator has to be able to see that it ran without them.
	found := false
	for _, e := range s.Transcript {
		if strings.Contains(e.Text, "auto-approved") {
			found = true
		}
	}
	if !found {
		t.Error("the transcript must say the call was auto-approved")
	}
}

// A call the policy does not allow still waits.
func TestDisallowedCallsStillWait(t *testing.T) {
	a := NewApp(NewFakeRuntime(), nil, "proj")
	a.SetApprovalMode(ApprovalZero)
	s := a.Manager().ActiveSession()

	cmds := a.ApplyEvent(Event{
		Kind: EvApprovalRequired, SessionID: s.ID, CallID: "c1",
		Tool: "read_file", Reason: "read a.txt", Args: map[string]string{"path": "a.txt"},
	})
	if len(cmds) != 0 {
		t.Fatalf("cmds = %+v, want the call to wait", cmds)
	}
	if len(s.PendingApprovals) != 1 {
		t.Error("the call must be waiting for the operator")
	}
}

// A question is not an approval: it has its own path back.
func TestQuestionWaitsForAnAnswer(t *testing.T) {
	a := NewApp(NewFakeRuntime(), nil, "proj")
	s := a.Manager().ActiveSession()

	a.ApplyEvent(Event{
		Kind: EvApprovalRequired, SessionID: s.ID, CallID: "q1", Tool: "questionnaire",
		Reason: "the agent is asking you a question",
		Args:   map[string]string{"questions": "Which database?"},
	})
	if s.PendingQuestion == nil || s.PendingQuestion.Questions != "Which database?" {
		t.Fatalf("the question did not reach the session: %+v", s.PendingQuestion)
	}
	if len(s.PendingApprovals) != 0 {
		t.Error("a question must not sit in the approval queue")
	}

	cmds := a.AnswerQuestion("q1", "Postgres")
	if len(cmds) != 1 || cmds[0].Kind != EffectAnswer || cmds[0].Reason != "Postgres" {
		t.Fatalf("cmds = %+v, want the answer to go back", cmds)
	}
	if s.PendingQuestion != nil {
		t.Error("the question must be cleared once it is answered")
	}
}

// The new file tools.
func TestNewFileTools(t *testing.T) {
	ws := testWS(t)
	if _, err := ws.WriteFile("src/a.txt", "one\ntwo\n"); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := ws.WriteFile("src/b.txt", "three\n"); err != nil {
		t.Fatalf("seed: %v", err)
	}

	out := ExecuteTool(ws, ToolCall{Name: "dir", Arguments: map[string]any{"path": "src"}})
	if !out.Success || !strings.Contains(out.Detail, "a.txt") {
		t.Errorf("dir = %+v", out)
	}

	out = ExecuteTool(ws, ToolCall{Name: "multi_read", Arguments: map[string]any{
		"paths": []any{"src/a.txt", "src/b.txt"},
	}})
	if !out.Success || !strings.Contains(out.Detail, "one") || !strings.Contains(out.Detail, "three") {
		t.Errorf("multi_read = %+v", out)
	}

	out = ExecuteTool(ws, ToolCall{Name: "multi_edit", Arguments: map[string]any{
		"edits": []any{
			map[string]any{"path": "src/a.txt", "old_text": "one", "new_text": "ONE"},
			map[string]any{"path": "src/b.txt", "old_text": "three", "new_text": "THREE"},
		},
	}})
	if !out.Success {
		t.Fatalf("multi_edit failed: %+v", out)
	}
	body, _ := ws.ReadRaw("src/a.txt")
	if !strings.Contains(body, "ONE") {
		t.Errorf("the first edit did not land: %q", body)
	}
	body, _ = ws.ReadRaw("src/b.txt")
	if !strings.Contains(body, "THREE") {
		t.Errorf("the second edit did not land: %q", body)
	}

	out = ExecuteTool(ws, ToolCall{Name: "mass_delete", Arguments: map[string]any{
		"paths": []any{"src/b.txt"},
	}})
	if !out.Success {
		t.Fatalf("mass_delete failed: %+v", out)
	}
	if _, err := os.Stat(filepath.Join(ws.Root(), "src", "b.txt")); !os.IsNotExist(err) {
		t.Error("the file was not deleted")
	}
}

// A multi-edit that would fail must not leave half the files changed.
func TestMultiEditIsAllOrNothing(t *testing.T) {
	ws := testWS(t)
	if _, err := ws.WriteFile("a.txt", "one\n"); err != nil {
		t.Fatalf("seed: %v", err)
	}
	out := ExecuteTool(ws, ToolCall{Name: "multi_edit", Arguments: map[string]any{
		"edits": []any{
			map[string]any{"path": "a.txt", "old_text": "one", "new_text": "ONE"},
			map[string]any{"path": "a.txt", "old_text": "not there", "new_text": "x"},
		},
	}})
	if out.Success {
		t.Fatal("the edit must fail when one of them does not match")
	}
	body, _ := ws.ReadRaw("a.txt")
	if strings.Contains(body, "ONE") {
		t.Errorf("the first edit landed anyway: %q", body)
	}
}

// The todo list.
func TestTodoTool(t *testing.T) {
	ws := testWS(t)
	add := ToolCall{Name: "todo", Arguments: map[string]any{"action": "add", "text": "write the tests"}}
	out := ExecuteTool(ws, add)
	if !out.Success {
		t.Fatalf("todo add failed: %+v", out)
	}
	if len(ws.Todos.Todos()) != 1 {
		t.Fatal("the item was not added")
	}
	ExecuteTool(ws, ToolCall{Name: "todo", Arguments: map[string]any{"action": "check", "text": "write the tests"}})
	todos := ws.Todos.Todos()
	if len(todos) != 1 || !todos[0].Done {
		t.Fatalf("the item was not checked: %+v", todos)
	}
	ExecuteTool(ws, ToolCall{Name: "todo", Arguments: map[string]any{"action": "uncheck", "text": "write the tests"}})
	if ws.Todos.Todos()[0].Done {
		t.Error("the item was not unchecked")
	}
	ExecuteTool(ws, ToolCall{Name: "todo", Arguments: map[string]any{"action": "remove", "text": "write the tests"}})
	if len(ws.Todos.Todos()) != 0 {
		t.Error("the item was not removed")
	}
}

// The subagent kinds: each one is a system prompt and a budget.
func TestSubagentKinds(t *testing.T) {
	for _, kind := range []string{"research", "testing", "debug", "design", "blitz", "judge", "vote", "teams"} {
		spec := subagentSpecFor(kind)
		if spec.System == "" {
			t.Errorf("the %s kind has no system prompt", kind)
		}
		if spec.Rounds <= 0 {
			t.Errorf("the %s kind has no budget", kind)
		}
		if spec.Label == "" {
			t.Errorf("the %s kind has no name", kind)
		}
	}
	// The kinds that change files say so; the others do not.
	if !subagentSpecFor("testing").MayWrite {
		t.Error("the testing kind writes tests")
	}
	if subagentSpecFor("research").MayWrite {
		t.Error("the research kind only reads")
	}
	// An unknown kind is the plain subagent.
	if subagentSpecFor("nonsense").Kind != kindGeneral {
		t.Error("an unknown kind must fall back to the plain subagent")
	}
}

// The vote: a reviewer's verdict is read from the line it ends with.
func TestVerdictParsing(t *testing.T) {
	if v, ok := parseVerdict("It is the second one.\nVERDICT: 2"); !ok || v != 2 {
		t.Errorf("parseVerdict = %d, %v, want 2, true", v, ok)
	}
	if v, ok := parseVerdict("VERDICT: 10"); !ok || v != 10 {
		t.Errorf("parseVerdict = %d, %v, want 10, true", v, ok)
	}
	if _, ok := parseVerdict("I like the first one."); ok {
		t.Error("a reply without a verdict must not be counted")
	}
}
