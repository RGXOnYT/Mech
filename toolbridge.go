package mech

import (
	"encoding/json"
	"fmt"
	"strings"
)

// This file bridges a model-requested ToolCall to the Workspace sandbox.
//
// It is deliberately separate from tools.go: that file is pure filesystem
// work with no knowledge of providers, and this one knows about neither the
// wire format nor the UI. Nothing here decides WHETHER to run a tool — the
// approval gate in the runtime does that.

// AllowedTools is the fixed tool surface offered to models. Anything not in
// here fails closed rather than reaching the filesystem.
var AllowedTools = []string{
	// files
	"read_file", "multi_read", "write_file", "edit_file", "multi_edit",
	"list_files", "dir", "mass_delete", "patch", "format_file",
	// find
	"search", "grep", "glob",
	// the agent's own bookkeeping
	"todo", "questionnaire", "remember",
	// delegation
	"subagent",
	// the machine
	"powershell", "cmd", "git", "clone_repo", "open_app", "close_app", "process",
	// the web and the screen
	"websearch", "fetch", "http_request", "screenshot",
}

// ReadOnlyTools are the tools a subagent may call. A subagent investigates:
// it never changes anything, and it never nests another subagent.
var ReadOnlyTools = []string{"read_file", "list_files", "search", "grep", "glob"}

// WriteTools are the tools a subagent may call when the operator approved a
// subagent that writes. It still may not delegate again: no nesting.
var WriteTools = []string{"read_file", "write_file", "edit_file", "list_files", "search", "grep", "glob"}

// ToolAllowed reports whether a tool name is on the allow-list.
func ToolAllowed(name string) bool {
	for _, t := range AllowedTools {
		if t == name {
			return true
		}
	}
	return false
}

// ReadOnlyTool reports whether a tool is one a subagent may run.
func ReadOnlyTool(name string) bool {
	for _, t := range ReadOnlyTools {
		if t == name {
			return true
		}
	}
	return false
}

// SubagentTool reports whether a subagent may run a tool: reads always, writes
// only when the operator approved a writing subagent.
func SubagentTool(name string, write bool) bool {
	if ReadOnlyTool(name) {
		return true
	}
	if !write {
		return false
	}
	for _, t := range WriteTools {
		if t == name {
			return true
		}
	}
	return false
}

// subagentPrompt reads the subagent's task out of a call.
//
// The schema says "prompt", but models reach for other words — "task",
// "question", "instruction" — and a delegation with no task is no delegation
// at all. The aliases are read in order and the first one that carries text
// wins.
func subagentPrompt(call ToolCall) string {
	for _, name := range []string{"prompt", "task", "question", "instruction", "goal", "description"} {
		if v := strings.TrimSpace(call.Arg(name)); v != "" {
			return v
		}
	}
	return ""
}

