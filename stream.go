package mech

// Streaming for every provider protocol. Replies arrive as server-sent
// events and assistant text (and reasoning) are forwarded to the transcript
// as they land instead of after the whole answer completes:
//
//   - OpenAI-compatible: `data: {chunk}` lines terminated by `data: [DONE]`.
//     Tool calls arrive fragmented by index and are assembled whole.
//   - Anthropic: `content_block_start` / `content_block_delta` events.
//     thinking_delta carries reasoning, text_delta the answer, and
//     input_json_delta assembles tool_use input; message_stop ends the stream.
//   - Gemini: streamGenerateContent?alt=sse, one JSON chunk per data line,
//     with thought parts, text parts and complete functionCall parts.
//
// postStream drives a streamReader for whichever protocol is in play, and
// falls back to parseReplyFull when a provider ignores stream:true.

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// streamReader is the per-protocol SSE accumulator postStream drives.
type streamReader interface {
	feed(payload string, onDelta, onReasoning func(string))
	finish(onDelta func(string))
	result() (text, reasoning string, calls []ToolCall)
	done() bool
	chunkCount() int
	errMessage() string
}

type streamToolAccum struct {
	id   string
	name string
	args strings.Builder
}

type streamAccum struct {
	text      strings.Builder
	reasoning strings.Builder
	tools     map[int]*streamToolAccum
	chunks    int
	errText   string
	// sawFinish records an OpenAI finish_reason chunk. Some compatible
	// gateways end the stream after it without sending `data: [DONE]`; the
	// reply is complete either way.
	sawFinish bool

	// DSML tool-call markup can arrive as ordinary content deltas, split
	// across chunk boundaries. pending holds the tail that might still be
	// the start of an opening or closing tag; inside a block, dsmlBuf
	// collects the raw markup until function_calls closes.
	pending   string
	inDSML    bool
	dsmlBuf   strings.Builder
	dsmlCalls []ToolCall
}

// feed folds one SSE payload into the accumulator, forwarding any text to
// onDelta and any reasoning trace to onReasoning immediately (nil suppresses
// live forwarding, e.g. subagents).
func (a *streamAccum) feed(payload string, onDelta, onReasoning func(string)) {
	var chunk struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Delta        struct {
				Content          json.RawMessage `json:"content"`
				ReasoningContent json.RawMessage `json:"reasoning_content"`
				Reasoning        json.RawMessage `json:"reasoning"`
				Thinking         json.RawMessage `json:"thinking"`
				ToolCalls        []struct {
					Index    *int   `json:"index"`
					ID       string `json:"id"`
					Function struct {
						Name      json.RawMessage `json:"name"`
						Arguments json.RawMessage `json:"arguments"`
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
		if ch.FinishReason != "" {
			a.sawFinish = true
		}
		a.reason(reasoningOf(ch.Delta.ReasoningContent, ch.Delta.Reasoning, ch.Delta.Thinking), onReasoning)
		if content := openAIContentText(ch.Delta.Content); content != "" {
			a.consume(content, onDelta)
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
			if id := strings.TrimSpace(tc.ID); id != "" {
				acc.id = id
			}
			if name := rawStringFragment(tc.Function.Name); name != "" {
				acc.name = mergeNameFragment(acc.name, name)
			}
			if frag := rawArgFragment(tc.Function.Arguments); frag != "" {
				// Some gateways repeat the complete argument object on every
				// chunk instead of streaming slices. If what we have is
				// already a complete JSON object and another object starts,
				// keep the newer complete one instead of concatenating two.
				cur := strings.TrimSpace(acc.args.String())
				next := strings.TrimSpace(frag)
				if cur != "" && json.Valid([]byte(cur)) && strings.HasPrefix(cur, "{") && strings.HasPrefix(next, "{") {
					acc.args.Reset()
					acc.args.WriteString(frag)
				} else {
					acc.args.WriteString(frag)
				}
			}
		}
	}
}

// mergeNameFragment combines a streamed function name. Spec-compliant
// providers send the whole name once; some send it in slices, and some repeat
// the whole name on every chunk. All three end up with one clean name.
func mergeNameFragment(have, next string) string {
	if have == "" {
		return next
	}
	if next == have || strings.HasPrefix(next, have) {
		return next
	}
	if strings.HasPrefix(have, next) {
		return have
	}
	return have + next
}

// rawStringFragment reads a string field that may arrive as a JSON string or
// (rarely) as a bare value.
func rawStringFragment(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return ""
	}
	var str string
	if json.Unmarshal(raw, &str) == nil {
		return str
	}
	return ""
}

// rawArgFragment reads a tool-call arguments fragment. Normally it is a JSON
// string containing a slice of JSON; a gateway may instead send the argument
// object directly, in which case its JSON text is kept as the fragment.
func rawArgFragment(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return ""
	}
	if s[0] == '"' {
		var str string
		if json.Unmarshal(raw, &str) == nil {
			return str
		}
	}
	return s
}

