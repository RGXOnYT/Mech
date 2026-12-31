package mech

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Tool-call repair. Providers and models disagree about the small details of
// a tool call: arguments may arrive as a JSON object or a JSON-encoded string,
// names and argument keys may be camelCased or borrowed from another harness,
// and some OpenAI-compatible gateways omit call ids. Each of those turned a
// call the model meant to make into a failed tool round (or a rejected next
// request). Normalising here keeps the executor strict about the workspace
// while being forgiving about the wire.

// toolNameAliases maps common names models use for the same action onto the
// canonical tool names in AllowedTools.
var toolNameAliases = map[string]string{
	"read":              "read_file",
	"readfile":          "read_file",
	"view_file":         "read_file",
	"multi_read_file":   "multi_read",
	"read_multiple":     "multi_read",
	"write":             "write_file",
	"writefile":         "write_file",
	"create_file":       "write_file",
	"save_file":         "write_file",
	"edit":              "edit_file",
	"editfile":          "edit_file",
	"replace_in_file":   "edit_file",
	"str_replace":       "edit_file",
	"multi_edit_file":   "multi_edit",
	"list":              "list_files",
	"ls":                "list_files",
	"list_dir":          "list_files",
	"directory":         "dir",
	"delete_files":      "mass_delete",
	"delete_file":       "mass_delete",
	"remove_file":       "mass_delete",
	"apply_patch":       "patch",
	"format":            "format_file",
	"find":              "glob",
	"find_files":        "glob",
	"ripgrep":           "grep",
	"search_files":      "grep",
	"shell":             "powershell",
	"ps":                "powershell",
	"pwsh":              "powershell",
	"bash":              "powershell",
	"run_command":       "powershell",
	"execute_command":   "powershell",
	"terminal":          "powershell",
	"command":           "cmd",
	"git_command":       "git",
	"clone":             "clone_repo",
	"web_search":        "websearch",
	"google":            "websearch",
	"fetch_url":         "fetch",
	"fetch_urls":        "fetch",
	"http":              "http_request",
	"run_code":          "execute_code",
	"eval":              "execute_code",
	"message":           "send_message",
	"ask_user":          "questionnaire",
	"ask":               "questionnaire",
	"delegate":          "subagent",
	"task":              "subagent",
	"image_gen":         "image_generate",
	"generate_image":    "image_generate",
	"tts":               "text_to_speech",
	"speak":             "text_to_speech",
	"capture_screen":    "screenshot",
	"screen_capture":    "screenshot",
	"symbols":           "lsp",
	"code_intelligence": "lsp",
}

// toolArgCanonical lists the canonical argument names each tool reads. Only
// tools listed here have their argument keys rewritten; MCP/plugin tools keep
// whatever schema their server declared.
var toolArgCanonical = map[string][]string{
	"read_file":      {"path", "offset", "limit"},
	"multi_read":     {"paths"},
	"write_file":     {"path", "content"},
	"edit_file":      {"path", "old_text", "new_text", "replace_all"},
	"multi_edit":     {"edits"},
	"_edit":          {"path", "old_text", "new_text", "replace_all"},
	"list_files":     {"path"},
	"dir":            {"path"},
	"mass_delete":    {"paths"},
	"search":         {"query", "path", "include"},
	"grep":           {"pattern", "path", "include", "ignore_case"},
	"glob":           {"pattern", "path"},
	"patch":          {"patch"},
	"format_file":    {"path"},
	"todo":           {"action", "text"},
	"questionnaire":  {"questions", "question", "header", "options", "multiple"},
	"remember":       {"text"},
	"memory":         {"target", "action", "text", "old_text"},
	"session_search": {"query", "limit"},
	"skill":          {"name"},
	"skill_manage":   {"action", "name", "mode", "prompt", "old_text", "new_text"},
	"subagent":       {"prompt", "write", "kind", "count"},
	"powershell":     {"command", "workdir", "timeout_seconds"},
	"cmd":            {"command", "workdir", "timeout_seconds"},
	"git":            {"command"},
	"clone_repo":     {"url", "dir"},
	"open_app":       {"name"},
	"close_app":      {"name"},
	"websearch":      {"query"},
	"fetch":          {"urls", "url"},
	"diagnostics":    {"path"},
	"execute_code":   {"language", "code", "timeout_seconds"},
	"send_message":   {"platform", "target", "text"},
	"cronjob":        {"action", "id", "name", "schedule", "prompt", "mode"},
	"image_generate": {"prompt", "path", "model", "size"},
	"text_to_speech": {"text", "path", "voice", "model", "format"},
	"browser":        {"action", "url", "selector", "text", "path"},
	"computer":       {"action", "x", "y", "dy", "text", "key", "path"},
	"lsp":            {"action", "path", "line", "column"},
	"screenshot":     {"path"},
	"draw":           {"mode", "path", "width", "height", "scale", "background", "palette", "grid", "pixels", "shapes", "text", "preview"},
	"process":        {"action", "command", "id"},
	"http_request":   {"method", "url", "headers", "body"},
}

