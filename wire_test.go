package mech

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

func obj(t *testing.T, v any, path string) map[string]any {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("%s: not an object, got %T (%v)", path, v, v)
	}
	return m
}

func arr(t *testing.T, v any, path string) []any {
	t.Helper()
	a, ok := v.([]any)
	if !ok {
		t.Fatalf("%s: not an array, got %T (%v)", path, v, v)
	}
	return a
}

func str(t *testing.T, v any, path string) string {
	t.Helper()
	s, ok := v.(string)
	if !ok {
		t.Fatalf("%s: not a string, got %T (%v)", path, v, v)
	}
	return s
}

func turn(u, a string) Turn { return Turn{User: u, Assistant: a} }

var wireHistory = []Turn{turn("first", "answer one"), turn("second", "answer two")}

// The oldest turn must come before the newest, and the new prompt must be the
// last message — otherwise the model answers out of order or in a vacuum.
func TestHistoryReplaysOldestFirstBeforeNewPrompt(t *testing.T) {
	cases := []struct {
		name  string
		job   ChatJob
		field string
	}{
		{"openai", BuildJob(OpenAI, "https://x/v1", "m", EffortMedium, ModeAsk, "third", wireHistory, nil),
			"messages"},
		{"anthropic", BuildJob(Anthropic, "https://x/v1", "m", EffortMedium, ModeAsk, "third", wireHistory, nil),
			"messages"},
		{"gemini", BuildJob(Gemini, "https://x/v1beta", "m", EffortMedium, ModeAsk, "third", wireHistory, nil),
			"contents"},
	}
	// Gemini's assistant turn is "model", and its text sits in parts[0].text.
	// OpenAI leads with a system turn; the other two carry it on a side field.
	wantRoles := map[string][]string{
		"openai":    {"system", "user", "assistant", "user", "assistant", "user"},
		"anthropic": {"user", "assistant", "user", "assistant", "user"},
		"gemini":    {"user", "model", "user", "model", "user"},
	}
	wantText := []string{"first", "answer one", "second", "answer two", "third"}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msgs := arr(t, obj(t, tc.job.Body, "body")[tc.field], tc.field)
			roles := wantRoles[tc.name]
			if len(msgs) != len(roles) {
				t.Fatalf("want %d %s, got %d: %v", len(roles), tc.field, len(msgs), msgs)
			}
			// OpenAI's slot 0 is the system turn, so its conversation starts
			// one slot later; the others start at 0.
			skip := 0
			if tc.name == "openai" {
				skip = 1
			}
			for i, m := range msgs {
				got := obj(t, m, tc.field)
				if role := str(t, got["role"], "role"); role != roles[i] {
					t.Errorf("msg[%d] role = %q, want %q", i, role, roles[i])
				}
				if i < skip {
					continue // the system turn, covered by its own test
				}
				text := got["content"]
				if tc.name == "gemini" {
					text = obj(t, arr(t, got["parts"], "parts")[0], "part")["text"]
				}
				want := wantText[i-skip]
				if s := str(t, text, "text"); s != want {
					t.Errorf("msg[%d] text = %q, want %q", i, s, want)
				}
			}
		})
	}
}

// OpenAI leads with the system turn; the other two carry it on a side field.
func TestSystemPromptPlacement(t *testing.T) {
	oa := BuildJob(OpenAI, "https://x/v1", "m", EffortMedium, ModeBuild, "hi", nil, nil)
	msgs := arr(t, obj(t, oa.Body, "body")["messages"], "messages")
	if role := str(t, obj(t, msgs[0], "msg")["role"], "role"); role != "system" {
		t.Fatalf("openai msg[0] role = %q, want system", role)
	}
	for _, p := range []struct {
		preset ProviderID
		field  string
		key    string
	}{
		{OpenAI, "messages", "role"},
		{Anthropic, "system", "system"},
		{Gemini, "system_instruction", "system_instruction"},
	} {
		job := BuildJob(p.preset, "https://x", "m", EffortMedium, ModeBuild, "hi", nil, nil)
		body := obj(t, job.Body, "body")
		var sys string
		switch p.preset {
		case OpenAI:
			sys = str(t, obj(t, arr(t, body["messages"], "m")[0], "msg")["content"], "content")
		case Anthropic:
			sys = str(t, body["system"], "system")
		case Gemini:
			si := obj(t, body["system_instruction"], "system_instruction")
			sys = str(t, obj(t, arr(t, si["parts"], "parts")[0], "part")["text"], "text")
		}
		if !contains(sys, "Mech terminal workbench") {
			t.Errorf("%s: system prompt = %q, want it to name the workbench", p.preset, sys)
		}
	}
	// Build mode promises a pre-tool summary.
	build := systemPrompt(ModeBuild)
	if !contains(build, "1-2 sentences") {
		t.Errorf("build system prompt = %q, want a 1-2 sentence summary rule", build)
	}
}

