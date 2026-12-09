package mech

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// chatReply builds a tool-calling response the stub returns first.
func chatReply(toolName, argsJSON string) string {
	b, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"message": map[string]any{
			"role": "assistant",
			"tool_calls": []any{map[string]any{
				"id": "call_1", "type": "function",
				"function": map[string]string{"name": toolName, "arguments": argsJSON},
			}},
		}}},
	})
	return string(b)
}

func plainReply(text string) string {
	b, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"message": map[string]any{
			"role": "assistant", "content": text,
		}}},
	})
	return string(b)
}

// drain collects events until the run ends or the deadline passes.
func drain(t *testing.T, sub <-chan Event, onEvent func(Event)) {
	t.Helper()
	deadline := time.After(25 * time.Second)
	for {
		select {
		case ev := <-sub:
			onEvent(ev)
			if ev.Kind == EvRunFinished || ev.Kind == EvRunFailed {
				return
			}
		case <-deadline:
			t.Fatal("run never reached a terminal event")
		}
	}
}

// The headline claim: a tool the model asks for executes against the real
// filesystem, and its result goes back to the model on a SECOND request.
func TestModelRequestedToolExecutesForReal(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/secret.txt", []byte("CANARY_VALUE_42"), 0o600); err != nil {
		t.Fatal(err)
	}

	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var raw map[string]any
		_ = json.NewDecoder(r.Body).Decode(&raw)
		b, _ := json.Marshal(raw)
		bodies = append(bodies, string(b))
		w.Header().Set("Content-Type", "application/json")
		if len(bodies) == 1 {
			_, _ = w.Write([]byte(chatReply("read_file", `{"path":"secret.txt"}`)))
			return
		}
		_, _ = w.Write([]byte(plainReply("done")))
	}))
	defer srv.Close()

	t.Setenv("MECH_BASE_URL", srv.URL)
	ws, err := NewWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	keys := map[ProviderID]string{OpenAI: "stub-key"}
	rt, err := NewLiveRuntime(keys, OpenAI, "stub-model", EffortLow, ws)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()

	sub := rt.Subscribe()
	sid := "s1"
	task, err := rt.StartRun(sid, "read it", ModeBuild, nil)
	if err != nil {
		t.Fatal(err)
	}

	var proposed, approved, sawOutput bool
	drain(t, sub, func(ev Event) {
		if ev.TaskID != task && ev.Kind != EvApprovalRequired {
			return
		}
		switch ev.Kind {
		case EvToolProposed:
			proposed = true
			if err := rt.Approve(ev.CallID); err != nil {
				t.Errorf("approve: %v", err)
			}
			approved = true
		case EvToolOutput:
			if !strings.Contains(ev.Text, "CANARY_VALUE_42") {
				t.Errorf("tool output must carry real file contents, got: %s", ev.Text)
			}
			if ev.Simulated {
				t.Error("real tool output must not be labeled simulated")
			}
			sawOutput = true
		case EvRunFinished:
			if ev.Outcome != string(OutcomeComplete) {
				t.Errorf("outcome = %q, want complete", ev.Outcome)
			}
		}
	})

	if !proposed || !approved || !sawOutput {
		t.Fatalf("gate=%v approved=%v output=%v", proposed, approved, sawOutput)
	}
	if len(bodies) < 2 {
		t.Fatalf("want 2 requests (tool round-trip), got %d", len(bodies))
	}
	if !strings.Contains(bodies[1], "CANARY_VALUE_42") {
		t.Errorf("tool result must be sent back to the provider, got: %s", bodies[1])
	}
}

// A denied tool must not touch the filesystem, and the model must be told.
func TestDeniedToolNeverExecutes(t *testing.T) {
	dir := t.TempDir()

	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var raw map[string]any
		_ = json.NewDecoder(r.Body).Decode(&raw)
		b, _ := json.Marshal(raw)
		bodies = append(bodies, string(b))
		w.Header().Set("Content-Type", "application/json")
		if len(bodies) == 1 {
			_, _ = w.Write([]byte(chatReply("write_file", `{"path":"planted.txt","content":"NOPE"}`)))
			return
		}
		_, _ = w.Write([]byte(plainReply("ok")))
	}))
	defer srv.Close()

	t.Setenv("MECH_BASE_URL", srv.URL)
	ws, err := NewWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := NewLiveRuntime(map[ProviderID]string{OpenAI: "stub-key"}, OpenAI, "m", EffortLow, ws)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()

	sub := rt.Subscribe()
	if _, err := rt.StartRun("s1", "write it", ModeBuild, nil); err != nil {
		t.Fatal(err)
	}

	drain(t, sub, func(ev Event) {
		switch ev.Kind {
		case EvApprovalRequired:
			if err := rt.Deny(ev.CallID, "no"); err != nil {
				t.Errorf("deny: %v", err)
			}
		case EvRunFinished:
			if ev.Outcome != string(OutcomeDenied) {
				t.Errorf("outcome = %q, want %q", ev.Outcome, OutcomeDenied)
			}
		}
	})

	if _, err := os.Stat(dir + "/planted.txt"); err == nil {
		t.Fatal("a denied tool must not create the file")
	}
	if len(bodies) < 2 || !strings.Contains(bodies[1], "denied") {
		t.Errorf("model must be told the call was denied, got: %v", bodies)
	}
}

