package mech

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// Streaming: text fragments reach the caller as they land (not one blob at
// the end), fragmented tool calls assemble whole, and a stream that dies
// mid-answer is never retried — the partial text is already on screen.

func sseServer(t *testing.T, body string, hits *int32, sawStream *bool) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits != nil {
			atomic.AddInt32(hits, 1)
		}
		if sawStream != nil {
			raw, _ := io.ReadAll(r.Body)
			*sawStream = strings.Contains(string(raw), `"stream":true`)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		for _, line := range strings.Split(strings.TrimRight(body, "\n"), "\n") {
			io.WriteString(w, line+"\n\n")
			fl.Flush()
		}
	}))
}

func TestStreamingDeltasArriveIncrementally(t *testing.T) {
	var sawStream bool
	srv := sseServer(t, `data: {"choices":[{"delta":{"content":"Hel"}}]}
data: {"choices":[{"delta":{"content":"lo"}}]}
data: [DONE]
`, nil, &sawStream)
	defer srv.Close()

	rt := testLiveRuntime(t, srv.Client())
	var pieces []string
	text, _, streamed, err := rt.postWithRetryDelta("s1", "t1", chatJobFor(srv), OpenRouter, make(chan struct{}), func(s string) {
		pieces = append(pieces, s)
	})
	if err != nil {
		t.Fatalf("streamed reply: %v", err)
	}
	if !streamed {
		t.Fatal("streamed = false, want true for an SSE reply")
	}
	if text != "Hello" {
		t.Fatalf("text = %q, want Hello", text)
	}
	if len(pieces) != 2 || pieces[0] != "Hel" || pieces[1] != "lo" {
		t.Fatalf("deltas = %v, want [Hel lo] forwarded live", pieces)
	}
	if !sawStream {
		t.Fatal("request body must carry stream:true for OpenAI-compatible jobs")
	}
}

func TestStreamingToolCallFragmentsAssemble(t *testing.T) {
	srv := sseServer(t, `data: {"choices":[{"delta":{"content":"","tool_calls":[{"index":0,"id":"call_9","function":{"name":"read_file","arguments":"{\"path\":"}}]}}]}
data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"a.txt\"}"}}]}}]}
data: [DONE]
`, nil, nil)
	defer srv.Close()

	rt := testLiveRuntime(t, srv.Client())
	_, calls, streamed, err := rt.postWithRetryDelta("s1", "t1", chatJobFor(srv), OpenRouter, make(chan struct{}), nil)
	if err != nil {
		t.Fatalf("streamed tool call: %v", err)
	}
	if !streamed || len(calls) != 1 {
		t.Fatalf("streamed=%v calls=%+v, want one assembled call", streamed, calls)
	}
	if calls[0].ID != "call_9" || calls[0].Name != "read_file" || calls[0].Arg("path") != "a.txt" {
		t.Fatalf("call = %+v, want read_file(a.txt) with its id", calls[0])
	}
}

func TestInterruptedStreamIsNotRetried(t *testing.T) {
	var hits int32
	srv := sseServer(t, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n", &hits, nil)
	defer srv.Close()

	rt := testLiveRuntime(t, srv.Client())
	var pieces []string
	_, _, _, err := rt.postWithRetryDelta("s1", "t1", chatJobFor(srv), OpenRouter, make(chan struct{}), func(s string) {
		pieces = append(pieces, s)
	})
	if err == nil {
		t.Fatal("a stream ending without [DONE] must fail, not silently succeed")
	}
	if !strings.Contains(err.Error(), "stream ended") {
		t.Fatalf("err = %v, want the interrupted-stream reason", err)
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("provider saw %d requests, want 1 (partial streams never retry)", got)
	}
	if len(pieces) != 1 || pieces[0] != "partial" {
		t.Fatalf("deltas = %v, want the one partial piece already shown", pieces)
	}
}

// A provider that ignores stream:true and answers plain JSON still works
// through the fallback, and reports streamed=false so the caller sends
// the text itself.
func TestPlainJSONFallbackWhenStreamIgnored(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"choices":[{"message":{"content":"buffered"}}]}`)
	}))
	defer srv.Close()

	rt := testLiveRuntime(t, srv.Client())
	text, _, streamed, err := rt.postWithRetryDelta("s1", "t1", chatJobFor(srv), OpenRouter, make(chan struct{}), nil)
	if err != nil || text != "buffered" || streamed {
		t.Fatalf("text=%q streamed=%v err=%v, want buffered/false/nil", text, streamed, err)
	}
}

// Anthropic and Gemini ask for their own streaming dialects.
func TestAnthropicJobRequestsStream(t *testing.T) {
	job := BuildJob(Anthropic, "https://x", "claude-test", EffortLow, ModeAsk, "hi", nil, nil)
	if !job.Stream {
		t.Fatal("anthropic job must mark Stream so postStream handles its SSE events")
	}
	body, err := json.Marshal(job.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"stream":true`) {
		t.Fatalf("anthropic body must carry stream:true: %s", body)
	}
}