// consume accepts one content fragment, forwards the visible part to onDelta
// as soon as it is safe to show, and withholds only a suffix that could still
// grow into a DSML tag. Once a function_calls open tag is seen, everything up
// to its close tag is collected for parseDSMLBlock instead of being shown.
func (a *streamAccum) consume(s string, onDelta func(string)) {
	a.pending += s
	for {
		if a.inDSML {
			if i := strings.Index(a.pending, dsmlCallsClose); i >= 0 {
				a.dsmlBuf.WriteString(a.pending[:i])
				a.dsmlCalls = append(a.dsmlCalls, parseDSMLBlock(a.dsmlBuf.String())...)
				a.dsmlBuf.Reset()
				a.pending = a.pending[i+len(dsmlCallsClose):]
				a.inDSML = false
				continue
			}
			keep := partialSuffix(a.pending, dsmlCallsClose)
			a.dsmlBuf.WriteString(a.pending[:len(a.pending)-keep])
			a.pending = a.pending[len(a.pending)-keep:]
			return
		}
		if i := strings.Index(a.pending, dsmlCallsOpen); i >= 0 {
			pre := a.pending[:i]
			if a.text.Len() == 0 {
				pre = strings.TrimLeft(pre, " \t\r\n")
			}
			a.emit(pre, onDelta)
			a.pending = a.pending[i+len(dsmlCallsOpen):]
			a.inDSML = true
			a.dsmlBuf.Reset()
			continue
		}
		keep := partialSuffix(a.pending, dsmlCallsOpen)
		if n := len(a.pending) - keep; n > 0 {
			a.emit(a.pending[:n], onDelta)
			a.pending = a.pending[n:]
		}
		return
	}
}

// finish flushes text held back at end of stream. An unclosed DSML block is
// parsed for whatever calls are complete rather than printed as markup.
func (a *streamAccum) finish(onDelta func(string)) {
	if a.inDSML {
		a.dsmlCalls = append(a.dsmlCalls, parseDSMLBlock(a.dsmlBuf.String()+a.pending)...)
		a.dsmlBuf.Reset()
		a.pending = ""
		a.inDSML = false
	}
	if a.pending != "" {
		a.emit(a.pending, onDelta)
		a.pending = ""
	}
}

// reason appends one reasoning fragment and forwards it live.
func (a *streamAccum) reason(s string, onReasoning func(string)) {
	if s == "" {
		return
	}
	a.reasoning.WriteString(s)
	if onReasoning != nil {
		onReasoning(s)
	}
}

// emit appends visible text and forwards it live.
func (a *streamAccum) emit(s string, onDelta func(string)) {
	if s == "" {
		return
	}
	a.text.WriteString(s)
	if onDelta != nil {
		onDelta(s)
	}
}

