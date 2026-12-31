package mech

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseReplyOpenAIRepairsArgumentsAndIDs(t *testing.T) {
	body := []byte(`{"choices":[{"message":{"content":[{"type":"text","text":"on it"}],"tool_calls":[
		{"function":{"name":"Read-File","arguments":"{\"filePath\":\"a.go\",\"start_line\":\"2\"}"}},
		{"id":"call_2","function":{"name":"edit_file","arguments":"{\"path\":\"a.go\",\"old_string\":\"x\",\"new_string\":\"y\",}"}},
		{"id":"call_3","function":{"name":"write_file","arguments":"\"{\\\"file_path\\\":\\\"b.go\\\",\\\"contents\\\":\\\"hi\\\"}\""}}
	]}}]}`)
	text, calls, ok := parseReply(OpenAI, body)
	if !ok || text != "on it" {
		t.Fatalf("ok=%v text=%q, want ok/on it", ok, text)
	}
	if len(calls) != 3 {
		t.Fatalf("calls = %+v, want 3", calls)
	}
	if calls[0].ID == "" {
		t.Error("a missing provider id must be minted, not left empty")
	}
	if calls[0].Name != "read_file" || calls[0].Arg("path") != "a.go" || calls[0].IntArg("offset", 1) != 2 {
		t.Errorf("call[0] = %+v", calls[0])
	}
	if calls[1].Name != "edit_file" || calls[1].Arg("old_text") != "x" || calls[1].Arg("new_text") != "y" {
		t.Errorf("call[1] = %+v", calls[1])
	}
	if calls[2].Name != "write_file" || calls[2].Arg("path") != "b.go" || calls[2].Arg("content") != "hi" {
		t.Errorf("call[2] = %+v", calls[2])
	}
	if calls[0].ID == calls[1].ID || calls[1].ID == calls[2].ID {
		t.Errorf("minted ids collide: %q %q %q", calls[0].ID, calls[1].ID, calls[2].ID)
	}
}

func TestStreamedToolCallFinishesWithoutDoneAndRepairs(t *testing.T) {
	// finish_reason ends the stream even though the gateway never sends
	// [DONE]; the name is repeated on each chunk and args arrive as an object.
	srv := sseServer(t, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"read_file","arguments":{"filePath":"a.txt"}}}]}}]}