// Every mode carries the same identity and the same scope rule, so a one-word
// probe cannot turn into a workspace sweep just because Build is selected.
func TestEveryModeCarriesTheMechPreamble(t *testing.T) {
	for _, m := range []Mode{ModeAsk, ModeBuild, ModePlan, ModeReview, ModeResearch} {
		sys := systemPrompt(m)
		if !strings.Contains(sys, "You are Mech") {
			t.Errorf("mode %v: prompt does not name the agent: %q", m, sys)
		}
		if !strings.Contains(sys, "greeting") || !strings.Contains(sys, "Do not list files") {
			t.Errorf("mode %v: prompt does not scope greetings: %q", m, sys)
		}
	}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }

// Advertising tools in Plan/Ask would be a promise the runtime never keeps:
// those modes never execute anything.
func TestToolSchemasOnlyInBuildMode(t *testing.T) {
	for _, p := range []ProviderID{OpenAI, Anthropic, Gemini, OpenRouter, Ollama} {
		build := obj(t, BuildJob(p, "https://x", "m", EffortMedium, ModeBuild, "go", nil, nil).Body, "build body")
		tools := arr(t, build["tools"], "tools")
		if len(tools) == 0 {
			t.Fatalf("%s: ModeBuild advertised no tools", p)
		}
		for _, mode := range []Mode{ModeAsk, ModePlan} {
			body := obj(t, BuildJob(p, "https://x", "m", EffortMedium, mode, "go", nil, nil).Body, "body")
			if _, ok := body["tools"]; ok {
				t.Errorf("%s in %s: tools advertised but mode never runs them", p, mode.Label())
			}
		}
	}

	// Each protocol's own shape.
	oa := obj(t, BuildJob(OpenAI, "https://x", "m", EffortMedium, ModeBuild, "go", nil, nil).Body, "body")
	fn := obj(t, obj(t, arr(t, oa["tools"], "tools")[0], "tool")["function"], "function")
	if str(t, fn["name"], "name") != "read_file" || fn["parameters"] == nil {
		t.Errorf("openai tool = %v, want a function-wrapped schema", fn)
	}
	if _, ok := obj(t, fn["parameters"], "params")["type"]; !ok {
		t.Errorf("openai parameters = %v, want a type", fn["parameters"])
	}

	an := obj(t, BuildJob(Anthropic, "https://x", "m", EffortMedium, ModeBuild, "go", nil, nil).Body, "body")
	anTool := obj(t, arr(t, an["tools"], "tools")[0], "tool")
	if anTool["function"] != nil || anTool["input_schema"] == nil || anTool["parameters"] != nil {
		t.Errorf("anthropic tool = %v, want name/input_schema and no function wrapper", anTool)
	}

	gm := obj(t, BuildJob(Gemini, "https://x", "m", EffortMedium, ModeBuild, "go", nil, nil).Body, "gemini body")
	decls := arr(t, obj(t, arr(t, gm["tools"], "tools")[0], "tool")["functionDeclarations"], "decls")
	if len(decls) != len(AllowedTools) {
		t.Errorf("gemini declarations = %v, want %d", decls, len(AllowedTools))
	}
}

// Every tool the runtime knows about must be advertised, in every shape.
func TestEveryAllowedToolIsAdvertised(t *testing.T) {
	want := map[string]bool{}
	for _, name := range AllowedTools {
		want[name] = false
	}
	for _, d := range toolDefs() {
		name := str(t, obj(t, toolFn(d), "fn")["name"], "name")
		if _, ok := want[name]; !ok {
			t.Errorf("unexpected tool %q", name)
			continue
		}
		want[name] = true
	}
	for name, seen := range want {
		if !seen {
			t.Errorf("tool %q missing from the advertised set", name)
		}
	}
}