// toolArgAliases maps normalised (lowercase, no separators) aliases to the
// canonical argument name. "path" style aliases are repeated per tool family
// rather than applied globally so tools with a `target` argument keep it.
var toolArgAliases = map[string]map[string]string{
	"read_file": {
		"filepath": "path", "file": "path", "filename": "path", "file_name": "path",
		"target_file": "path", "relative_path": "path", "rel_path": "path", "pathname": "path",
		"start": "offset", "start_line": "offset", "startline": "offset", "line": "offset", "from": "offset",
		"count": "limit", "lines": "limit", "max_lines": "limit", "maxlines": "limit", "num_lines": "limit",
	},
	"multi_read": {
		"path": "paths", "file": "paths", "files": "paths", "filepath": "paths", "file_path": "paths",
		"file_paths": "paths", "filepaths": "paths", "filenames": "paths", "paths_list": "paths",
	},
	"write_file": {
		"filepath": "path", "file": "path", "filename": "path", "file_name": "path",
		"target_file": "path", "relative_path": "path", "rel_path": "path",
		"contents": "content", "text": "content", "data": "content", "body": "content",
		"file_content": "content", "filecontent": "content", "source": "content",
	},
	"edit_file": {
		"filepath": "path", "file": "path", "filename": "path", "file_name": "path",
		"target_file": "path", "relative_path": "path", "rel_path": "path",
		"old_string": "old_text", "oldstring": "old_text", "old_str": "old_text", "oldstr": "old_text",
		"oldtext": "old_text", "old": "old_text", "search": "old_text", "find": "old_text",
		"new_string": "new_text", "newstring": "new_text", "new_str": "new_text", "newstr": "new_text",
		"newtext": "new_text", "new": "new_text", "replacement": "new_text", "replace_with": "new_text",
		"replaceall": "replace_all", "all": "replace_all",
	},
	"_edit": {
		"filepath": "path", "file": "path", "filename": "path", "file_name": "path",
		"old_string": "old_text", "oldstring": "old_text", "old_str": "old_text", "oldstr": "old_text",
		"oldtext": "old_text", "old": "old_text",
		"new_string": "new_text", "newstring": "new_text", "new_str": "new_text", "newstr": "new_text",
		"newtext": "new_text", "new": "new_text", "replacement": "new_text", "replace_with": "new_text",
		"replaceall": "replace_all",
	},
	"multi_edit": {
		"edit": "edits", "changes": "edits", "replacements": "edits", "operations": "edits",
	},
	"list_files": {
		"dir": "path", "directory": "path", "folder": "path", "subdir": "path", "root": "path", "filepath": "path",
	},
	"dir": {
		"directory": "path", "folder": "path", "subdir": "path", "root": "path", "filepath": "path",
	},
	"mass_delete": {
		"path": "paths", "file": "paths", "files": "paths", "filepath": "paths", "file_path": "paths",
		"file_paths": "paths", "filepaths": "paths", "targets": "paths",
	},
	"search": {
		"q": "query", "term": "query", "text": "query", "pattern": "query", "search_query": "query", "searchquery": "query",
		"dir": "path", "directory": "path", "folder": "path", "filepath": "path",
		"glob": "include", "filter": "include", "extensions": "include", "file_pattern": "include", "filepattern": "include",
	},
	"grep": {
		"query": "pattern", "regex": "pattern", "regexp": "pattern", "search": "pattern", "text": "pattern",
		"dir": "path", "directory": "path", "folder": "path", "filepath": "path",
		"glob": "include", "filter": "include", "extensions": "include", "file_pattern": "include",
		"ignorecase": "ignore_case", "case_insensitive": "ignore_case", "insensitive": "ignore_case",
	},
	"glob": {
		"query": "pattern", "match": "pattern", "file_pattern": "pattern", "glob": "pattern",
		"dir": "path", "directory": "path", "folder": "path", "filepath": "path",
	},
	"patch": {
		"diff": "patch", "unified_diff": "patch", "content": "patch", "text": "patch",
	},
	"format_file": {
		"filepath": "path", "file": "path", "filename": "path", "file_name": "path",
	},
	"diagnostics": {
		"filepath": "path", "file": "path", "filename": "path", "dir": "path", "directory": "path", "folder": "path",
	},
	"screenshot": {
		"filepath": "path", "file": "path", "filename": "path", "output": "path",
	},
	"todo": {
		"op": "action", "operation": "action", "item": "text", "task": "text", "content": "text",
	},
	"questionnaire": {
		"question": "questions", "prompt": "questions", "text": "questions", "message": "questions",
		"choices": "options", "multi": "multiple", "allow_multiple": "multiple",
	},
	"remember": {
		"fact": "text", "content": "text", "memory": "text", "note": "text",
	},
	"memory": {
		"op": "action", "operation": "action", "file": "target", "store": "target", "scope": "target",
		"old_string": "old_text", "oldstring": "old_text", "old_str": "old_text", "oldtext": "old_text",
	},
	"session_search": {
		"q": "query", "text": "query", "term": "query", "max_results": "limit", "count": "limit",
	},
	"skill": {
		"skill": "name", "id": "name", "skill_name": "name", "skillname": "name",
	},
	"skill_manage": {
		"op": "action", "operation": "action", "skill": "name", "skill_name": "name",
		"instructions": "prompt", "body": "prompt", "content": "prompt",
		"old_string": "old_text", "oldstring": "old_text", "old_str": "old_text",
		"new_string": "new_text", "newstring": "new_text", "new_str": "new_text",
	},
	"subagent": {
		"task": "prompt", "question": "prompt", "instruction": "prompt", "goal": "prompt", "description": "prompt",
		"allow_write": "write", "can_write": "write", "writable": "write",
		"type": "kind", "n": "count", "num": "count", "agents": "count",
	},
	"powershell": {
		"cmd": "command", "shell_command": "command", "script": "command", "line": "command",
		"cwd": "workdir", "working_directory": "workdir", "workingdir": "workdir", "dir": "workdir", "directory": "workdir",
		"timeout": "timeout_seconds", "timeout_secs": "timeout_seconds", "timeoutseconds": "timeout_seconds",
	},
	"cmd": {
		"cmd": "command", "shell_command": "command", "script": "command",
		"cwd": "workdir", "working_directory": "workdir", "workingdir": "workdir", "dir": "workdir", "directory": "workdir",
		"timeout": "timeout_seconds", "timeout_secs": "timeout_seconds", "timeoutseconds": "timeout_seconds",
	},
	"git": {
		"cmd": "command", "args": "command", "arguments": "command", "command_line": "command",
	},
	"clone_repo": {
		"repo": "url", "repository": "url", "repo_url": "url", "repository_url": "url", "link": "url",
		"directory": "dir", "folder": "dir", "name": "dir", "target_dir": "dir",
	},
	"open_app": {
		"app": "name", "application": "name", "program": "name",
	},
	"close_app": {
		"app": "name", "application": "name", "program": "name",
	},
	"websearch": {
		"q": "query", "search": "query", "term": "query", "text": "query",
	},
	"fetch": {
		"url": "urls", "link": "urls", "links": "urls", "uri": "urls", "uris": "urls",
	},
	"execute_code": {
		"lang": "language", "runtime": "language",
		"source": "code", "script": "code", "program": "code", "snippet": "code",
		"timeout": "timeout_seconds", "timeout_secs": "timeout_seconds",
	},
	"send_message": {
		"service": "platform",
		"chat_id": "target", "chatid": "target", "webhook": "target", "webhook_url": "target", "to": "target", "destination": "target",
		"message": "text", "content": "text", "body": "text",
	},
	"cronjob": {
		"op": "action", "operation": "action", "job_id": "id", "jobid": "id", "job_name": "name",
		"cron": "schedule", "when": "schedule", "task": "prompt", "instruction": "prompt", "skill": "mode",
	},
	"image_generate": {
		"text": "prompt", "description": "prompt", "task": "prompt",
		"filepath": "path", "file": "path", "filename": "path", "output": "path", "dimensions": "size",
	},
	"text_to_speech": {
		"input": "text", "message": "text", "content": "text",
		"filepath": "path", "file": "path", "filename": "path", "output": "path", "output_format": "format",
	},
	"browser": {
		"cmd": "action", "command": "action", "op": "action",
		"link": "url", "href": "url", "css": "selector", "element": "selector", "target": "selector",
		"value": "text", "input": "text", "filepath": "path", "file": "path", "filename": "path",
	},
	"computer": {
		"cmd": "action", "command": "action", "op": "action",
		"delta_y": "dy", "scroll": "dy", "filepath": "path", "file": "path", "filename": "path",
	},
	"lsp": {
		"cmd": "action", "command": "action", "method": "action",
		"filepath": "path", "file": "path", "filename": "path",
	},
	"draw": {
		"type": "mode", "format": "mode", "filepath": "path", "file": "path", "filename": "path", "output": "path",
		"bg": "background", "background_color": "background", "colors": "palette", "rows": "grid",
	},
	"process": {
		"op": "action", "operation": "action", "cmd": "command", "shell_command": "command",
		"process_id": "id", "pid": "id",
	},
	"http_request": {
		"verb": "method", "uri": "url", "endpoint": "url", "link": "url",
		"header": "headers", "data": "body", "payload": "body", "content": "body",
	},
}

