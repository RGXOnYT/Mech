package mech

import (
	"encoding/json"
	"sort"
	"strings"
)

// Streaming for OpenAI-compatible providers: the reply arrives as server-
// sent events (`data: {chunk}` lines, terminated by `data: [DONE]`), and
// assistant text is forwarded to the transcript as it lands instead of
// after the whole answer completes. Tool calls arrive fragmented — the
// name in an early chunk, arguments dribbled across later ones — so they
// are accumulated by index and only handed to the run loop whole.
//
// Anthropic and Gemini keep the buffered request/response path: their
// streaming dialects (content-block deltas, streamGenerateContent) are
// different enough to deserve their own parsers rather than a forced fit.

type streamToolAccum struct {
	id   string
	name string
	args strings.Builder
}

type streamAccum struct {
	text    strings.Builder
	tools   map[int]*streamToolAccum
	chunks  int
	errText string
}

// feed folds one SSE payload into the accumulator, forwarding any text to
// onDelta immediately (nil suppresses live forwarding, e.g. subagents).
func (a *streamAccum) feed(payload string, onDelta func(string)) {
	var chunk struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
		Choices []struct {
			Delta struct {
				Content   string `json:"content"`
				ToolCalls []struct {
					Index    *int   `json:"index"`
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if json.Unmarshal([]byte(payload), &chunk) != nil {
		return
	}
	if chunk.Error != nil && chunk.Error.Message != "" {
		a.errText = chunk.Error.Message
		return
	}
	a.chunks++
	for _, ch := range chunk.Choices {
		if ch.Delta.Content != "" {
			a.text.WriteString(ch.Delta.Content)
			if onDelta != nil {
				onDelta(ch.Delta.Content)
			}
		}
		for i, tc := range ch.Delta.ToolCalls {
			idx := i
			if tc.Index != nil {
				idx = *tc.Index
			}
			acc := a.tools[idx]
			if acc == nil {
				acc = &streamToolAccum{}
				a.tools[idx] = acc
			}
			if tc.ID != "" {
				acc.id = tc.ID
			}
			if tc.Function.Name != "" {
				acc.name = tc.Function.Name
			}
			acc.args.WriteString(tc.Function.Arguments)
		}
	}
}

// calls returns the assembled tool calls in index order. Unparseable
// argument JSON degrades to no arguments, matching parseOpenAI.
func (a *streamAccum) calls() []ToolCall {
	idxs := make([]int, 0, len(a.tools))
	for i := range a.tools {
		idxs = append(idxs, i)
	}
	sort.Ints(idxs)
	calls := make([]ToolCall, 0, len(idxs))
	for _, i := range idxs {
		acc := a.tools[i]
		if acc.name == "" {
			continue
		}
		var args map[string]any
		if s := acc.args.String(); s != "" {
			_ = json.Unmarshal([]byte(s), &args)
		}
		calls = append(calls, ToolCall{ID: acc.id, Name: acc.name, Arguments: args})
	}
	return calls
}