// A subagent investigates; it must never be handed a way to change anything.
func TestSubagentJobAdvertisesOnlyReadOnlyTools(t *testing.T) {
	for _, p := range []ProviderID{OpenAI, Anthropic, Gemini} {
		body := obj(t, BuildSubagentJob(p, "https://x", "m", EffortMedium, "look around", nil, false, subagentSpecFor(""), "").Body, "body")
		var names []string
		switch p {
		case OpenAI:
			for _, d := range arr(t, body["tools"], "tools") {
				names = append(names, str(t, obj(t, obj(t, d, "tool")["function"], "fn")["name"], "name"))
			}
		case Anthropic:
			for _, d := range arr(t, body["tools"], "tools") {
				names = append(names, str(t, obj(t, d, "tool")["name"], "name"))
			}
		case Gemini:
			for _, d := range arr(t, obj(t, arr(t, body["tools"], "tools")[0], "tool")["functionDeclarations"], "decls") {
				names = append(names, str(t, obj(t, d, "decl")["name"], "name"))
			}
		}
		if len(names) != len(ReadOnlyTools) {
			t.Errorf("%s: subagent got %v, want %v", p, names, ReadOnlyTools)
		}
		for _, n := range names {
			if !ReadOnlyTool(n) {
				t.Errorf("%s: subagent was offered %q, which can change files", p, n)
			}
		}
		// The main run still offers the whole surface.
		main := obj(t, BuildJob(p, "https://x", "m", EffortMedium, ModeBuild, "go", nil, nil).Body, "body")
		if _, ok := main["tools"]; !ok {
			t.Errorf("%s: the main run lost its tools", p)
		}
	}
}

// A writing subagent gets the file tools, and still may not delegate again:
// nesting would let a run grow without the operator's say-so.
func TestWritingSubagentMayWriteButNotDelegate(t *testing.T) {
	body := obj(t, BuildSubagentJob(OpenAI, "https://x", "m", EffortMedium, "do it", nil, true, subagentSpecFor(""), "").Body, "body")
	var names []string
	for _, d := range arr(t, body["tools"], "tools") {
		names = append(names, str(t, obj(t, obj(t, d, "tool")["function"], "fn")["name"], "name"))
	}
	if len(names) != len(WriteTools) {
		t.Fatalf("writing subagent got %v, want %v", names, WriteTools)
	}
	for _, n := range names {
		if n == "write_file" || n == "edit_file" {
			continue
		}
		if n == "subagent" {
			t.Error("a subagent may not delegate again")
		}
	}
	if !SubagentTool("write_file", true) {
		t.Error("a writing subagent may write")
	}
	if SubagentTool("write_file", false) {
		t.Error("a read-only subagent may not write")
	}
	if SubagentTool("subagent", true) {
		t.Error("no subagent may delegate, writing or not")
	}
}

// The paging and editing arguments must reach the model, or the tools are
// advertised but unusable.
func TestToolSchemasCarryTheirArguments(t *testing.T) {
	byName := map[string]map[string]any{}
	for _, d := range toolDefs() {
		f := obj(t, toolFn(d), "fn")
		byName[str(t, f["name"], "name")] = obj(t, f["parameters"], "params")
	}
	for name, arg := range map[string][]string{
		"read_file": {"path", "offset", "limit"},
		"edit_file": {"path", "old_text", "new_text", "replace_all"},
		"search":    {"query", "path", "include"},
		"grep":      {"pattern", "path", "include", "ignore_case"},
		"glob":      {"pattern", "path"},
		"subagent":  {"prompt"},
	} {
		params, ok := byName[name]
		if !ok {
			t.Errorf("tool %q is not advertised", name)
			continue
		}
		props := obj(t, params["properties"], "properties")
		for _, a := range arg {
			if _, ok := props[a]; !ok {
				t.Errorf("tool %q does not advertise the %q argument", name, a)
			}
		}
	}
}