// parseToolArguments decodes a tool-call argument payload from its many wire
// shapes: a JSON object, a JSON-encoded string of an object, a fenced code
// block around either, or an object with trailing commas. Unparseable input
// becomes nil arguments rather than failing the reply.
func parseToolArguments(raw string) map[string]any {
	s := strings.TrimSpace(strings.TrimPrefix(raw, "\ufeff"))
	if s == "" || s == "null" {
		return nil
	}
	if strings.HasPrefix(s, "```") {
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			s = s[i+1:]
		} else {
			s = strings.TrimPrefix(s, "```")
		}
		s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "```"))
	}
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		fixed, ok := fixTrailingCommas(s)
		if !ok || json.Unmarshal([]byte(fixed), &v) != nil {
			return nil
		}
	}
	// Unwrap string-encoded JSON, a few levels deep for double encoding.
	for depth := 0; depth < 4; depth++ {
		str, ok := v.(string)
		if !ok {
			break
		}
		str = strings.TrimSpace(str)
		if str == "" {
			return nil
		}
		var inner any
		if json.Unmarshal([]byte(str), &inner) != nil {
			return nil
		}
		v = inner
	}
	m, _ := v.(map[string]any)
	return m
}

// parseToolArgumentsRaw decodes an arguments field that may already be a JSON
// object/array or may be a JSON string containing one.
func parseToolArgumentsRaw(raw json.RawMessage) map[string]any {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return nil
	}
	if s[0] == '"' {
		var str string
		if json.Unmarshal(raw, &str) == nil {
			return parseToolArguments(str)
		}
	}
	return parseToolArguments(s)
}

