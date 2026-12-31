// dsml.go understands DeepSeek's DSML tool-call markup.
//
// DeepSeek models emit tool calls as text in an XML-ish dialect instead of
// OpenAI's structured tool_calls field:
//
//	<｜DSML｜function_calls>
//	<｜DSML｜invoke name="read_file">
//	<｜DSML｜parameter name="path" string="true">main.go</｜DSML｜parameter>
//	</｜DSML｜invoke>
//	</｜DSML｜function_calls>
//
// A self-hosted or third-party OpenAI-compatible endpoint often passes that
// markup through as plain content. Parsing it here turns the markup back into
// ToolCalls and keeps the syntax out of the transcript. The parser is
// deliberately more forgiving than DeepSeek's reference encoder: whitespace
// and newlines around tags and values are tolerated, attribute order does not
// matter, and a missing string="true|false" flag is guessed from the value.
package mech

import (
	"encoding/json"
	"strings"
)

// The fullwidth bars are U+FF5C, matching DeepSeek's tokenizer. The tags are
// built from one token constant so a future rename is a single edit.
const (
	dsmlToken       = "｜DSML｜"
	dsmlCallsOpen   = "<" + dsmlToken + "function_calls>"
	dsmlCallsClose  = "</" + dsmlToken + "function_calls>"
	dsmlInvokeOpen  = "<" + dsmlToken + "invoke"
	dsmlInvokeClose = "</" + dsmlToken + "invoke>"
	dsmlParamOpen   = "<" + dsmlToken + "parameter"
	dsmlParamClose  = "</" + dsmlToken + "parameter>"
)

// extractDSML splits DSML tool-call blocks out of assistant text. Prose
// outside the blocks survives; the blocks become ToolCalls. Text with no
// parseable call is returned unchanged so an explanation of the DSML syntax
// in a normal answer is not mangled.
func extractDSML(text string) (string, []ToolCall) {
	if !strings.Contains(text, dsmlToken) {
		return text, nil
	}
	var visible strings.Builder
	var calls []ToolCall
	rest := text
	for {
		i := strings.Index(rest, dsmlCallsOpen)
		if i < 0 {
			break
		}
		visible.WriteString(rest[:i])
		rest = rest[i+len(dsmlCallsOpen):]
		end := strings.Index(rest, dsmlCallsClose)
		block := rest
		if end >= 0 {
			block = rest[:end]
			rest = rest[end+len(dsmlCallsClose):]
		} else {
			rest = ""
		}
		calls = append(calls, parseDSMLBlock(block)...)
		if end < 0 {
			break
		}
	}
	// Some models drop the function_calls wrapper and emit invoke blocks
	// straight away; parse those rather than leaking the markup.
	if i := strings.Index(rest, dsmlInvokeOpen); i >= 0 {
		visible.WriteString(rest[:i])
		calls = append(calls, parseDSMLBlock(rest[i:])...)
	} else {
		visible.WriteString(rest)
	}
	if len(calls) == 0 {
		return text, nil
	}
	return visible.String(), calls
}

// parseDSMLBlock turns the inside of a function_calls block (or a bare run
// of invoke blocks) into ToolCalls. A missing closing tag is tolerated so a
// reply truncated right after the last parameter still runs what it asked for.
func parseDSMLBlock(block string) []ToolCall {
	var calls []ToolCall
	rest := block
	for {
		i := strings.Index(rest, dsmlInvokeOpen)
		if i < 0 {
			break
		}
		rest = rest[i+len(dsmlInvokeOpen):]
		gt := strings.IndexByte(rest, '>')
		if gt < 0 {
			break
		}
		attrs := parseDSMLAttrs(rest[:gt])
		rest = rest[gt+1:]
		end := strings.Index(rest, dsmlInvokeClose)
		body := rest
		if end >= 0 {
			body = rest[:end]
			rest = rest[end+len(dsmlInvokeClose):]
		} else {
			rest = ""
		}
		name := strings.TrimSpace(attrs["name"])
		if name == "" {
			continue
		}
		calls = append(calls, ToolCall{
			ID:        "call_" + NewID(),
			Name:      name,
			Arguments: parseDSMLArgs(body),
		})
	}
	return calls
}