func TestParseReplyOpenAI(t *testing.T) {
	body := []byte(`{"choices":[{"message":{"content":" reading ","tool_calls":[
		{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a.go\"}"}},
		{"id":"call_2","type":"function","function":{"name":"search","arguments":"{\"query\":\"x\"}"}}]}}]}`)
	text, calls, ok := parseReply(OpenAI, body)
	if !ok || text != "reading" {
		t.Fatalf("ok=%v text=%q, want ok/\"reading\"", ok, text)
	}
	if len(calls) != 2 {
		t.Fatalf("calls = %v, want 2", calls)
	}
	if calls[0].ID != "call_1" || calls[0].Name != "read_file" || calls[0].Arg("path") != "a.go" {
		t.Errorf("call[0] = %+v", calls[0])
	}
	if calls[1].Arg("query") != "x" {
		t.Errorf("call[1] args = %v", calls[1].Arguments)
	}
}

func TestParseReplyAnthropic(t *testing.T) {
	body := []byte(`{"content":[
		{"type":"text","text":"looking"},
		{"type":"tool_use","id":"toolu_1","name":"write_file","input":{"path":"b.go","content":"x"}},
		{"type":"text","text":" now"}]}`)
	text, calls, ok := parseReply(Anthropic, body)
	if !ok || text != "looking now" {
		t.Fatalf("ok=%v text=%q, want joined text blocks", ok, text)
	}
	if len(calls) != 1 || calls[0].ID != "toolu_1" || calls[0].Name != "write_file" {
		t.Fatalf("calls = %v", calls)
	}
	if calls[0].Arg("path") != "b.go" || calls[0].Arg("content") != "x" {
		t.Errorf("call args = %v", calls[0].Arguments)
	}
}

func TestParseReplyGemini(t *testing.T) {
	body := []byte(`{"candidates":[{"content":{"parts":[
		{"text":"hi "},
		{"functionCall":{"name":"list_files","args":{"path":"src"}}},
		{"functionCall":{"name":"search","args":{"query":"y"}}},
		{"text":"there"}]}}]}`)
	text, calls, ok := parseReply(Gemini, body)
	if !ok || text != "hi there" {
		t.Fatalf("ok=%v text=%q, want joined text parts", ok, text)
	}
	if len(calls) != 2 {
		t.Fatalf("calls = %v, want 2", calls)
	}
	// Gemini sends no ids, so we synthesize stable ones.
	if calls[0].ID != "gemini-0" || calls[1].ID != "gemini-1" {
		t.Errorf("ids = %q,%q, want gemini-0,gemini-1", calls[0].ID, calls[1].ID)
	}
	if calls[0].Name != "list_files" || calls[0].Arg("path") != "src" || calls[1].Arg("query") != "y" {
		t.Errorf("calls = %+v / %+v", calls[0], calls[1])
	}
}

func TestParseReplyOllamaUsesOpenAIShape(t *testing.T) {
	_, _, ok := parseReply(Ollama, []byte(`{"choices":[{"message":{"content":"hey"}}]}`))
	if !ok {
		t.Fatal("ollama should parse with the OpenAI shape")
	}
}

func TestParseReplyRejectsUnusablePayloads(t *testing.T) {
	for _, body := range []string{
		`{}`,
		`{"choices":[]}`,
		`{"choices":[{"message":{"content":"   "}}]}`,
		`{"content":[]}`,
		`{"candidates":[{"content":{"parts":[]}}]}`,
		`{"error":{"message":"nope"}}`,
	} {
		for _, p := range []ProviderID{OpenAI, Anthropic, Gemini} {
			text, calls, ok := parseReply(p, []byte(body))
			if ok {
				t.Errorf("%s on %s: ok=true (%q, %v), want false", p, body, text, calls)
			}
		}
	}
}

