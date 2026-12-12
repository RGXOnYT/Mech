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

// Anthropic jobs must not ask for a stream field they do not parse here.
func TestAnthropicJobDoesNotStream(t *testing.T) {
	job := BuildJob(Anthropic, "https://x", "claude-test", EffortLow, ModeAsk, "hi", nil, nil)
	if job.Stream {
		t.Fatal("anthropic job marked Stream; only OpenAI-compatible jobs stream")
	}
	body, err := json.Marshal(job.Body)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), `"stream"`) {
		t.Fatalf("anthropic body carries a stream field: %s", body)
	}
}