// partialSuffix returns the length of the longest suffix of s that is a
// proper prefix of tag. That suffix must be held until the next chunk shows
// whether it completes the tag.
func partialSuffix(s, tag string) int {
	max := len(tag) - 1
	if len(s) < max {
		max = len(s)
	}
	for k := max; k > 0; k-- {
		if strings.HasSuffix(s, tag[:k]) {
			return k
		}
	}
	return 0
}

// calls returns the assembled tool calls in index order, followed by any
// DSML calls recovered from content. Unparseable argument JSON degrades to
// no arguments, matching parseOpenAI.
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
		args := parseToolArguments(acc.args.String())
		calls = append(calls, ToolCall{ID: acc.id, Name: acc.name, Arguments: args})
	}
	calls = normalizeToolCalls(calls)
	return append(calls, normalizeToolCalls(a.dsmlCalls)...)
}

func (a *streamAccum) done() bool         { return a.sawFinish } // [DONE] is handled by postStream
func (a *streamAccum) chunkCount() int    { return a.chunks }
func (a *streamAccum) errMessage() string { return a.errText }
func (a *streamAccum) result() (string, string, []ToolCall) {
	return strings.TrimSpace(a.text.String()), strings.TrimSpace(a.reasoning.String()), a.calls()
}

// anthropicBlock tracks one content block in Anthropic's streaming protocol.
// Text and thinking blocks forward deltas; tool_use blocks assemble their
// input from input_json_delta fragments.
type anthropicBlock struct {
	kind    string
	id      string
	name    string
	input   map[string]any
	args    strings.Builder
	hasArgs bool
}

// anthropicStream reads Anthropic's content-block SSE events. It reuses
// streamAccum for text/DSML filtering and reasoning accumulation.
type anthropicStream struct {
	streamAccum
	blocks  map[int]*anthropicBlock
	sawDone bool
	sawStop bool
}

func (a *anthropicStream) feed(payload string, onDelta, onReasoning func(string)) {
	var ev struct {
		Type         string `json:"type"`
		Index        int    `json:"index"`
		ContentBlock struct {
			Type     string         `json:"type"`
			Text     string         `json:"text"`
			Thinking string         `json:"thinking"`
			ID       string         `json:"id"`
			Name     string         `json:"name"`
			Input    map[string]any `json:"input"`
		} `json:"content_block"`
		Delta struct {
			Type        string `json:"type"`
			Text        string `json:"text"`
			Thinking    string `json:"thinking"`
			PartialJSON string `json:"partial_json"`
			StopReason  string `json:"stop_reason"`
		} `json:"delta"`
		Error *struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(payload), &ev) != nil {
		return
	}
	switch ev.Type {
	case "error":
		if ev.Error != nil && ev.Error.Message != "" {
			a.errText = ev.Error.Message
		}
		return
	case "ping":
		return
	}
	a.chunks++
	switch ev.Type {
	case "content_block_start":
		b := a.block(ev.Index)
		b.kind = ev.ContentBlock.Type
		b.id = ev.ContentBlock.ID
		b.name = ev.ContentBlock.Name
		if len(ev.ContentBlock.Input) > 0 {
			b.input = ev.ContentBlock.Input
		}
		if ev.ContentBlock.Type == "thinking" {
			a.reason(ev.ContentBlock.Thinking, onReasoning)
		} else if ev.ContentBlock.Text != "" {
			a.consume(ev.ContentBlock.Text, onDelta)
		}
	case "content_block_delta":
		b := a.block(ev.Index)
		d := ev.Delta
		kind := d.Type
		if kind == "" {
			kind = b.kind + "_delta"
		}
		switch kind {
		case "thinking_delta":
			a.reason(d.Thinking, onReasoning)
		case "text_delta":
			a.consume(d.Text, onDelta)
		case "input_json_delta":
			if d.PartialJSON != "" {
				b.args.WriteString(d.PartialJSON)
				b.hasArgs = true
			}
		}
	case "message_delta":
		if ev.Delta.StopReason != "" {
			a.sawStop = true
		}
	case "message_stop":
		a.sawDone = true
	}
}

