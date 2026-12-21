package mech

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The reasoning trace is parsed from every protocol shape providers use for
// it, and it never leaks into the visible answer.

func TestParseOpenAIReasoning(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"reasoning_content", `{"choices":[{"message":{"content":"answer","reasoning_content":"step one"}}]}`, "step one"},
		{"reasoning alias", `{"choices":[{"message":{"content":"answer","reasoning":"thought"}}]}`, "thought"},
		{"thinking alias", `{"choices":[{"message":{"content":"answer","thinking":"hmm"}}]}`, "hmm"},
		{"wrapped object", `{"choices":[{"message":{"content":"answer","reasoning":{"text":"wrapped"}}}]}`, "wrapped"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			text, reasoning, calls, ok := parseReplyFull(OpenAI, []byte(tc.body))
			if !ok || text != "answer" || reasoning != tc.want || len(calls) != 0 {
				t.Fatalf("got text=%q reasoning=%q calls=%v ok=%v, want answer / %q", text, reasoning, calls, ok, tc.want)
			}
		})
	}
}

func TestParseAnthropicThinking(t *testing.T) {
	body := []byte(`{"content":[
		{"type":"thinking","thinking":"pondering the fix"},
		{"type":"text","text":"the answer"}
	]}`)
	text, reasoning, _, ok := parseReplyFull(Anthropic, body)
	if !ok || text != "the answer" || reasoning != "pondering the fix" {
		t.Fatalf("got text=%q reasoning=%q ok=%v", text, reasoning, ok)
	}
}

func TestParseGeminiThought(t *testing.T) {
	body := []byte(`{"candidates":[{"content":{"parts":[
		{"text":"weighing options","thought":true},
		{"text":"the answer"}
	]}}]}`)
	text, reasoning, _, ok := parseReplyFull(Gemini, body)
	if !ok || text != "the answer" || reasoning != "weighing options" {
		t.Fatalf("got text=%q reasoning=%q ok=%v", text, reasoning, ok)
	}
}

// Streaming forwards reasoning fragments on their own callback, in order,
// even when one chunk carries both reasoning and answer text.
func TestStreamReasoningForwardedSeparately(t *testing.T) {
	body := strings.Join([]string{
		`data: {"choices":[{"delta":{"reasoning_content":"think ","content":"ans"}}]}`,
		`data: {"choices":[{"delta":{"reasoning":"more","content":"wer"}}]}`,
		`data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		`data: [DONE]`,
	}, "\n")
	srv := sseServer(t, body, nil, nil)
	defer srv.Close()

	rt := testLiveRuntime(t, srv.Client())
	var order []string
	reply, err := rt.postWithRetryStream("s1", "t1", chatJobFor(srv), OpenRouter, make(chan struct{}),
		func(s string) { order = append(order, "text:"+s) },
		func(s string) { order = append(order, "reason:"+s) })
	if err != nil {
		t.Fatalf("postWithRetryStream: %v", err)
	}
	if reply.text != "answer" {
		t.Fatalf("text = %q, want answer", reply.text)
	}
	if reply.reasoning != "think more" {
		t.Fatalf("reasoning = %q, want think more", reply.reasoning)
	}
	if !reply.streamed || !reply.reasoningStreamed {
		t.Fatalf("streamed=%v reasoningStreamed=%v, want both true", reply.streamed, reply.reasoningStreamed)
	}
	want := []string{"reason:think ", "text:ans", "reason:more", "text:wer"}
	if strings.Join(order, "|") != strings.Join(want, "|") {
		t.Fatalf("order = %v, want %v", order, want)
	}
}

// A provider that ignores stream:true and answers plain JSON still returns
// its reasoning; the caller then sends it as one piece (not streamed).
func TestBufferedFallbackReturnsReasoning(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"content":"answer","reasoning_content":"hidden thought"}}]}`)
	}))
	defer srv.Close()

	rt := testLiveRuntime(t, srv.Client())
	var streamedReasoning []string
	reply, err := rt.postWithRetryStream("s1", "t1", chatJobFor(srv), OpenRouter, make(chan struct{}), nil,
		func(s string) { streamedReasoning = append(streamedReasoning, s) })
	if err != nil {
		t.Fatalf("postWithRetryStream: %v", err)
	}
	if reply.reasoning != "hidden thought" || reply.reasoningStreamed || len(streamedReasoning) != 0 {
		t.Fatalf("reasoning=%q streamed=%v deltas=%v", reply.reasoning, reply.reasoningStreamed, streamedReasoning)
	}
	if reply.text != "answer" {
		t.Fatalf("text = %q, want answer", reply.text)
	}
}