// fixTrailingCommas removes commas directly before a closing brace/bracket,
// outside of strings. Models frequently emit `{"a":1,}`.
func fixTrailingCommas(s string) (string, bool) {
	var b strings.Builder
	b.Grow(len(s))
	inStr, esc, changed := false, false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr {
			b.WriteByte(c)
			if esc {
				esc = false
			} else if c == '\\' {
				esc = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
			b.WriteByte(c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(s) && (s[j] == ' ' || s[j] == '\t' || s[j] == '\r' || s[j] == '\n') {
				j++
			}
			if j < len(s) && (s[j] == '}' || s[j] == ']') {
				changed = true
				continue
			}
		}
		b.WriteByte(c)
	}
	return b.String(), changed
}

func normalizedKey(k string) string {
	k = strings.ToLower(strings.TrimSpace(k))
	repl := strings.NewReplacer("_", "", "-", "", " ", "")
	return repl.Replace(k)
}

// canonicalToolName trims a model-supplied tool name and maps well-known
// aliases/casing onto the canonical built-in name. Unknown (e.g. MCP) names
// are preserved so their server's exact spelling still matches.
func canonicalToolName(name string) string {
	n := strings.TrimSpace(name)
	if n == "" {
		return n
	}
	lower := strings.ToLower(n)
	lower = strings.ReplaceAll(lower, "-", "_")
	lower = strings.ReplaceAll(lower, " ", "_")
	if ToolAllowed(lower) {
		return lower
	}
	if alias, ok := toolNameAliases[lower]; ok {
		return alias
	}
	return n
}

// normalizeToolArgs canonicalises a single call's name and argument keys.
// Argument values are left alone except for nested multi_edit entries and
// fetch's single-url shorthand.
func normalizeToolCall(call ToolCall) ToolCall {
	call.Name = canonicalToolName(call.Name)
	call.Arguments = normalizeToolArgs(call.Name, call.Arguments)
	return call
}

func init() {
	// Alias keys are written readably with underscores; lookups strip
	// separators, so normalise the tables once at startup.
	for tool, m := range toolArgAliases {
		norm := make(map[string]string, len(m))
		for k, v := range m {
			norm[normalizedKey(k)] = v
		}
		toolArgAliases[tool] = norm
	}
}

func normalizeToolArgs(name string, args map[string]any) map[string]any {
	canon, ok := toolArgCanonical[name]
	if !ok || args == nil {
		return args
	}
	canonSet := make(map[string]bool, len(canon))
	for _, c := range canon {
		canonSet[c] = true
	}
	aliases := toolArgAliases[name]
	out := make(map[string]any, len(args))
	for k, v := range args {
		nk := strings.ToLower(strings.TrimSpace(k))
		switch {
		case canonSet[nk]:
			// already canonical
		case aliases[normalizedKey(k)] != "":
			nk = aliases[normalizedKey(k)]
		default:
			// keep unknown keys as-is; a tool may ignore them or report them
			nk = strings.TrimSpace(k)
		}
		if _, exists := out[nk]; !exists || (out[nk] == nil && v != nil) {
			out[nk] = v
		}
	}
	// Path-like arguments tolerate surrounding whitespace and quotes/backticks
	// that models sometimes wrap around a filename. Content/edit snippets are
	// deliberately not trimmed.
	for _, key := range []string{"path", "paths", "workdir", "dir", "include"} {
		if v, ok := out[key]; ok {
			out[key] = cleanPathArg(v)
		}
	}
	// fetch accepts a single URL under `url`; turn it into a one-element list
	// so commas inside the URL are not treated as separators.
	if name == "fetch" {
		raw, hasList := out["urls"]
		if single, ok := out["url"]; ok {
			if !hasList || raw == nil || raw == "" {
				raw, hasList = single, true
			}
			delete(out, "url")
		}
		if hasList {
			if s, isStr := raw.(string); isStr {
				s = strings.TrimSpace(s)
				if strings.HasPrefix(s, "[") {
					if list := parseStringListJSON(s); list != nil {
						out["urls"] = list
					} else {
						out["urls"] = []any{s}
					}
				} else if s != "" {
					out["urls"] = []any{s}
				} else {
					out["urls"] = []any{}
				}
			} else {
				out["urls"] = raw
			}
		}
	}
	// Normalise the nested edit objects of multi_edit (and tolerate a JSON
	// string or a single object where an array was requested).
	if name == "multi_edit" {
		if raw, ok := out["edits"]; ok {
			out["edits"] = normalizeEdits(raw)
		}
	}
	return out
}

func normalizeEdits(raw any) any {
	switch v := raw.(type) {
	case string:
		var parsed any
		if json.Unmarshal([]byte(strings.TrimSpace(v)), &parsed) == nil {
			return normalizeEdits(parsed)
		}
		return raw
	case map[string]any:
		return normalizeToolArgs("_edit", v)
	case []any:
		out := make([]any, 0, len(v))
		for _, item := range v {
			if m, ok := item.(map[string]any); ok {
				out = append(out, normalizeToolArgs("_edit", m))
			} else if s, ok := item.(string); ok {
				var parsed any
				if json.Unmarshal([]byte(strings.TrimSpace(s)), &parsed) == nil {
					out = append(out, normalizeEdits(parsed))
				} else {
					out = append(out, item)
				}
			} else {
				out = append(out, item)
			}
		}
		return out
	}
	return raw
}

func cleanPathArg(v any) any {
	clean := func(s string) string {
		s = strings.TrimSpace(s)
		if len(s) >= 2 {
			if (s[0] == '"' && s[len(s)-1] == '"') ||
				(s[0] == '\'' && s[len(s)-1] == '\'') ||
				(s[0] == '`' && s[len(s)-1] == '`') {
				s = strings.TrimSpace(s[1 : len(s)-1])
			}
		}
		return s
	}
	switch x := v.(type) {
	case string:
		return clean(x)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			if s, ok := item.(string); ok {
				out[i] = clean(s)
			} else {
				out[i] = item
			}
		}
		return out
	case []string:
		out := make([]string, len(x))
		for i, s := range x {
			out[i] = clean(s)
		}
		return out
	}
	return v
}

func parseStringListJSON(s string) []string {
	var list []string
	if json.Unmarshal([]byte(s), &list) != nil {
		return nil
	}
	return list
}

// normalizeToolCalls repairs a batch of calls and guarantees every call has a
// unique, non-empty id so the assistant echo and the tool results match.
func normalizeToolCalls(calls []ToolCall) []ToolCall {
	if len(calls) == 0 {
		return calls
	}
	out := make([]ToolCall, len(calls))
	seen := make(map[string]bool, len(calls))
	for i, c := range calls {
		c = normalizeToolCall(c)
		if strings.TrimSpace(c.ID) == "" {
			c.ID = fmt.Sprintf("call-%d", i)
		}
		if seen[c.ID] {
			base := c.ID
			for n := 1; ; n++ {
				candidate := fmt.Sprintf("%s-%d", base, n)
				if !seen[candidate] {
					c.ID = candidate
					break
				}
			}
		}
		seen[c.ID] = true
		out[i] = c
	}
	return out
}