// parseDSMLArgs reads the parameter tags inside one invoke block.
func parseDSMLArgs(body string) map[string]any {
	var args map[string]any
	rest := body
	for {
		i := strings.Index(rest, dsmlParamOpen)
		if i < 0 {
			break
		}
		rest = rest[i+len(dsmlParamOpen):]
		gt := strings.IndexByte(rest, '>')
		if gt < 0 {
			break
		}
		attrs := parseDSMLAttrs(rest[:gt])
		rest = rest[gt+1:]
		end := strings.Index(rest, dsmlParamClose)
		var raw string
		if end < 0 {
			// Truncated reply: keep whatever value arrived after the open tag.
			raw = rest
			rest = ""
		} else {
			raw = rest[:end]
			rest = rest[end+len(dsmlParamClose):]
		}
		name := strings.TrimSpace(attrs["name"])
		if name == "" {
			continue
		}
		if args == nil {
			args = map[string]any{}
		}
		args[name] = dsmlValue(raw, attrs["string"])
	}
	return args
}

// dsmlValue decodes one parameter value. string="true" keeps the text as-is
// (after trimming pretty-printing newlines around it); string="false" carries
// a JSON literal such as a number, boolean, array or object. With no flag the
// value is parsed as JSON when it looks like one, otherwise kept as a string.
func dsmlValue(raw, kind string) any {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "true":
		return trimDSMLNewlines(raw)
	case "false":
		if v, ok := tryDSMLLiteral(raw); ok {
			return v
		}
		return strings.TrimSpace(raw)
	}
	if v, ok := tryDSMLLiteral(raw); ok {
		return v
	}
	return trimDSMLNewlines(raw)
}

// tryDSMLLiteral parses raw as one JSON value when its first non-space byte
// could begin one. Anything else is left to the caller as a plain string.
func tryDSMLLiteral(raw string) (any, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, false
	}
	c := s[0]
	isNum := c == '-' || (c >= '0' && c <= '9')
	isLiteral := c == '{' || c == '[' || c == '"' || c == 't' || c == 'f' || c == 'n'
	if !isNum && !isLiteral {
		return nil, false
	}
	var v any
	if json.Unmarshal([]byte(s), &v) != nil {
		return nil, false
	}
	return v, true
}

// trimDSMLNewlines strips newlines a model put between a parameter tag and a
// value while pretty-printing. Spaces and tabs are never touched: leading
// indentation is real content in code.
func trimDSMLNewlines(raw string) string {
	return strings.Trim(raw, "\r\n")
}

// parseDSMLAttrs reads key="value" (or key='value', or unquoted) attributes
// from the inside of an opening tag. It never fails: unknown junk is skipped.
func parseDSMLAttrs(s string) map[string]string {
	out := map[string]string{}
	i := 0
	skipSpace := func() {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n') {
			i++
		}
	}
	for i < len(s) {
		skipSpace()
		if i >= len(s) {
			break
		}
		if s[i] == '/' { // self-closing slash before '>'
			i++
			continue
		}
		start := i
		for i < len(s) && s[i] != '=' && s[i] != ' ' && s[i] != '\t' && s[i] != '\r' && s[i] != '\n' && s[i] != '/' {
			i++
		}
		key := strings.TrimSpace(s[start:i])
		skipSpace()
		if i >= len(s) || s[i] != '=' {
			continue
		}
		i++
		skipSpace()
		if i >= len(s) {
			break
		}
		if q := s[i]; q == '"' || q == '\'' {
			i++
			vs := i
			for i < len(s) && s[i] != q {
				i++
			}
			if key != "" {
				out[key] = s[vs:i]
			}
			if i < len(s) {
				i++
			}
			continue
		}
		vs := i
		for i < len(s) && s[i] != ' ' && s[i] != '\t' && s[i] != '\r' && s[i] != '\n' {
			i++
		}
		if key != "" {
			out[key] = s[vs:i]
		}
	}
	return out
}
