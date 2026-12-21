package mech

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMutatesWorkspace(t *testing.T) {
	yes := []string{"write_file", "edit_file", "multi_edit", "mass_delete", "patch", "format_file", "clone_repo"}
	for _, name := range yes {
		if !mutatesWorkspace(ToolCall{Name: name}) {
			t.Errorf("%s should count as a workspace change", name)
		}
	}
	for _, name := range []string{"read_file", "list_files", "diagnostics", "powershell", "websearch", "todo"} {
		if mutatesWorkspace(ToolCall{Name: name}) {
			t.Errorf("%s should not count as a workspace change", name)
		}
	}
}

func TestChangedPaths(t *testing.T) {
	got := changedPaths(ToolCall{Name: "write_file", Arguments: map[string]any{"path": "a\\b.go"}})
	if len(got) != 1 || got[0] != "a/b.go" {
		t.Fatalf("write_file paths = %v, want [a/b.go]", got)
	}
	got = changedPaths(ToolCall{Name: "multi_edit", Arguments: map[string]any{"edits": []any{
		map[string]any{"path": "x.go"}, map[string]any{"path": "y/z.go"},
	}}})
	if len(got) != 2 || got[0] != "x.go" || got[1] != "y/z.go" {
		t.Fatalf("multi_edit paths = %v, want [x.go y/z.go]", got)
	}
	patch := "--- a/one.go\n+++ b/one.go\n@@ -1 +1 @@\n-a\n+b\n"
	got = changedPaths(ToolCall{Name: "patch", Arguments: map[string]any{"patch": patch}})
	if len(got) != 1 || got[0] != "one.go" {
		t.Fatalf("patch paths = %v, want [one.go]", got)
	}
}

func TestDiagnosticsFailedAndRelevance(t *testing.T) {
	passing := "1 check(s) ran.\n\n== go vet (ok) ==\n(no output)"
	failing := "1 check(s) ran.\n\n== go vet (FAILED) ==\n./bad.go:3:24: undefined: undefinedThing"
	if diagnosticsFailed(passing) {
		t.Fatal("a passing report was read as failed")
	}
	if !diagnosticsFailed(failing) {
		t.Fatal("a failing report was read as passing")
	}
	if !mentionsChangedFile(failing, []string{"bad.go"}) {
		t.Error("a failure in the changed file must be relevant")
	}
	if !mentionsChangedFile(failing, []string{"sub/dir/bad.go"}) {
		t.Error("matching by file base name must be relevant")
	}
	if mentionsChangedFile(failing, []string{"other.go"}) {
		t.Error("a failure in an untouched file must not be blamed on the change")
	}
	if !mentionsChangedFile(failing, nil) {
		t.Error("with no tracked paths a failure must be assumed relevant")
	}
}

func TestVerificationFollowupShapes(t *testing.T) {
	report := "== go vet (FAILED) ==\n./bad.go:3:24: undefined: undefinedThing"
	for _, preset := range []ProviderID{OpenAI, OpenRouter, Anthropic, Gemini} {
		msg := verificationFollowup(preset, report)
		m, ok := msg.(map[string]any)
		if !ok {
			t.Fatalf("%s: followup is not a map: %#v", preset, msg)
		}
		if role, _ := m["role"].(string); role != "user" {
			t.Errorf("%s: followup role = %q, want user", preset, role)
		}
		raw, _ := json.Marshal(msg)
		text := string(raw)
		if !strings.Contains(text, "undefinedThing") || !strings.Contains(text, "Fix the failures") {
			t.Errorf("%s: followup does not carry the failure and the repair instruction: %s", preset, text)
		}
	}
}

func TestToolHints(t *testing.T) {
	cases := []struct {
		name   string
		call   ToolCall
		detail string
		want   string
	}{
		{"missing read", ToolCall{Name: "read_file"}, "Error: no such file: nope.go", "confirm the path"},
		{"missing edit", ToolCall{Name: "edit_file"}, "Error: old_text was not found in the file", "read the file first"},
		{"ambiguous edit", ToolCall{Name: "edit_file"}, "Error: old_text appears 3 times - include more context or set replace_all", "replace_all"},
		{"outside sandbox", ToolCall{Name: "read_file"}, "Error: path is outside the workspace: ../x", "inside the workspace root"},
		{"directory", ToolCall{Name: "read_file"}, "Error: path is a directory", "target a file"},
	}
	for _, c := range cases {
		got := toolHint(c.call, c.detail)
		if !strings.Contains(got, c.want) {
			t.Errorf("%s: hint = %q, want it to contain %q", c.name, got, c.want)
		}
	}
	if got := toolHint(ToolCall{Name: "read_file"}, "all good"); got != "" {
		t.Errorf("a successful call must not get a hint, got %q", got)
	}
}