func TestGeminiJobUsesStreamEndpoint(t *testing.T) {
	job := BuildJob(Gemini, "https://g/v1beta", "gemini-2.0-flash", EffortLow, ModeAsk, "hi", nil, nil)
	if !job.Stream {
		t.Fatal("gemini job must mark Stream so postStream handles its SSE chunks")
	}
	if !strings.HasSuffix(job.URL, ":streamGenerateContent?alt=sse") {
		t.Fatalf("gemini url = %q, want :streamGenerateContent?alt=sse", job.URL)
	}
}

func anthropicSSEBody() string {
	return strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","content":[]}}`,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"weigh "}}`,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"it"}}`,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":0}`,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Hel"}}`,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"lo"}}`,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":1}`,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_1","name":"read_file","input":{}}}`,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"path\":"}}`,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"\"a.txt\"}"}}`,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":2}`,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":12}}`,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
	}, "\n")
}

func TestAnthropicStreamingReasoningTextAndToolCalls(t *testing.T) {
	srv := sseServer(t, anthropicSSEBody(), nil, nil)
	defer srv.Close()

	rt := testLiveRuntime(t, srv.Client())
	job := BuildJob(Anthropic, srv.URL, "claude-test", EffortLow, ModeAsk, "hi", nil, nil)
	var order []string
	reply, err := rt.postWithRetryStream("s1", "t1", job, Anthropic, make(chan struct{}),
		func(s string) { order = append(order, "text:"+s) },
		func(s string) { order = append(order, "reason:"+s) })
	if err != nil {
		t.Fatalf("postWithRetryStream: %v", err)
	}
	if reply.text != "Hello" || reply.reasoning != "weigh it" {
		t.Fatalf("text=%q reasoning=%q", reply.text, reply.reasoning)
	}
	if !reply.streamed || !reply.reasoningStreamed {
		t.Fatalf("streamed=%v reasoningStreamed=%v, want both true", reply.streamed, reply.reasoningStreamed)
	}
	if len(reply.calls) != 1 {
		t.Fatalf("calls = %+v, want one tool_use", reply.calls)
	}
	c := reply.calls[0]
	if c.ID != "toolu_1" || c.Name != "read_file" || c.Arg("path") != "a.txt" {
		t.Fatalf("call = %+v, want read_file(a.txt) with toolu_1", c)
	}
	want := []string{"reason:weigh ", "reason:it", "text:Hel", "text:lo"}
	if strings.Join(order, "|") != strings.Join(want, "|") {
		t.Fatalf("order = %v, want %v", order, want)
	}
}

func TestAnthropicStreamInterruptedIsNotRetried(t *testing.T) {
	var hits int32
	body := strings.Join([]string{
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}`,
	}, "\n")
	srv := sseServer(t, body, &hits, nil)
	defer srv.Close()

	rt := testLiveRuntime(t, srv.Client())
	job := BuildJob(Anthropic, srv.URL, "claude-test", EffortLow, ModeAsk, "hi", nil, nil)
	_, err := rt.postWithRetryStream("s1", "t1", job, Anthropic, make(chan struct{}), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "stream ended") {
		t.Fatalf("err = %v, want stream-ended failure", err)
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("provider saw %d requests, want 1", got)
	}
}