func TestToolFollowupsAndResultShapes(t *testing.T) {
	calls := []ToolCall{{ID: "c1", Name: "read_file", Arguments: map[string]any{"path": "a.go"}}}

	// OpenAI: the assistant turn is echoed verbatim, with arguments as a
	// JSON *string*, then one tool message per result.
	fs := toolFollowups(OpenAI, "reading", calls)
	if len(fs) != 1 {
		t.Fatalf("openai followups = %v, want 1 message", fs)
	}
	echo := obj(t, fs[0], "echo")
	if str(t, echo["role"], "role") != "assistant" || str(t, echo["content"], "content") != "reading" {
		t.Errorf("echo = %v", echo)
	}
	inner := obj(t, obj(t, arr(t, echo["tool_calls"], "tool_calls")[0], "tc")["function"], "fn")
	if str(t, inner["arguments"], "arguments") != `{"path":"a.go"}` {
		t.Errorf("arguments = %v, want a JSON string", inner["arguments"])
	}
	res := obj(t, toolResultMessage(OpenAI, calls[0], "1: package main"), "result")
	if str(t, res["role"], "role") != "tool" || str(t, res["tool_call_id"], "id") != "c1" {
		t.Errorf("openai result = %v", res)
	}
	if str(t, res["content"], "content") != "1: package main" {
		t.Errorf("openai result content = %v", res["content"])
	}

	// Anthropic: content blocks, with input as an object.
	fs = toolFollowups(Anthropic, "reading", calls)
	blocks := arr(t, obj(t, fs[0], "echo")["content"], "content")
	if len(blocks) != 2 {
		t.Fatalf("anthropic blocks = %v, want text + tool_use", blocks)
	}
	use := obj(t, blocks[1], "tool_use")
	if str(t, use["type"], "type") != "tool_use" || str(t, use["id"], "id") != "c1" {
		t.Errorf("tool_use = %v", use)
	}
	if str(t, obj(t, use["input"], "input")["path"], "path") != "a.go" {
		t.Errorf("tool_use input = %v, want a decoded object", use["input"])
	}
	ar := obj(t, arr(t, obj(t, toolResultMessage(Anthropic, calls[0], "done"), "res")["content"], "content")[0], "block")
	if str(t, ar["type"], "type") != "tool_result" || str(t, ar["tool_use_id"], "id") != "c1" {
		t.Errorf("anthropic result = %v", ar)
	}

	// Gemini: role "model" with parts, and a functionResponse by name.
	fs = toolFollowups(Gemini, "reading", calls)
	gm := obj(t, fs[0], "model turn")
	if str(t, gm["role"], "role") != "model" {
		t.Errorf("gemini followup role = %v, want model", gm["role"])
	}
	fc := obj(t, obj(t, arr(t, gm["parts"], "parts")[1], "part")["functionCall"], "functionCall")
	if str(t, fc["name"], "name") != "read_file" || str(t, obj(t, fc["args"], "args")["path"], "path") != "a.go" {
		t.Errorf("gemini functionCall = %v", fc)
	}
	gr := obj(t, obj(t, arr(t, obj(t, toolResultMessage(Gemini, calls[0], "done"), "res")["parts"], "parts")[0], "part")["functionResponse"], "functionResponse")
	if str(t, gr["name"], "name") != "read_file" {
		t.Errorf("gemini response name = %v, want the tool name", gr["name"])
	}
	if str(t, obj(t, gr["response"], "response")["result"], "result") != "done" {
		t.Errorf("gemini response = %v", gr["response"])
	}
}

func TestToolFollowupsWithNoCallsIsEmpty(t *testing.T) {
	for _, p := range []ProviderID{OpenAI, Anthropic, Gemini} {
		if got := toolFollowups(p, "just prose", nil); len(got) != 0 {
			t.Errorf("%s: followups = %v, want none", p, got)
		}
	}
}

// Followups must survive the round trip: re-parsing the echoed assistant turn
// has to produce the same calls.
func TestFollowupsRoundTripBackIntoCalls(t *testing.T) {
	calls := []ToolCall{{ID: "c1", Name: "search", Arguments: map[string]any{"query": "needle"}}}
	text, _, ok := parseReply(OpenAI, []byte(`{"choices":[{"message":{"content":"searching"}}]}`))
	if !ok || text != "searching" {
		t.Fatalf("baseline reply = %q ok=%v", text, ok)
	}
	echo := toolFollowups(OpenAI, "searching", calls)
	// Feed the echoed assistant turn back as if it were the response.
	replayed, err := json.Marshal(echo[0])
	if err != nil {
		t.Fatalf("echo is not serialisable: %v", err)
	}
	_, again, ok := parseReply(OpenAI, []byte(`{"choices":[{"message":`+string(replayed)+`}]}`))
	if !ok || len(again) != 1 || again[0].Arg("query") != "needle" || again[0].ID != "c1" {
		t.Fatalf("round trip lost the call: ok=%v %+v", ok, again)
	}
}