// The registry must refuse a second run while one is live, and recover after.
func TestRegistryRefusesConcurrentRunsAndRecovers(t *testing.T) {
	rt := NewMockRuntime()
	defer rt.Close()
	if _, err := rt.StartRun("s1", "one", ModeAsk, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.StartRun("s1", "two", ModeAsk, nil); err == nil {
		t.Error("a second run must be refused while one is live")
	}
	// Drain to the end so the registry clears.
	drain(t, rt.Subscribe(), func(Event) {})
	if _, err := rt.StartRun("s1", "three", ModeAsk, nil); err != nil {
		t.Errorf("session must be reusable after a run finishes: %v", err)
	}
	drain(t, rt.Subscribe(), func(Event) {})
}

// A subagent is a nested, read-only investigation. One approval covers it, it
// reads the workspace for real, and its findings come back to the main run.
func TestSubagentInvestigatesAndReportsBack(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "secret.txt"), []byte("CANARY_VALUE_42"), 0o600); err != nil {
		t.Fatal(err)
	}

	var bodies []string
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var raw map[string]any
		_ = json.NewDecoder(r.Body).Decode(&raw)
		b, _ := json.Marshal(raw)
		bodies = append(bodies, string(b))
		w.Header().Set("Content-Type", "application/json")
		switch atomic.AddInt32(&calls, 1) {
		case 1: // the main run asks for a subagent
			io.WriteString(w, chatReply("subagent", `{"prompt":"find the canary"}`))
		case 2: // the subagent reads a file
			io.WriteString(w, chatReply("read_file", `{"path":"secret.txt"}`))
		case 3: // the subagent reports
			io.WriteString(w, plainReply("The canary is CANARY_VALUE_42, in secret.txt."))
		default: // the main run wraps up
			io.WriteString(w, plainReply("done"))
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
	if _, err := rt.StartRun("s1", "delegate this", ModeBuild, nil); err != nil {
		t.Fatal(err)
	}

	var report string
	approved := false
	drain(t, sub, func(ev Event) {
		switch ev.Kind {
		case EvApprovalRequired:
			if ev.Tool != "subagent" {
				t.Errorf("approval for %q, want the subagent", ev.Tool)
			}
			if err := rt.Approve(ev.CallID); err != nil {
				t.Errorf("approve: %v", err)
			}
			approved = true
		case EvToolOutput:
			if ev.Tool == "subagent" {
				report = ev.Text
			}
		}
	})
	if !approved {
		t.Fatal("the delegation was never gated")
	}
	if !strings.Contains(report, "CANARY_VALUE_42") {
		t.Errorf("the subagent report = %q, want the file content it read", report)
	}
	if len(bodies) < 3 {
		t.Fatalf("want at least 3 requests (run, subagent, subagent round-trip), got %d", len(bodies))
	}
	// The subagent's own request must offer reads only.
	if strings.Contains(bodies[1], "write_file") {
		t.Errorf("the subagent was offered a write tool: %s", bodies[1])
	}
	if !strings.Contains(bodies[1], "read_file") {
		t.Errorf("the subagent was not offered read_file: %s", bodies[1])
	}
	// The file it read must have come back to the provider.
	if !strings.Contains(bodies[2], "CANARY_VALUE_42") {
		t.Errorf("the subagent's read did not reach the provider: %s", bodies[2])
	}
}

// A subagent the operator approved to write really writes: one approval
// covers the delegation, and the file lands in the workspace.
func TestWritingSubagentCreatesTheFile(t *testing.T) {
	dir := t.TempDir()

	var bodies []string
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var raw map[string]any
		_ = json.NewDecoder(r.Body).Decode(&raw)
		b, _ := json.Marshal(raw)
		bodies = append(bodies, string(b))
		w.Header().Set("Content-Type", "application/json")
		switch atomic.AddInt32(&calls, 1) {
		case 1: // the main run asks for a writing subagent
			io.WriteString(w, chatReply("subagent", `{"prompt":"write the note","write":true}`))
		case 2: // the subagent writes the file
			io.WriteString(w, chatReply("write_file", `{"path":"notes/out.txt","content":"written by the subagent"}`))
		case 3: // the subagent reports
			io.WriteString(w, plainReply("Wrote notes/out.txt."))
		default: // the main run wraps up
			io.WriteString(w, plainReply("done"))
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
	if _, err := rt.StartRun("s1", "delegate this", ModeBuild, nil); err != nil {
		t.Fatal(err)
	}

	approved := false
	drain(t, sub, func(ev Event) {
		if ev.Kind == EvApprovalRequired {
			if !strings.Contains(ev.Reason, "may write") {
				t.Errorf("the approval must say the subagent may write: %q", ev.Reason)
			}
			if err := rt.Approve(ev.CallID); err != nil {
				t.Errorf("approve: %v", err)
			}
			approved = true
		}
	})
	if !approved {
		t.Fatal("the delegation was never gated")
	}

	body, err := os.ReadFile(filepath.Join(dir, "notes", "out.txt"))
	if err != nil {
		t.Fatalf("the subagent did not write the file: %v", err)
	}
	if !strings.Contains(string(body), "written by the subagent") {
		t.Errorf("file = %q", string(body))
	}
	// A writing subagent still may not delegate again.
	if len(bodies) > 2 && strings.Contains(bodies[2], `"name":"subagent"`) {
		t.Error("the subagent was offered the subagent tool")
	}
}