data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"read_file"}}]},"finish_reason":"tool_calls"}]}
`, nil, nil)
	defer srv.Close()

	rt := testLiveRuntime(t, srv.Client())
	_, calls, _, err := rt.postWithRetryDelta("s1", "t1", chatJobFor(srv), OpenRouter, make(chan struct{}), nil)
	if err != nil {
		t.Fatalf("stream ending at finish_reason: %v", err)
	}
	if len(calls) != 1 {
		t.Fatalf("calls = %+v, want 1", calls)
	}
	if calls[0].ID == "" || calls[0].Name != "read_file" || calls[0].Arg("path") != "a.txt" {
		t.Fatalf("repaired call = %+v", calls[0])
	}
}

func TestStreamedToolCallSplitNameAssembles(t *testing.T) {
	srv := sseServer(t, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"read_","arguments":"{\"path\":"}}]}}]}
data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"file","arguments":"\"a.txt\"}"}}]}}]}
data: [DONE]
`, nil, nil)
	defer srv.Close()

	rt := testLiveRuntime(t, srv.Client())
	_, calls, _, err := rt.postWithRetryDelta("s1", "t1", chatJobFor(srv), OpenRouter, make(chan struct{}), nil)
	if err != nil {
		t.Fatalf("streamed call: %v", err)
	}
	if len(calls) != 1 || calls[0].Name != "read_file" || calls[0].Arg("path") != "a.txt" {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestExecuteToolRepairsAliasesAndKeepsEditWhitespace(t *testing.T) {
	ws := testWS(t)
	if _, err := ws.WriteFile("note.txt", "alpha\n    indented\nomega\n"); err != nil {
		t.Fatal(err)
	}
	out := ExecuteTool(ws, ToolCall{Name: "read", Arguments: map[string]any{"file_path": `"note.txt"`}})
	if !out.Success || !strings.Contains(out.Detail, "indented") {
		t.Fatalf("read alias failed: %+v", out)
	}
	out = ExecuteTool(ws, ToolCall{Name: "edit", Arguments: map[string]any{
		"filePath":   "note.txt",
		"old_string": "    indented",
		"new_string": "  changed",
	}})
	if !out.Success {
		t.Fatalf("edit alias failed: %+v", out)
	}
	got, err := ws.ReadFile("note.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "  changed") || strings.Contains(got, "    changed") {
		t.Fatalf("edit did not preserve leading whitespace:\n%s", got)
	}

	edits, _ := json.Marshal([]map[string]any{{
		"file_path": "note.txt", "old_string": "  changed", "new_string": "    restored",
	}})
	out = ExecuteTool(ws, ToolCall{Name: "multi_edit", Arguments: map[string]any{"edits": string(edits)}})
	if !out.Success {
		t.Fatalf("multi_edit with JSON string and aliases failed: %+v", out)
	}
	got, _ = ws.ReadFile("note.txt")
	if !strings.Contains(got, "    restored") {
		t.Fatalf("multi_edit lost whitespace:\n%s", got)
	}
}

func TestEditFileAcceptsReadFileNumberedText(t *testing.T) {
	ws := testWS(t)
	if _, err := ws.WriteFile("main.go", "package main\n\nfunc main() {\n\tprintln(\"hi\")\n}\n"); err != nil {
		t.Fatal(err)
	}
	shown, err := ws.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	// A model copies lines straight out of read_file, prefixes included.
	numbered := "   3| func main() {\n   4| \tprintln(\"hi\")\n   5| }"
	out := ExecuteTool(ws, ToolCall{Name: "edit_file", Arguments: map[string]any{
		"path":     "main.go",
		"old_text": numbered,
		"new_text": "   3| func main() {\n   4| \tprintln(\"bye\")\n   5| }",
	}})
	if !out.Success {
		t.Fatalf("numbered edit failed: %+v (read output was %q)", out, shown)
	}
	got, err := os.ReadFile(filepath.Join(ws.Root(), "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), `println("bye")`) || strings.Contains(string(got), "|") {
		t.Fatalf("unexpected edited file:\n%s", got)
	}
}

func TestToolResultMessagesBatchPerProtocol(t *testing.T) {
	calls := []ToolCall{{ID: "c1", Name: "read_file"}, {ID: "c2", Name: "read_file"}}
	contents := []string{"one", "two"}

	anth := toolResultMessages(Anthropic, calls, contents)
	if len(anth) != 1 {
		t.Fatalf("anthropic messages = %d, want 1", len(anth))
	}
	msg := anth[0].(map[string]any)
	blocks := msg["content"].([]any)
	if len(blocks) != 2 {
		t.Fatalf("anthropic blocks = %d, want 2", len(blocks))
	}

	gem := toolResultMessages(Gemini, calls, contents)
	if len(gem) != 1 {
		t.Fatalf("gemini messages = %d, want 1", len(gem))
	}
	if parts := gem[0].(map[string]any)["parts"].([]any); len(parts) != 2 {
		t.Fatalf("gemini parts = %d, want 2", len(parts))
	}

	oa := toolResultMessages(OpenAI, calls, contents)
	if len(oa) != 2 {
		t.Fatalf("openai messages = %d, want 2", len(oa))
	}

	followups := []any{}
	followups = appendToolResult(followups, Anthropic, calls[0], "one")
	followups = appendToolResult(followups, Anthropic, calls[1], "two")
	if len(followups) != 1 {
		t.Fatalf("appendToolResult split anthropic results into %d messages", len(followups))
	}
}

func TestDSMLTruncatedParameterKeepsValue(t *testing.T) {
	content := "reading\n<｜DSML｜function_calls>\n" +
		`<｜DSML｜invoke name="read_file">` + "\n" +
		`<｜DSML｜parameter name="path" string="true">a.txt`
	text, calls := extractDSML(content)
	if strings.TrimSpace(text) != "reading" {
		t.Fatalf("text = %q", text)
	}
	if len(calls) != 1 || calls[0].Arg("path") != "a.txt" {
		t.Fatalf("calls = %+v, want one with path a.txt", calls)
	}
}
