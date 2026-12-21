package mech

import (
	"encoding/json"
	"strings"
	"testing"
)

func openAIContentBody(t *testing.T, content string) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"choices": []any{map[string]any{
			"message": map[string]any{"role": "assistant", "content": content},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func sseContentBody(t *testing.T, chunks []string) string {
	t.Helper()
	var b strings.Builder
	for _, c := range chunks {
		payload, err := json.Marshal(map[string]any{
			"choices": []any{map[string]any{"delta": map[string]any{"content": c}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		b.WriteString("data: " + string(payload) + "\n")
	}
	b.WriteString("data: [DONE]\n")
	return b.String()
}

func TestParseReplyExtractsDSMLCalls(t *testing.T) {
	content := "Let me read those.\n\n" +
		"<｜DSML｜function_calls>\n" +
		"<｜DSML｜invoke name=\"read_file\">\n" +
		"<｜DSML｜parameter name=\"path\" string=\"true\">main.go</｜DSML｜parameter>\n" +
		"<｜DSML｜parameter name=\"limit\" string=\"false\">50</｜DSML｜parameter>\n" +
		"</｜DSML｜invoke>\n" +
		"<｜DSML｜invoke name=\"multi_read\">\n" +
		"<｜DSML｜parameter name=\"paths\" string=\"false\">[\"a.go\", \"b.go\"]</｜DSML｜parameter>\n" +
		"</｜DSML｜invoke>\n" +
		"</｜DSML｜function_calls>"

	text, calls, ok := parseReply(OpenAI, openAIContentBody(t, content))
	if !ok {
		t.Fatal("a DSML-only tool call must count as a usable reply")
	}
	if text != "Let me read those." {
		t.Fatalf("text = %q, want the prose with DSML stripped", text)
	}
	if len(calls) != 2 {
		t.Fatalf("calls = %+v, want 2", calls)
	}
	if calls[0].Name != "read_file" || calls[0].ID == "" {
		t.Fatalf("call[0] = %+v, want read_file with a minted id", calls[0])
	}
	if calls[0].Arg("path") != "main.go" || calls[0].IntArg("limit", 0) != 50 {
		t.Fatalf("call[0] args = %+v, want path=main.go limit=50", calls[0].Arguments)
	}
	if calls[1].Name != "multi_read" {
		t.Fatalf("call[1] = %+v, want multi_read", calls[1])
	}
	if got := calls[1].Strings("paths"); len(got) != 2 || got[0] != "a.go" || got[1] != "b.go" {
		t.Fatalf("call[1] paths = %v, want [a.go b.go]", got)
	}
	if calls[0].ID == calls[1].ID {
		t.Fatalf("two calls share id %q; tool results would collide", calls[0].ID)
	}
}

func TestParseReplyDSMLOnlyReplyHasNoText(t *testing.T) {
	content := "<｜DSML｜function_calls>\n<｜DSML｜invoke name=\"list_files\">\n</｜DSML｜invoke>\n</｜DSML｜function_calls>"
	text, calls, ok := parseReply(OpenAI, openAIContentBody(t, content))
	if !ok || text != "" || len(calls) != 1 || calls[0].Name != "list_files" {
		t.Fatalf("text=%q calls=%+v ok=%v, want one list_files call and no prose", text, calls, ok)
	}
}

func TestParseReplyExtractsDSMLFromAllProtocols(t *testing.T) {
	block := "<｜DSML｜function_calls><｜DSML｜invoke name=\"list_files\"></｜DSML｜invoke></｜DSML｜function_calls>"
	// Anthropic text block and Gemini part both carry the markup as text.
	anth, _ := json.Marshal(map[string]any{
		"content": []any{map[string]any{"type": "text", "text": block}},
	})
	text, calls, ok := parseReply(Anthropic, anth)
	if !ok || text != "" || len(calls) != 1 || calls[0].Name != "list_files" {
		t.Fatalf("anthropic: text=%q calls=%+v ok=%v", text, calls, ok)
	}
	gem, _ := json.Marshal(map[string]any{
		"candidates": []any{map[string]any{
			"content": map[string]any{"parts": []any{map[string]any{"text": block}}},
		}},
	})
	text, calls, ok = parseReply(Gemini, gem)
	if !ok || text != "" || len(calls) != 1 || calls[0].Name != "list_files" {
		t.Fatalf("gemini: text=%q calls=%+v ok=%v", text, calls, ok)
	}
}

func TestDSMLValueTypingAndWhitespace(t *testing.T) {
	block := "<｜DSML｜invoke name=\"write_file\">\n" +
		"<｜DSML｜parameter name=\"path\" string=\"true\">\n  out.go\n</｜DSML｜parameter>\n" +
		"<｜DSML｜parameter name=\"content\" string=\"true\">\npackage main\n\nfunc main() {}\n</｜DSML｜parameter>\n" +
		"<｜DSML｜parameter name=\"count\" string=\"true\">42</｜DSML｜parameter>\n" +
		"<｜DSML｜parameter name=\"limit\" string=\"false\">7</｜DSML｜parameter>\n" +
		"<｜DSML｜parameter name=\"replace_all\" string=\"false\">true</｜DSML｜parameter>\n" +
		"<｜DSML｜parameter name=\"meta\" string=\"false\">{\"k\":\"v\"}</｜DSML｜parameter>\n" +
		"<｜DSML｜parameter string=\"false\" name=\"items\">[1,2]</｜DSML｜parameter>\n" +
		"<｜DSML｜parameter name=\"n\">3</｜DSML｜parameter>\n" +
		"<｜DSML｜parameter name=\"name\">read</｜DSML｜parameter>\n" +
		"</｜DSML｜invoke>"
	calls := parseDSMLBlock(block)
	if len(calls) != 1 {
		t.Fatalf("calls = %+v, want 1", calls)
	}
	a := calls[0].Arguments
	if got, ok := a["path"].(string); !ok || got != "  out.go" {
		t.Fatalf("path = %#v, want pretty newlines trimmed but indentation kept", a["path"])
	}
	if got := a["content"]; got != "package main\n\nfunc main() {}" {
		t.Fatalf("content = %#v, want inner newlines preserved and edge newlines trimmed", got)
	}
	if got, ok := a["count"].(string); !ok || got != "42" {
		t.Fatalf("count = %#v, want string \"42\" for string=true", a["count"])
	}
	if got, ok := a["limit"].(float64); !ok || got != 7 {
		t.Fatalf("limit = %#v, want number 7", a["limit"])
	}
	if calls[0].BoolArg("replace_all", false) != true {
		t.Fatalf("replace_all = %#v, want true", a["replace_all"])
	}
	if m, ok := a["meta"].(map[string]any); !ok || m["k"] != "v" {
		t.Fatalf("meta = %#v, want object", a["meta"])
	}
	if list, ok := a["items"].([]any); !ok || len(list) != 2 {
		t.Fatalf("items = %#v, want array", a["items"])
	}
	if got, ok := a["n"].(float64); !ok || got != 3 {
		t.Fatalf("n = %#v, want guessed number 3", a["n"])
	}
	if got, ok := a["name"].(string); !ok || got != "read" {
		t.Fatalf("name = %#v, want plain string", a["name"])
	}
}

func TestDSMLBareInvokeAndTruncatedBlock(t *testing.T) {
	// No function_calls wrapper and no closing invoke tag: the call still runs.
	text, calls := extractDSML("Checking.\n<｜DSML｜invoke name=\"read_file\">\n<｜DSML｜parameter name=\"path\" string=\"true\">a.txt</｜DSML｜parameter>")
	if len(calls) != 1 || calls[0].Name != "read_file" || calls[0].Arg("path") != "a.txt" {
		t.Fatalf("calls = %+v, want read_file(a.txt)", calls)
	}
	if strings.TrimSpace(text) != "Checking." {
		t.Fatalf("text = %q, want prose without the invoke markup", text)
	}
}

func TestDSMLProseMentioningMarkupIsUntouched(t *testing.T) {
	content := "DSML wraps calls in <｜DSML｜function_calls> tags, then you write invoke blocks."
	text, calls, ok := parseReply(OpenAI, openAIContentBody(t, content))
	if !ok || text != content || len(calls) != 0 {
		t.Fatalf("text=%q calls=%+v ok=%v, want prose untouched with no calls", text, calls, ok)
	}
}

func TestStreamingDSMLCallsSplitAcrossChunks(t *testing.T) {
	body := sseContentBody(t, []string{
		"Working",
		" on it.\n\n<｜DS",
		"ML｜function_calls>\n<｜DSML｜invoke name=\"write_file\">\n",
		"<｜DSML｜parameter name=\"path\" string=\"true\">out.txt</｜DS",
		"ML｜parameter>\n<｜DSML｜parameter name=\"content\" string=\"true\">hi</｜DSML｜parameter>\n",
		"</｜DSML｜invoke>\n</｜DSML｜function_calls>",
		"\nDone.",
	})
	srv := sseServer(t, body, nil, nil)
	defer srv.Close()

	rt := testLiveRuntime(t, srv.Client())
	var deltas strings.Builder
	text, calls, streamed, err := rt.postWithRetryDelta("s1", "t1", chatJobFor(srv), OpenRouter, make(chan struct{}), func(s string) {
		deltas.WriteString(s)
	})
	if err != nil {
		t.Fatalf("streamed DSML reply: %v", err)
	}
	if !streamed {
		t.Fatal("streamed = false, want true for SSE reply")
	}
	if want := "Working on it.\n\n\nDone."; text != want {
		t.Fatalf("text = %q, want %q", text, want)
	}
	if got := deltas.String(); got != text {
		t.Fatalf("live deltas = %q, want visible text only (%q)", got, text)
	}
	if strings.Contains(deltas.String(), dsmlToken) || strings.Contains(deltas.String(), "function_calls") {
		t.Fatalf("DSML markup leaked into transcript deltas: %q", deltas.String())
	}
	if len(calls) != 1 {
		t.Fatalf("calls = %+v, want 1", calls)
	}
	c := calls[0]
	if c.Name != "write_file" || c.Arg("path") != "out.txt" || c.Arg("content") != "hi" || c.ID == "" {
		t.Fatalf("call = %+v, want write_file(out.txt, hi) with id", c)
	}
}

func TestStreamingUnclosedDSMLStillParsesCompleteCall(t *testing.T) {
	body := sseContentBody(t, []string{
		"<｜DSML｜function_calls>\n<｜DSML｜invoke name=\"list_files\">\n</｜DSML｜invoke>\n",
	})
	srv := sseServer(t, body, nil, nil)
	defer srv.Close()

	rt := testLiveRuntime(t, srv.Client())
	text, calls, _, err := rt.postWithRetryDelta("s1", "t1", chatJobFor(srv), OpenRouter, make(chan struct{}), nil)
	if err != nil {
		t.Fatalf("unclosed DSML block: %v", err)
	}
	if text != "" {
		t.Fatalf("text = %q, want empty", text)
	}
	if len(calls) != 1 || calls[0].Name != "list_files" {
		t.Fatalf("calls = %+v, want one list_files call", calls)
	}
}

func TestStreamingPlainTextWithAngleBracketsUnchanged(t *testing.T) {
	body := sseContentBody(t, []string{"a <", " b and ", "<html>"})
	srv := sseServer(t, body, nil, nil)
	defer srv.Close()

	rt := testLiveRuntime(t, srv.Client())
	text, calls, _, err := rt.postWithRetryDelta("s1", "t1", chatJobFor(srv), OpenRouter, make(chan struct{}), nil)
	if err != nil {
		t.Fatalf("plain text: %v", err)
	}
	if text != "a < b and <html>" || len(calls) != 0 {
		t.Fatalf("text=%q calls=%+v, want unchanged prose", text, calls)
	}
}