// DescribeTool renders a one-line, human-readable summary of what a call will
// do, so the operator can approve or deny it without opening the payload.
func DescribeTool(call ToolCall) string {
	switch call.Name {
	case "read_file":
		path := call.Arg("path")
		if path == "" {
			return "read (no path)"
		}
		if off := call.IntArg("offset", 1); off > 1 {
			return fmt.Sprintf("read %s (from line %d)", path, off)
		}
		return "read " + path
	case "write_file":
		path := call.Arg("path")
		if path == "" {
			return "write (no path)"
		}
		return fmt.Sprintf("write %s (%d bytes)", path, len(call.Arg("content")))
	case "edit_file":
		path := call.Arg("path")
		if path == "" {
			return "edit (no path)"
		}
		if call.BoolArg("replace_all", false) {
			return fmt.Sprintf("edit %s (every match)", path)
		}
		return "edit " + path
	case "list_files":
		if p := call.Arg("path"); p != "" {
			return "list files in " + p
		}
		return "list workspace files"
	case "search":
		return searchSummary("search for %q", call)
	case "grep":
		return searchSummary("grep %q", call)
	case "glob":
		return searchSummary("find files matching %q", call)
	case "subagent":
		prompt := subagentPrompt(call)
		if call.BoolArg("write", false) {
			return "run a subagent that may write files: " + clipRunes(prompt, 80)
		}
		return "run a read-only subagent: " + clipRunes(prompt, 80)
	case "multi_read":
		return fmt.Sprintf("read %d files", len(call.Strings("paths")))
	case "multi_edit":
		return fmt.Sprintf("edit %d files", len(call.Objects("edits")))
	case "mass_delete":
		return fmt.Sprintf("delete %d paths", len(call.Strings("paths")))
	case "todo":
		return "todo " + call.Arg("action") + ": " + clipRunes(strings.TrimSpace(call.Arg("text")), 60)
	case "remember":
		return "remember: " + clipRunes(strings.TrimSpace(call.Arg("text")), 80)
	case "patch":
		return fmt.Sprintf("apply patch (%d bytes, %d file(s))", len(call.Arg("patch")), len(patchPaths(call.Arg("patch"))))
	case "format_file":
		return "format " + call.Arg("path")
	case "process":
		if a := call.Arg("action"); a == "start" {
			return "start process: " + clipRunes(strings.TrimSpace(call.Arg("command")), 80)
		} else if id := call.Arg("id"); id != "" {
			return "process " + a + " " + id
		}
		return "process " + call.Arg("action")
	case "http_request":
		return clipRunes(strings.ToUpper(call.Arg("method"))+" "+call.Arg("url"), 90)
	case "questionnaire":
		return "ask the operator: " + clipRunes(strings.TrimSpace(call.Arg("questions")), 80)
	case "powershell":
		return "run in PowerShell: " + clipRunes(strings.TrimSpace(call.Arg("command")), 80)
	case "cmd":
		return "run in cmd: " + clipRunes(strings.TrimSpace(call.Arg("command")), 80)
	case "git":
		return "git " + clipRunes(strings.TrimSpace(call.Arg("command")), 80)
	case "clone_repo":
		return "clone " + clipRunes(strings.TrimSpace(call.Arg("url")), 60)
	case "open_app":
		return "start " + call.Arg("name")
	case "close_app":
		return "close " + call.Arg("name")
	case "websearch":
		return "search the web for " + clipRunes(strings.TrimSpace(call.Arg("query")), 60)
	case "fetch":
		return fmt.Sprintf("fetch %d links", len(call.Strings("urls")))
	case "screenshot":
		return "capture the screen"
	default:
		if strings.HasPrefix(call.Name, "mcp__") {
			return "mcp tool " + strings.ReplaceAll(strings.TrimPrefix(call.Name, "mcp__"), "__", " / ")
		}
		if strings.HasPrefix(call.Name, "plugin__") {
			return "plugin tool " + strings.ReplaceAll(strings.TrimPrefix(call.Name, "plugin__"), "__", " / ")
		}
		return call.Name + " (not available)"
	}
}

// searchSummary renders a read-only call that may be narrowed to a folder.
func searchSummary(format string, call ToolCall) string {
	arg := "query"
	if call.Name == "grep" || call.Name == "glob" {
		arg = "pattern"
	}
	out := fmt.Sprintf(format, call.Arg(arg))
	if p := call.Arg("path"); p != "" {
		out += " in " + p
	}
	return out
}