func TestAnthropicStreamErrorEvent(t *testing.T) {
	body := strings.Join([]string{
		`event: error`,
		`data: {"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`,
	}, "\n")
	srv := sseServer(t, body, nil, nil)
	defer srv.Close()

	rt := testLiveRuntime(t, srv.Client())
	job := BuildJob(Anthropic, srv.URL, "claude-test", EffortLow, ModeAsk, "hi", nil, nil)
	_, err := rt.postWithRetryStream("s1", "t1", job, Anthropic, make(chan struct{}), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "Overloaded") {
		t.Fatalf("err = %v, want the stream error message", err)
	}
}

func TestAnthropicPlainJSONFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"content":[{"type":"thinking","thinking":"buffered thought"},{"type":"text","text":"buffered"}]}`)
	}))
	defer srv.Close()

	rt := testLiveRuntime(t, srv.Client())
	job := BuildJob(Anthropic, srv.URL, "claude-test", EffortLow, ModeAsk, "hi", nil, nil)
	var got []string
	reply, err := rt.postWithRetryStream("s1", "t1", job, Anthropic, make(chan struct{}),
		func(s string) { got = append(got, "text:"+s) },
		func(s string) { got = append(got, "reason:"+s) })
	if err != nil {
		t.Fatalf("postWithRetryStream: %v", err)
	}
	if reply.text != "buffered" || reply.reasoning != "buffered thought" {
		t.Fatalf("text=%q reasoning=%q", reply.text, reply.reasoning)
	}
	if reply.streamed || reply.reasoningStreamed || len(got) != 0 {
		t.Fatalf("streamed=%v reasoningStreamed=%v deltas=%v, want buffered with no live deltas",
			reply.streamed, reply.reasoningStreamed, got)
	}
}

func TestGeminiStreamingReasoningTextAndCalls(t *testing.T) {
	body := strings.Join([]string{
		`data: {"candidates":[{"content":{"parts":[{"text":"pondering ","thought":true}]}}]}`,
		`data: {"candidates":[{"content":{"parts":[{"text":"it","thought":true}]}}]}`,
		`data: {"candidates":[{"content":{"parts":[{"text":"Hi "}]}}]}`,
		`data: {"candidates":[{"content":{"parts":[{"text":"there"}]}}]}`,
		`data: {"candidates":[{"content":{"parts":[{"functionCall":{"name":"list_files","args":{}}}]},"finishReason":"STOP"}]}`,
	}, "\n")
	srv := sseServer(t, body, nil, nil)
	defer srv.Close()

	rt := testLiveRuntime(t, srv.Client())
	job := BuildJob(Gemini, srv.URL, "gemini-test", EffortLow, ModeAsk, "hi", nil, nil)
	var order []string
	reply, err := rt.postWithRetryStream("s1", "t1", job, Gemini, make(chan struct{}),
		func(s string) { order = append(order, "text:"+s) },
		func(s string) { order = append(order, "reason:"+s) })
	if err != nil {
		t.Fatalf("postWithRetryStream: %v", err)
	}
	if reply.text != "Hi there" || reply.reasoning != "pondering it" {
		t.Fatalf("text=%q reasoning=%q", reply.text, reply.reasoning)
	}
	if !reply.streamed || !reply.reasoningStreamed {
		t.Fatalf("streamed=%v reasoningStreamed=%v, want both true", reply.streamed, reply.reasoningStreamed)
	}
	if len(reply.calls) != 1 || reply.calls[0].ID != "gemini-0" || reply.calls[0].Name != "list_files" {
		t.Fatalf("calls = %+v, want gemini-0 list_files", reply.calls)
	}
	want := []string{"reason:pondering ", "reason:it", "text:Hi ", "text:there"}
	if strings.Join(order, "|") != strings.Join(want, "|") {
		t.Fatalf("order = %v, want %v", order, want)
	}
}

func TestGeminiStreamErrorChunk(t *testing.T) {
	body := `data: {"error":{"message":"quota exhausted"}}`
	srv := sseServer(t, body, nil, nil)
	defer srv.Close()

	rt := testLiveRuntime(t, srv.Client())
	job := BuildJob(Gemini, srv.URL, "gemini-test", EffortLow, ModeAsk, "hi", nil, nil)
	_, err := rt.postWithRetryStream("s1", "t1", job, Gemini, make(chan struct{}), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "quota exhausted") {
		t.Fatalf("err = %v, want the chunk error message", err)
	}
}