func (a *anthropicStream) block(idx int) *anthropicBlock {
	if a.blocks == nil {
		a.blocks = map[int]*anthropicBlock{}
	}
	b := a.blocks[idx]
	if b == nil {
		b = &anthropicBlock{}
		a.blocks[idx] = b
	}
	return b
}

func (a *anthropicStream) done() bool { return a.sawDone || a.sawStop }

func (a *anthropicStream) calls() []ToolCall {
	idxs := make([]int, 0, len(a.blocks))
	for i, b := range a.blocks {
		if b.kind == "tool_use" && b.name != "" {
			idxs = append(idxs, i)
		}
	}
	sort.Ints(idxs)
	calls := make([]ToolCall, 0, len(idxs))
	for _, i := range idxs {
		b := a.blocks[i]
		var args map[string]any
		if b.hasArgs {
			args = parseToolArguments(b.args.String())
		} else if len(b.input) > 0 {
			args = b.input
		}
		// A missing id would orphan the tool_result echo, so mint one,
		// matching parseAnthropic.
		id := b.id
		if id == "" {
			id = fmt.Sprintf("anthropic-%d", i)
		}
		calls = append(calls, ToolCall{ID: id, Name: b.name, Arguments: args})
	}
	calls = normalizeToolCalls(calls)
	return append(calls, normalizeToolCalls(a.dsmlCalls)...)
}

func (a *anthropicStream) result() (string, string, []ToolCall) {
	return strings.TrimSpace(a.text.String()), strings.TrimSpace(a.reasoning.String()), a.calls()
}

// geminiStream reads streamGenerateContent?alt=sse chunks. Gemini sends
// complete functionCall parts alongside thought and text parts.
type geminiStream struct {
	streamAccum
	callsList []ToolCall
}

func (a *geminiStream) feed(payload string, onDelta, onReasoning func(string)) {
	var chunk struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text         string `json:"text"`
					Thought      bool   `json:"thought"`
					FunctionCall *struct {
						Name string         `json:"name"`
						Args map[string]any `json:"args"`
					} `json:"functionCall"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(payload), &chunk) != nil {
		return
	}
	if chunk.Error != nil && chunk.Error.Message != "" {
		a.errText = chunk.Error.Message
		return
	}
	a.chunks++
	for _, cand := range chunk.Candidates {
		for _, p := range cand.Content.Parts {
			if p.Thought {
				a.reason(p.Text, onReasoning)
				continue
			}
			if fc := p.FunctionCall; fc != nil && (fc.Name != "" || len(fc.Args) > 0) {
				if fc.Name != "" {
					// Gemini has no call ids; index them.
					a.callsList = append(a.callsList, ToolCall{
						ID:        fmt.Sprintf("gemini-%d", len(a.callsList)),
						Name:      fc.Name,
						Arguments: fc.Args,
					})
				} else if n := len(a.callsList); n > 0 && len(fc.Args) > 0 {
					// A continuation chunk carries only more args.
					last := &a.callsList[n-1]
					if last.Arguments == nil {
						last.Arguments = map[string]any{}
					}
					for k, v := range fc.Args {
						last.Arguments[k] = v
					}
				}
				continue
			}
			if p.Text != "" {
				a.consume(p.Text, onDelta)
			}
		}
	}
}

// done: Gemini's stream ends at EOF (no [DONE] sentinel); a scanner error is
// caught separately by postStream.
func (a *geminiStream) done() bool { return true }

func (a *geminiStream) calls() []ToolCall {
	return normalizeToolCalls(append(a.callsList, a.dsmlCalls...))
}

func (a *geminiStream) result() (string, string, []ToolCall) {
	return strings.TrimSpace(a.text.String()), strings.TrimSpace(a.reasoning.String()), a.calls()
}
