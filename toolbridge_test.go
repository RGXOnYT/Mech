package mech

import (
	"strings"
	"testing"
)

// The summary is what the operator reads in the transcript. It must count the
// real rows: the "… (capped…)" note is not a hit, and the "no matches" reply
// is not a hit either.
func TestToolSummariesCountOnlyRealRows(t *testing.T) {
	ws := testWS(t)
	for _, f := range []string{"a.txt", "b.txt"} {
		if _, err := ws.WriteFile(f, "needle\n"); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}

	out := ExecuteTool(ws, ToolCall{Name: "search", Arguments: map[string]any{"query": "needle"}})
	if !out.Success {
		t.Fatalf("search failed: %+v", out)
	}
	if out.Summary != "2 hits" {
		t.Errorf("summary = %q, want \"2 hits\"", out.Summary)
	}

	out = ExecuteTool(ws, ToolCall{Name: "list_files", Arguments: map[string]any{}})
	if !out.Success {
		t.Fatalf("list failed: %+v", out)
	}
	if out.Summary != "listed 2 files" {
		t.Errorf("summary = %q, want \"listed 2 files\"", out.Summary)
	}

	// An empty workspace is not one file.
	empty := testWS(t)
	out = ExecuteTool(empty, ToolCall{Name: "list_files", Arguments: map[string]any{}})
	if out.Summary != "no files" {
		t.Errorf("summary = %q, want \"no files\"", out.Summary)
	}
	out = ExecuteTool(empty, ToolCall{Name: "search", Arguments: map[string]any{"query": "x"}})
	if out.Summary != "no matches" {
		t.Errorf("summary = %q, want \"no matches\"", out.Summary)
	}
}

// The description is the whole approval prompt: it has to
// name the file and the kind of change.
func TestDescribeToolNamesTheCall(t *testing.T) {
	cases := []struct {
		call ToolCall
		want string
	}{
		{ToolCall{Name: "read_file", Arguments: map[string]any{"path": "a.go"}}, "read a.go"},
		{ToolCall{Name: "read_file", Arguments: map[string]any{"path": "a.go", "offset": 12.0}}, "from line 12"},
		{ToolCall{Name: "write_file", Arguments: map[string]any{"path": "a.go", "content": "xy"}}, "write a.go (2 bytes)"},
		{ToolCall{Name: "edit_file", Arguments: map[string]any{"path": "a.go"}}, "edit a.go"},
		{ToolCall{Name: "edit_file", Arguments: map[string]any{"path": "a.go", "replace_all": true}}, "every match"},
		{ToolCall{Name: "list_files", Arguments: map[string]any{"path": "src"}}, "list files in src"},
		{ToolCall{Name: "search", Arguments: map[string]any{"query": "x"}}, `search for "x"`},
		{ToolCall{Name: "grep", Arguments: map[string]any{"pattern": "a.*b"}}, `grep "a.*b"`},
		{ToolCall{Name: "glob", Arguments: map[string]any{"pattern": "**/*.go"}}, `find files matching "**/*.go"`},
		{ToolCall{Name: "subagent", Arguments: map[string]any{"prompt": "look around"}}, "read-only subagent"},
	}
	for _, c := range cases {
		got := DescribeTool(c.call)
		if !strings.Contains(got, c.want) {
			t.Errorf("DescribeTool(%s) = %q, want it to contain %q", c.call.Name, got, c.want)
		}
	}
}

// The bridge runs the sandbox tools; the subagent belongs to the live runtime
// and must say so instead of pretending to work.
func TestExecuteToolRunsTheNewTools(t *testing.T) {
	ws := testWS(t)
	if _, err := ws.WriteFile("src/a.go", "package main\nfunc main() {}\n"); err != nil {
		t.Fatalf("seed: %v", err)
	}

	out := ExecuteTool(ws, ToolCall{Name: "grep", Arguments: map[string]any{"pattern": "func \\w+"}})
	if !out.Success || !strings.Contains(out.Detail, "src/a.go:2:") {
		t.Errorf("grep = %+v", out)
	}

	out = ExecuteTool(ws, ToolCall{Name: "glob", Arguments: map[string]any{"pattern": "**/*.go"}})
	if !out.Success || !strings.Contains(out.Detail, "src/a.go") {
		t.Errorf("glob = %+v", out)
	}

	out = ExecuteTool(ws, ToolCall{Name: "edit_file", Arguments: map[string]any{
		"path": "src/a.go", "old_text": "func main", "new_text": "func run",
	}})
	if !out.Success {
		t.Fatalf("edit failed: %+v", out)
	}
	body, err := ws.ReadRaw("src/a.go")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(body, "func run") {
		t.Errorf("the edit did not land: %q", body)
	}

	out = ExecuteTool(ws, ToolCall{Name: "subagent", Arguments: map[string]any{"prompt": "look"}})
	if out.Success {
		t.Error("the subagent must not run outside a live run")
	}
}

// A tool that is not on the allow-list fails closed.
func TestExecuteToolRefusesUnknownTools(t *testing.T) {
	ws := testWS(t)
	out := ExecuteTool(ws, ToolCall{Name: "run_shell", Arguments: map[string]any{"cmd": "rm -rf /"}})
	if out.Success {
		t.Fatal("an unknown tool must not run")
	}
	if !strings.Contains(out.Detail, "not available") {
		t.Errorf("detail = %q", out.Detail)
	}
}
