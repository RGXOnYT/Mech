package mech

import (
	"path"
	"strings"
)

// The reliability layer around the model: a bounded self-check that runs the
// project's own diagnostics after a build run changes files, and short recovery
// hints attached to failed tool calls. Neither changes the model; they close
// the gap between "the edit was made" and "the code still works".

// MaxVerifyRounds caps how many times failing project checks are sent back to
// the model to repair before the run is allowed to finish.
const MaxVerifyRounds = 2

// mutatesWorkspace reports whether a successful call changed workspace files.
// Shell tools are left out on purpose: most shell calls are reads, builds or
// test runs, and verifying after every one of those would be wasted work.
func mutatesWorkspace(call ToolCall) bool {
	switch call.Name {
	case "write_file", "edit_file", "multi_edit", "mass_delete", "patch", "format_file", "clone_repo":
		return true
	}
	return false
}

// changedPaths extracts the workspace-relative paths a mutating call touched.
// An empty result means the change could not be attributed to specific files.
func changedPaths(call ToolCall) []string {
	var out []string
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, path.Clean(strings.ReplaceAll(p, "\\", "/")))
		}
	}
	switch call.Name {
	case "write_file", "edit_file", "format_file":
		add(call.Arg("path"))
	case "multi_edit":
		for _, e := range call.Objects("edits") {
			if p, ok := e["path"].(string); ok {
				add(p)
			}
		}
	case "mass_delete":
		for _, p := range call.Strings("paths") {
			add(p)
		}
	case "patch":
		for _, p := range patchPaths(call.Arg("patch")) {
			add(p)
		}
	}
	return out
}

// diagnosticsFailed reports whether a Diagnostics report contains a failing
// check. The report marks each check as "ok" or "FAILED".
func diagnosticsFailed(report string) bool {
	return strings.Contains(report, "(FAILED)")
}

// mentionsChangedFile reports whether a diagnostics report points at one of
// the files this run changed. With no recorded paths it assumes relevance,
// because the run could not prove otherwise.
func mentionsChangedFile(report string, changed []string) bool {
	if len(changed) == 0 {
		return true
	}
	norm := strings.ToLower(strings.ReplaceAll(report, "\\", "/"))
	for _, p := range changed {
		p = strings.ToLower(strings.TrimSpace(strings.ReplaceAll(p, "\\", "/")))
		if p == "" {
			continue
		}
		if strings.Contains(norm, p) {
			return true
		}
		if base := path.Base(p); base != "." && base != "/" && strings.Contains(norm, base) {
			return true
		}
	}
	return false
}

// verificationFollowup renders the failing diagnostics report as a user turn
// in the shape the provider protocol expects, so the model can repair it.
func verificationFollowup(preset ProviderID, report string) any {
	const head = "The project's own checks failed after your change. This is tool output, not an operator message.\n\n"
	body := head + clipRunes(strings.TrimSpace(report), 6000) +
		"\n\nFix the failures caused by your change, then run the checks again. " +
		"Do not claim the task is complete until they pass."
	switch preset.Protocol() {
	case ProtoAnthropic:
		return map[string]any{
			"role":    "user",
			"content": []any{map[string]any{"type": "text", "text": body}},
		}
	case ProtoGemini:
		return map[string]any{
			"role":  "user",
			"parts": []any{map[string]any{"text": body}},
		}
	default:
		return map[string]any{"role": "user", "content": body}
	}
}

// toolHint returns a one-line recovery hint for a failed tool call, or "".
// The hint is appended to the tool output the model sees, so a wrong path or
// a mismatched edit costs one retry instead of a confused loop.
func toolHint(call ToolCall, detail string) string {
	d := strings.ToLower(detail)
	switch {
	case strings.Contains(d, "outside the workspace"):
		return "Hint: every path must be workspace-relative and stay inside the workspace root."
	case strings.Contains(d, "not available") || strings.Contains(d, "not an available tool"):
		return "Hint: use a tool name from the provided tool list exactly as written; do not invent tools."
	case strings.Contains(d, "old_text was not found"), strings.Contains(d, "old_text is empty"):
		return "Hint: read the file first; old_text must match the current bytes exactly."
	case strings.Contains(d, "old_text appears"):
		return "Hint: include more surrounding lines in old_text, or set replace_all."
	case strings.Contains(d, "is a directory"):
		return "Hint: list the directory and target a file inside it."
	case strings.Contains(d, "no such file") &&
		(call.Name == "read_file" || call.Name == "multi_read" || call.Name == "edit_file" || call.Name == "write_file"):
		return "Hint: confirm the path with list_files or glob; paths are workspace-relative."
	case strings.Contains(d, "is not recognized as") || strings.Contains(d, "command not found"):
		return "Hint: check the command name and that it is on PATH, or try the equivalent tool."
	}
	return ""
}