// Garbage, wrong types and hostile shapes must degrade quietly: a provider
// that answers with junk is a failed run, not a crashed one.
func TestParseReplyNeverPanicsOnGarbage(t *testing.T) {
	garbage := [][]byte{
		nil,
		[]byte(""),
		[]byte("not json at all"),
		[]byte("{"),
		[]byte("[]"),
		[]byte("null"),
		[]byte(`{"choices":"wrong type"}`),
		[]byte(`{"choices":[{"message":{"content":["array not string"],"tool_calls":{"nope":1}}}]}`),
		[]byte(`{"choices":[{"message":{"tool_calls":[{"id":1,"function":{"arguments":42}}]}}]}`),
		[]byte(`{"choices":[{"message":{"tool_calls":[{"function":{"arguments":"{not json"}]}}]}`),
		[]byte(`{"content":"not an array"}`),
		[]byte(`{"content":[{"type":9}]}`),
		[]byte(`{"content":[{"type":"tool_use"},{"type":"tool_use","name":"x"}]}`),
		[]byte(`{"candidates":[{"content":{"parts":[{"functionCall":{}},{"text":"ok"}]}}]}`),
		[]byte(`{"candidates":[{"content":null}]}`),
		[]byte(`{"candidates":"wrong"}`),
		[]byte(string([]byte{0x00, 0x01, 0xff, 0xfe})),
	}
	for _, p := range []ProviderID{OpenAI, OpenRouter, Anthropic, Gemini, Ollama} {
		for i, g := range garbage {
			text, calls, ok := parseReply(p, g)
			if !ok && (text != "" || len(calls) != 0) {
				t.Errorf("%s garbage[%d]: ok=false but returned %q / %v", p, i, text, calls)
			}
			// Accessors must be safe on whatever came back.
			for _, c := range calls {
				c.Arg("path")
				c.StringArg("nope")
			}
		}
	}
}

func TestEffortMapsToEachProviderField(t *testing.T) {
	oa := obj(t, BuildJob(OpenAI, "https://x", "m", EffortHigh, ModeBuild, "go", nil, nil).Body, "body")
	if str(t, oa["reasoning_effort"], "reasoning_effort") != "high" {
		t.Errorf("openai reasoning_effort = %v", oa["reasoning_effort"])
	}
	// Ollama has no such knob, so it must be absent rather than wrong.
	if ol := obj(t, BuildJob(Ollama, "https://x", "m", EffortHigh, ModeBuild, "go", nil, nil).Body, "body"); ol["reasoning_effort"] != nil {
		t.Errorf("ollama should omit reasoning_effort, got %v", ol["reasoning_effort"])
	}

	an := obj(t, BuildJob(Anthropic, "https://x", "m", EffortHigh, ModeBuild, "go", nil, nil).Body, "body")
	think := obj(t, an["thinking"], "thinking")
	if str(t, think["type"], "type") != "enabled" {
		t.Errorf("anthropic thinking = %v", an["thinking"])
	}
	budget, ok := think["budget_tokens"].(int)
	if !ok || budget < 1024 {
		t.Errorf("anthropic budget_tokens = %v, want >= 1024", think["budget_tokens"])
	}
	if maxTok, _ := an["max_tokens"].(int); maxTok <= budget {
		t.Errorf("anthropic max_tokens %v must exceed budget_tokens %v", an["max_tokens"], budget)
	}
	// Low effort asks for no thinking at all.
	if lo := obj(t, BuildJob(Anthropic, "https://x", "m", EffortLow, ModeBuild, "go", nil, nil).Body, "body"); lo["thinking"] != nil {
		t.Errorf("anthropic low effort should omit thinking, got %v", lo["thinking"])
	}

	gm := obj(t, BuildJob(Gemini, "https://x", "m", EffortHigh, ModeBuild, "go", nil, nil).Body, "body")
	gen := obj(t, gm["generationConfig"], "generationConfig")
	if _, ok := obj(t, gen["thinkingConfig"], "thinkingConfig")["thinkingBudget"]; !ok {
		t.Errorf("gemini thinkingConfig = %v", gen["thinkingConfig"])
	}
}