// ExecuteTool runs one model-requested call against the workspace.
func ExecuteTool(ws *Workspace, call ToolCall) ToolOutcome {
	if !ToolAllowed(call.Name) {
		return ToolOutcome{
			Success: false,
			Summary: call.Name + " is not an available tool",
			Detail:  "Tool not available: " + call.Name,
		}
	}
	/* Snapshot first, here rather than in the runtime, so subagent writes
	   are covered too. Best-effort: a failed snapshot never blocks a call
	   the operator already approved. */
	if rels := mutatingToolPaths(call); len(rels) > 0 {
		_ = CaptureSnapshot(ws, call.Name, rels)
	}
	switch call.Name {
	case "read_file":
		body, err := ws.ReadFileRange(call.Arg("path"), call.IntArg("offset", 1), call.IntArg("limit", 0))
		if err != nil {
			return failure(err)
		}
		return ToolOutcome{true, "read " + call.Arg("path"), body}
	case "multi_read":
		body, err := ws.ReadMany(call.Strings("paths"))
		if err != nil {
			return failure(err)
		}
		return ToolOutcome{true, fmt.Sprintf("read %d files", len(call.Strings("paths"))), body}
	case "dir":
		body, err := ws.Dir(call.Arg("path"))
		if err != nil {
			return failure(err)
		}
		return ToolOutcome{true, "listed " + call.Arg("path"), body}
	case "mass_delete":
		body, err := ws.DeleteMany(call.Strings("paths"))
		if err != nil {
			return failure(err)
		}
		return ToolOutcome{true, fmt.Sprintf("deleted %d paths", len(call.Strings("paths"))), body}
	case "write_file":
		body, err := ws.WriteFile(call.Arg("path"), call.Arg("content"))
		if err != nil {
			return failure(err)
		}
		return ToolOutcome{true, body, body}
	case "edit_file":
		body, err := ws.EditFile(call.Arg("path"), call.Arg("old_text"), call.Arg("new_text"),
			call.BoolArg("replace_all", false))
		if err != nil {
			return failure(err)
		}
		return ToolOutcome{true, body, body}
	case "multi_edit":
		edits := call.Objects("edits")
		specs := make([]EditSpec, 0, len(edits))
		for _, e := range edits {
			specs = append(specs, EditSpec{
				Path:       objectString(e, "path"),
				OldText:    objectString(e, "old_text"),
				NewText:    objectString(e, "new_text"),
				ReplaceAll: objectBool(e, "replace_all"),
			})
		}
		body, err := ws.EditMany(specs)
		if err != nil {
			return failure(err)
		}
		return ToolOutcome{true, fmt.Sprintf("edited %d files", len(specs)), body}
	case "todo":
		body, err := ws.Todos.TodoAction(call.Arg("action"), call.Arg("text"))
		if err != nil {
			return failure(err)
		}
		return ToolOutcome{true, body, body}
	case "remember":
		text := strings.TrimSpace(call.Arg("text"))
		if text == "" {
			return ToolOutcome{false, "nothing to remember", "Error: the remember tool needs the fact to save in text"}
		}
		if err := AddMemory(text); err != nil {
			return failure(err)
		}
		return ToolOutcome{true, "remembered", "Saved to long-term memory: " + text}
	case "patch":
		body, err := ws.ApplyPatch(call.Arg("patch"))
		if err != nil {
			return failure(err)
		}
		return ToolOutcome{true, strings.SplitN(body, "\n", 2)[0], body}
	case "format_file":
		body, err := ws.FormatFile(call.Arg("path"))
		if err != nil {
			return failure(err)
		}
		return ToolOutcome{true, body, body}
	case "process":
		body, err := ws.ProcessAction(call.Arg("action"), call.Arg("command"), call.Arg("id"))
		if err != nil {
			return failure(err)
		}
		return ToolOutcome{true, "process " + call.Arg("action"), body}
	case "http_request":
		var headers map[string]string
		if h := strings.TrimSpace(call.Arg("headers")); h != "" {
			if err := json.Unmarshal([]byte(h), &headers); err != nil {
				return ToolOutcome{false, "bad headers", "Error: headers must be a JSON object of strings: " + err.Error()}
			}
		}
		out, err := HTTPRequest(call.Arg("method"), call.Arg("url"), headers, call.Arg("body"))
		if err != nil {
			return failure(err)
		}
		return ToolOutcome{true, clipRunes(strings.ToUpper(call.Arg("method"))+" "+call.Arg("url"), 80), out}
	case "list_files":
		listing, err := ws.ListFiles(call.Arg("path"))
		if err != nil {
			return failure(err)
		}
		return ToolOutcome{true, summarizeRows(listing, "listed", "file", "no files"), listing}
	case "search":
		hits, err := ws.SearchIn(call.Arg("query"), call.Arg("path"), call.Arg("include"))
		if err != nil {
			return failure(err)
		}
		return ToolOutcome{true, summarizeRows(hits, "", "hit", "no matches"), hits}
	case "grep":
		hits, err := ws.Grep(call.Arg("pattern"), call.Arg("path"), call.Arg("include"),
			call.BoolArg("ignore_case", false))
		if err != nil {
			return failure(err)
		}
		return ToolOutcome{true, summarizeRows(hits, "", "hit", "no matches"), hits}
	case "glob":
		files, err := ws.Glob(call.Arg("pattern"), call.Arg("path"))
		if err != nil {
			return failure(err)
		}
		return ToolOutcome{true, summarizeRows(files, "", "file", "no files match"), files}
	case "subagent":
		// The subagent is a nested provider loop, not a filesystem call: it
		// only exists inside a live run.
		return ToolOutcome{
			Success: false,
			Summary: "subagent is only available inside a live run",
			Detail:  "Error: the subagent tool needs a live provider",
		}
	case "questionnaire":
		return ToolOutcome{
			Success: false,
			Summary: "the questionnaire is only available inside a live run",
			Detail:  "Error: the questionnaire tool needs a live provider",
		}
	case "powershell", "cmd":
		out, err := ws.RunShell(call.Name, call.Arg("command"))
		if err != nil {
			return ToolOutcome{false, err.Error(), out + "\nError: " + err.Error()}
		}
		return ToolOutcome{true, call.Name + " finished", out}
	case "git":
		out, err := ws.RunGit(call.Arg("command"))
		if err != nil {
			return ToolOutcome{false, err.Error(), out + "\nError: " + err.Error()}
		}
		return ToolOutcome{true, "git " + call.Arg("command"), out}
	case "clone_repo":
		out, err := ws.CloneRepo(call.Arg("url"), call.Arg("dir"))
		if err != nil {
			return ToolOutcome{false, err.Error(), out + "\nError: " + err.Error()}
		}
		return ToolOutcome{true, "cloned " + call.Arg("url"), out}
	case "open_app":
		out, err := ws.OpenApp(call.Arg("name"))
		if err != nil {
			return failure(err)
		}
		return ToolOutcome{true, out, out}
	case "close_app":
		out, err := ws.CloseApp(call.Arg("name"))
		if err != nil {
			return ToolOutcome{false, err.Error(), out + "\nError: " + err.Error()}
		}
		return ToolOutcome{true, out, out}
	case "websearch":
		out, err := WebSearch(call.Arg("query"))
		if err != nil {
			return failure(err)
		}
		return ToolOutcome{true, "searched for " + call.Arg("query"), out}
	case "fetch":
		urls := call.Strings("urls")
		out, err := FetchURLs(urls)
		if err != nil {
			return failure(err)
		}
		return ToolOutcome{true, fmt.Sprintf("fetched %d links", len(urls)), out}
	case "screenshot":
		out, err := ws.Screenshot(call.Arg("path"))
		if err != nil {
			return failure(err)
		}
		return ToolOutcome{true, out, out}
	default:
		return ToolOutcome{false, "unknown tool", "Tool not available: " + call.Name}
	}
}

// summarizeRows counts the real rows in a tool result.
//
// The trailing "… (capped…)" note and the "no matches" style replies are not
// rows, and counting them reported one more file or hit than existed.
func summarizeRows(body, verb, unit, none string) string {
	n := 0
	for _, line := range strings.Split(strings.TrimRight(body, "\n"), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "":
		case strings.HasPrefix(line, "…"):
		case strings.HasPrefix(line, "no "):
		default:
			n++
		}
	}
	if n == 0 {
		return none
	}
	out := fmt.Sprintf("%s%d %s%s", verbPrefix(verb), n, unit, pluralSuffix(n))
	if strings.Contains(body, "… (capped") {
		out += " (capped)"
	}
	return out
}

func verbPrefix(verb string) string {
	if verb == "" {
		return ""
	}
	return verb + " "
}

func pluralSuffix(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func failure(err error) ToolOutcome {
	return ToolOutcome{Success: false, Summary: err.Error(), Detail: "Error: " + err.Error()}
}