// ApplyEvent keeps reasoning in its own row, merged across deltas and never
// mixed into the assistant's answer.
func TestApplyEventReasoningMergesAndStaysSeparate(t *testing.T) {
	useTempStore(t)
	a := NewApp(NewFakeRuntime(), nil, "proj")
	s := a.mgr.ActiveSession()
	if s == nil {
		t.Fatal("no active session")
	}
	sid := s.ID
	base := len(s.Transcript)

	a.ApplyEvent(Event{Kind: EvReasoningDelta, SessionID: sid, TaskID: "t1", Text: "first "})
	a.ApplyEvent(Event{Kind: EvReasoningDelta, SessionID: sid, TaskID: "t1", Text: "second"})
	a.ApplyEvent(Event{Kind: EvAssistantDelta, SessionID: sid, TaskID: "t1", Text: "answer"})
	a.ApplyEvent(Event{Kind: EvReasoningDelta, SessionID: sid, TaskID: "t1", Text: "round two"})

	rows := s.Transcript[base:]
	if len(rows) != 3 {
		t.Fatalf("got %d rows, want 3: %+v", len(rows), rows)
	}
	if rows[0].Kind != EntryReasoning || rows[0].Text != "first second" {
		t.Fatalf("row 0 = %+v, want merged reasoning", rows[0])
	}
	if rows[1].Kind != EntryAssistant || rows[1].Text != "answer" {
		t.Fatalf("row 1 = %+v, want assistant answer", rows[1])
	}
	if rows[2].Kind != EntryReasoning || rows[2].Text != "round two" {
		t.Fatalf("row 2 = %+v, want separate second reasoning", rows[2])
	}
	if got := entryKind(EntryReasoning); got != "reasoning" {
		t.Fatalf("entryKind(EntryReasoning) = %q, want reasoning", got)
	}
}

func TestTranscriptMarkdownIncludesReasoning(t *testing.T) {
	s := &Session{Title: "T", Transcript: []TranscriptEntry{
		{Kind: EntryReasoning, Text: "weighing options"},
		{Kind: EntryAssistant, Text: "done"},
	}}
	md := transcriptMarkdown(s)
	if !strings.Contains(md, "weighing options") || !strings.Contains(md, "Reasoning") {
		t.Fatalf("markdown missing reasoning:\n%s", md)
	}
}

// End to end: a run against a streaming provider emits reasoning deltas
// before the answer and never repeats the streamed fragments at the end.
func TestRunStreamsReasoningEvents(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		lines := []string{
			`data: {"choices":[{"delta":{"reasoning_content":"pondering "}}]}`,
			`data: {"choices":[{"delta":{"reasoning_content":"the question"}}]}`,
			`data: {"choices":[{"delta":{"content":"final "}}]}`,
			`data: {"choices":[{"delta":{"content":"answer"}}]}`,
			`data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`,
			`data: [DONE]`,
		}
		for _, l := range lines {
			io.WriteString(w, l+"\n\n")
			fl.Flush()
		}
	}))
	defer srv.Close()

	t.Setenv("MECH_BASE_URL", srv.URL)
	ws, err := NewWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rt, err := NewLiveRuntime(map[ProviderID]string{OpenAI: "stub-key"}, OpenAI, "stub-model", EffortLow, ws)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()

	sub := rt.Subscribe()
	sid := "s1"
	task, err := rt.StartRun(sid, "hi", ModeBuild, nil)
	if err != nil {
		t.Fatal(err)
	}

	var kinds []EventKind
	var reasoningText, assistantText string
	drain(t, sub, func(ev Event) {
		if ev.TaskID != task {
			return
		}
		switch ev.Kind {
		case EvReasoningDelta:
			kinds = append(kinds, ev.Kind)
			reasoningText += ev.Text
		case EvAssistantDelta:
			kinds = append(kinds, ev.Kind)
			assistantText += ev.Text
		}
	})

	if reasoningText != "pondering the question" {
		t.Fatalf("reasoning = %q", reasoningText)
	}
	if assistantText != "final answer" {
		t.Fatalf("assistant text = %q (reasoning must not leak into it)", assistantText)
	}
	if len(kinds) < 3 || kinds[0] != EvReasoningDelta {
		t.Fatalf("event order = %v, want reasoning before answer", kinds)
	}
	firstAssistant := -1
	for i, k := range kinds {
		if k == EvAssistantDelta {
			firstAssistant = i
			break
		}
	}
	if firstAssistant < 0 {
		t.Fatalf("no assistant delta in %v", kinds)
	}
	for i := 0; i < firstAssistant; i++ {
		if kinds[i] != EvReasoningDelta {
			t.Fatalf("event %d = %v before first assistant delta", i, kinds[i])
		}
	}
}