func TestURLsAndHeaders(t *testing.T) {
	// A trailing slash must not double up.
	if u := BuildJob(OpenAI, "https://api.openai.com/v1/", "gpt-4o-mini", EffortMedium, ModeAsk, "hi", nil, nil).URL; u != "https://api.openai.com/v1/chat/completions" {
		t.Errorf("openai url = %q", u)
	}
	if u := BuildJob(Anthropic, "https://api.anthropic.com/v1", "c", EffortMedium, ModeAsk, "hi", nil, nil).URL; u != "https://api.anthropic.com/v1/messages" {
		t.Errorf("anthropic url = %q", u)
	}
	if u := BuildJob(Gemini, "https://g/v1beta", "gemini-2.0-flash", EffortMedium, ModeAsk, "hi", nil, nil).URL; u != "https://g/v1beta/models/gemini-2.0-flash:streamGenerateContent?alt=sse" {
		t.Errorf("gemini url = %q", u)
	}
	an := BuildJob(Anthropic, "https://x", "c", EffortMedium, ModeAsk, "hi", nil, nil)
	if an.Headers["anthropic-version"] != "2023-06-01" {
		t.Errorf("anthropic-version = %q", an.Headers["anthropic-version"])
	}
}

// Followups ride along at the end of the conversation, after the new prompt.
func TestFollowupsAppendAfterNewPrompt(t *testing.T) {
	fu := toolFollowups(OpenAI, "reading", []ToolCall{{ID: "c1", Name: "read_file", Arguments: map[string]any{"path": "a"}}})
	job := BuildJob(OpenAI, "https://x", "m", EffortMedium, ModeBuild, "new", wireHistory, fu)
	msgs := arr(t, obj(t, job.Body, "body")["messages"], "messages")
	// system + 4 history messages + new prompt + echo.
	if len(msgs) != 7 {
		t.Fatalf("messages = %d, want 7", len(msgs))
	}
	if s := str(t, obj(t, msgs[5], "msg")["content"], "content"); s != "new" {
		t.Errorf("msgs[5] = %q, want the new prompt", s)
	}
	if role := str(t, obj(t, msgs[6], "msg")["role"], "role"); role != "assistant" {
		t.Errorf("msgs[6] role = %q, want the echoed assistant turn", role)
	}
}

func TestHistoryWindowKeepsNewestAndDropsBlanks(t *testing.T) {
	long := make([]Turn, 20)
	for i := range long {
		long[i] = turn("u"+strconv.Itoa(i), "a"+strconv.Itoa(i))
	}
	job := BuildJob(OpenAI, "https://x", "m", EffortMedium, ModeAsk, "now", long, nil)
	msgs := arr(t, obj(t, job.Body, "body")["messages"], "messages")
	if want := 1 + MaxHistoryTurns*2 + 1; len(msgs) != want {
		t.Fatalf("messages = %d, want %d", len(msgs), want)
	}
	if s := str(t, obj(t, msgs[1], "msg")["content"], "content"); s != "u8" {
		t.Errorf("oldest kept = %q, want u8 (newest %d)", s, MaxHistoryTurns)
	}
	// ...system, u8..a19, now — so the last history pair is u19/a19.
	if s := str(t, obj(t, msgs[len(msgs)-3], "msg")["content"], "content"); s != "u19" {
		t.Errorf("newest kept = %q, want u19", s)
	}

	blank := []Turn{turn("u", "  "), turn("  ", "  "), turn("v", "w")}
	msgs = arr(t, obj(t, BuildJob(OpenAI, "https://x", "m", EffortMedium, ModeAsk, "now", blank, nil).Body, "body")["messages"], "messages")
	if len(msgs) != 5 { // system + u + v + w + now; the all-blank turn is gone
		t.Fatalf("blank turns were kept: %v", msgs)
	}
}