// The whole point of the gate: the model writes broken Go, says "Done", and
// the harness runs go vet, sends the failure back, and only finishes once the
// model has repaired the file and the check passes.
func TestVerificationGateSendsFailedChecksBack(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module verifygate\n\ngo 1.22\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(raw))
		n := len(bodies)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch n {
		case 1:
			_, _ = w.Write([]byte(chatReply("write_file",
				`{"path":"bad.go","content":"package x\n\nfunc F() int { return undefinedThing }\n"}`)))
		case 2:
			_, _ = w.Write([]byte(plainReply("Done.")))
		case 3:
			_, _ = w.Write([]byte(chatReply("edit_file",
				`{"path":"bad.go","old_text":"return undefinedThing","new_text":"return 1"}`)))
		default:
			_, _ = w.Write([]byte(plainReply("Fixed.")))
		}
	}))
	defer srv.Close()

	t.Setenv("MECH_BASE_URL", srv.URL)
	ws, err := NewWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := NewLiveRuntime(map[ProviderID]string{OpenAI: "stub-key"}, OpenAI, "stub-model", EffortLow, ws)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()

	sub := rt.Subscribe()
	if _, err := rt.StartRun("s1", "write it", ModeBuild, nil); err != nil {
		t.Fatal(err)
	}

	var notices []string
	outcome := ""
	drain(t, sub, func(ev Event) {
		switch ev.Kind {
		case EvApprovalRequired:
			id := ev.CallID
			// AskApproval registers the gate just after the event is sent.
			time.Sleep(15 * time.Millisecond)
			_ = rt.Approve(id)
		case EvRunNotice:
			notices = append(notices, ev.Text)
		case EvRunFinished:
			outcome = ev.Outcome
		}
	})

	mu.Lock()
	got := append([]string(nil), bodies...)
	mu.Unlock()

	if len(got) < 4 {
		t.Fatalf("provider saw %d requests, want at least 4 (write, done, repair, fixed)", len(got))
	}
	if !strings.Contains(got[2], "checks failed") || !strings.Contains(got[2], "undefinedThing") {
		t.Errorf("the failing check was not sent back to the model:\n%s", got[2])
	}
	if !strings.Contains(got[2], "Fix the failures") {
		t.Errorf("the repair turn lacks an instruction:\n%s", got[2])
	}
	passed := false
	for _, n := range notices {
		if strings.Contains(n, "Project checks passed") {
			passed = true
		}
	}
	if !passed {
		t.Errorf("no \""+"Project checks passed"+"\" notice in %v", notices)
	}
	if outcome != string(OutcomeComplete) {
		t.Errorf("outcome = %q, want complete", outcome)
	}
	if body, _ := ws.ReadRaw("bad.go"); !strings.Contains(body, "return 1") {
		t.Errorf("bad.go = %q, want the repaired body", body)
	}
}

// A workspace with nothing to check must finish without an extra provider call.
func TestVerificationGateNoChecksIsQuiet(t *testing.T) {
	dir := t.TempDir()
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(raw))
		n := len(bodies)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			_, _ = w.Write([]byte(chatReply("write_file", `{"path":"note.txt","content":"hi"}`)))
			return
		}
		_, _ = w.Write([]byte(plainReply("Done.")))
	}))
	defer srv.Close()

	t.Setenv("MECH_BASE_URL", srv.URL)
	ws, err := NewWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := NewLiveRuntime(map[ProviderID]string{OpenAI: "stub-key"}, OpenAI, "stub-model", EffortLow, ws)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()

	sub := rt.Subscribe()
	if _, err := rt.StartRun("s1", "write it", ModeBuild, nil); err != nil {
		t.Fatal(err)
	}
	passed := false
	drain(t, sub, func(ev Event) {
		switch ev.Kind {
		case EvApprovalRequired:
			id := ev.CallID
			time.Sleep(15 * time.Millisecond)
			_ = rt.Approve(id)
		case EvRunNotice:
			if strings.Contains(ev.Text, "Project checks passed") {
				passed = true
			}
		}
	})
	if passed {
		t.Error("a workspace with no checks must not claim checks passed")
	}
	mu.Lock()
	n := len(bodies)
	mu.Unlock()
	if n != 2 {
		t.Errorf("provider saw %d requests, want 2 (write + done, no verification loop)", n)
	}
}
