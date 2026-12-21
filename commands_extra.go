package mech

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// The commands behind the slash list. Each one does the thing its name says,
// in the app's own words, and leaves a line in the transcript saying what it
// did.

// onOff is a small word for a yes.
func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

// orNone is a small word for nothing.
func orNone(s string) string {
	if strings.TrimSpace(s) == "" {
		return "none"
	}
	return s
}

// cmdExport writes the conversation out as Markdown, JSON or plain text.
func (a *App) cmdExport(args []string) []Command {
	format := "md"
	if len(args) > 0 {
		format = strings.ToLower(args[0])
	}
	s := a.mgr.ActiveSession()
	if s == nil {
		return nil
	}
	return a.exportSession(s, format, true)
}

// ExportSession writes one session (not necessarily the focused tab) out in
// the requested format. The tab menu uses this to export without switching.
func (a *App) ExportSession(id, format string) []Command {
	format = strings.ToLower(strings.TrimSpace(format))
	if format == "" {
		format = "md"
	}
	s := a.mgr.Session(id)
	if s == nil {
		s = a.mgr.ActiveSession()
	}
	if s == nil {
		return nil
	}
	return a.exportSession(s, format, s.ID == a.mgr.Active)
}

func (a *App) exportSession(s *Session, format string, active bool) []Command {
	var body string
	switch format {
	case "json":
		out, err := json.MarshalIndent(s.Transcript, "", "  ")
		if err != nil {
			a.status = "Could not export: " + err.Error()
			return nil
		}
		body = string(out)
	case "txt", "text", "plain":
		var b strings.Builder
		for _, e := range s.Transcript {
			fmt.Fprintf(&b, "[%s] %s\n", entryKind(e.Kind), e.Text)
		}
		body = b.String()
	case "md", "markdown":
		body = transcriptMarkdown(s)
	default:
		a.status = "Usage: /export md|json|txt"
		return nil
	}

	if a.workspace == nil {
		if active {
			a.pushSystem("The export (no workspace to write it to):\n" + body)
		} else {
			a.status = "No workspace to write the export to"
		}
		return nil
	}
	name := exportName(s.Title, format)
	full, err := a.workspace.Resolve(name)
	if err != nil {
		a.status = "Could not export: " + err.Error()
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		a.status = "Could not export: " + err.Error()
		return nil
	}
	if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
		a.status = "Could not export: " + err.Error()
		return nil
	}
	if active {
		a.pushSystem("Exported to " + name)
	} else {
		a.status = "Exported " + s.Title + " to " + name
	}
	return nil
}

// exportName is the file name an export gets.
func exportName(title, format string) string {
	clean := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		case r == ' ' || r == '-' || r == '_':
			return '-'
		}
		return -1
	}, title)
	if clean == "" {
		clean = "session"
	}
	if len(clean) > 40 {
		clean = clean[:40]
	}
	return "exports/" + clean + "-" + time.Now().Format("20060102-1504") + "." + format
}

// transcriptMarkdown renders a session as Markdown.
func transcriptMarkdown(s *Session) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", s.Title)
	if s.Goal != "" {
		fmt.Fprintf(&b, "**Goal:** %s\n\n", s.Goal)
	}
	for _, e := range s.Transcript {
		switch e.Kind {
		case EntryUser:
			fmt.Fprintf(&b, "## You\n\n%s\n\n", e.Text)
		case EntryAssistant:
			fmt.Fprintf(&b, "## Mech\n\n%s\n\n", e.Text)
		case EntryReasoning:
			fmt.Fprintf(&b, "<details>\n<summary>Reasoning</summary>\n\n%s\n\n</details>\n\n", e.Text)
		case EntryTool:
			fmt.Fprintf(&b, "- **%s** — %s\n", e.Tool, e.Summary)
		default:
			fmt.Fprintf(&b, "_%s_\n\n", e.Text)
		}
	}
	return b.String()
}

// cmdTheme switches the window's theme.
func (a *App) cmdTheme(args []string) []Command {
	if len(args) == 0 {
		a.pushSystem("Theme: " + a.prefs.Theme + " (dark, light or system)")
		return nil
	}
	theme := strings.ToLower(args[0])
	switch theme {
	case "dark", "light", "system":
		a.prefs.Theme = theme
		a.status = "Theme: " + theme
	default:
		a.status = "Usage: /theme dark|light|system"
	}
	return nil
}

// cmdFont sets the composer's font size.
func (a *App) cmdFont(args []string) []Command {
	if len(args) == 0 {
		a.pushSystem("Composer font: " + itoa(a.prefs.FontSize) + "px")
		return nil
	}
	size, err := strconv.Atoi(args[0])
	if err != nil || size < 9 || size > 32 {
		a.status = "Usage: /font <9-32>"
		return nil
	}
	a.prefs.FontSize = size
	a.status = "Composer font: " + itoa(size) + "px"
	return nil
}

// cmdLayout switches the window's layout.
func (a *App) cmdLayout(args []string) []Command {
	if len(args) == 0 {
		a.pushSystem("Layout: " + a.prefs.Layout + " (wide, focus or inspector)")
		return nil
	}
	layout := strings.ToLower(args[0])
	switch layout {
	case "wide", "focus", "inspector":
		a.prefs.Layout = layout
		a.settings.Layout = layout
		_ = SaveSettings(a.settings)
		a.status = "Layout: " + layout
	default:
		a.status = "Usage: /layout wide|focus|inspector"
	}
	return nil
}

// profile is a saved way of working.
type profile struct {
	Name   string
	Mode   Mode
	Effort Effort
	Policy ApprovalMode
	Theme  string
}

// profiles are the built-in ways of working.
func profiles() []profile {
	return []profile{
		{Name: "coding", Mode: ModeBuild, Effort: EffortMedium, Policy: ApprovalBalanced, Theme: "dark"},
		{Name: "research", Mode: ModeResearch, Effort: EffortHigh, Policy: ApprovalBalanced, Theme: "dark"},
		{Name: "review", Mode: ModeReview, Effort: EffortMedium, Policy: ApprovalZero, Theme: "dark"},
		{Name: "ui", Mode: ModeBuild, Effort: EffortHigh, Policy: ApprovalFull, Theme: "light"},
	}
}

// cmdProfile applies a saved way of working.
func (a *App) cmdProfile(args []string) []Command {
	if len(args) == 0 {
		var names []string
		for _, p := range profiles() {
			names = append(names, p.Name)
		}
		a.pushSystem("Profiles: " + strings.Join(names, ", ") + " — /profile <name> applies one")
		return nil
	}
	want := strings.ToLower(args[0])
	for _, p := range profiles() {
		if p.Name != want {
			continue
		}
		s := a.mgr.ActiveSession()
		if s != nil {
			s.Mode = p.Mode
			s.Skill = skillIDForMode(p.Mode)
		}
		a.setEffort(p.Effort)
		a.SetApprovalMode(p.Policy)
		a.prefs.Theme = p.Theme
		a.status = "Profile: " + p.Name
		return nil
	}
	a.status = "Unknown profile " + want
	return nil
}

// cmdBudget sets the session's token budget.
func (a *App) cmdBudget(sessionID string, args []string) []Command {
	s := a.mgr.Session(sessionID)
	if s == nil {
		return nil
	}
	if len(args) == 0 {
		a.pushSystem(fmt.Sprintf("Budget: %s (spent about %d tokens)", orNone(budgetLabel(s.Budget)), s.Spent))
		return nil
	}
	if strings.EqualFold(args[0], "none") || strings.EqualFold(args[0], "off") {
		s.Budget = 0
		a.status = "Budget: none"
		return nil
	}
	n, err := strconv.Atoi(args[0])
	if err != nil || n <= 0 {
		a.status = "Usage: /budget <tokens> or /budget none"
		return nil
	}
	s.Budget = n
	a.status = "Budget: " + itoa(n) + " tokens"
	return nil
}

// budgetLabel names a budget.
func budgetLabel(n int) string {
	if n <= 0 {
		return "none"
	}
	return itoa(n) + " tokens"
}

// cmdCompare shows two files side by side.
func (a *App) cmdCompare(args []string) []Command {
	if len(args) < 2 {
		a.status = "Usage: /compare <file> <file>"
		return nil
	}
	if a.workspace == nil {
		a.status = "No workspace to compare in"
		return nil
	}
	left, err := a.workspace.ReadRaw(args[0])
	if err != nil {
		a.status = "Could not read " + args[0] + ": " + err.Error()
		return nil
	}
	right, err := a.workspace.ReadRaw(args[1])
	if err != nil {
		a.status = "Could not read " + args[1] + ": " + err.Error()
		return nil
	}
	a.pushSystem(fmt.Sprintf("--- %s\n+++ %s\n%s", args[0], args[1], unifiedDiff(left, right)))
	return nil
}

// unifiedDiff shows what changed between two texts.
func unifiedDiff(left, right string) string {
	a := splitLines(left)
	b := splitLines(right)
	if len(a) == 0 && len(b) == 0 {
		return "(both files are empty)\n"
	}
	var out strings.Builder
	// The longest common subsequence, walked backwards into a diff.
	lcs := make([][]int, len(a)+1)
	for i := range lcs {
		lcs[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else if lcs[i+1][j] >= lcs[i][j+1] {
				lcs[i][j] = lcs[i+1][j]
			} else {
				lcs[i][j] = lcs[i][j+1]
			}
		}
	}
	i, j := 0, 0
	shown := 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			i++
			j++
		case lcs[i+1][j] >= lcs[i][j+1]:
			fmt.Fprintf(&out, "-%s\n", a[i])
			i++
			shown++
		default:
			fmt.Fprintf(&out, "+%s\n", b[j])
			j++
			shown++
		}
	}
	for ; i < len(a); i++ {
		fmt.Fprintf(&out, "-%s\n", a[i])
		shown++
	}
	for ; j < len(b); j++ {
		fmt.Fprintf(&out, "+%s\n", b[j])
		shown++
	}
	if shown == 0 {
		return "(the files are the same)\n"
	}
	return out.String()
}

// cmdNotes keeps the project's own notes, in a file beside the code.
func (a *App) cmdNotes(args []string) []Command {
	if a.workspace == nil {
		a.status = "No workspace to keep notes in"
		return nil
	}
	name := ".mech/notes.md"
	if len(args) > 0 && strings.EqualFold(args[0], "add") {
		text := strings.TrimSpace(strings.Join(args[1:], " "))
		if text == "" {
			a.status = "Usage: /notes add <text>"
			return nil
		}
		full, err := a.workspace.Resolve(name)
		if err != nil {
			a.status = "Could not write the notes: " + err.Error()
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			a.status = "Could not write the notes: " + err.Error()
			return nil
		}
		old, _ := os.ReadFile(full)
		body := string(old)
		if body != "" && !strings.HasSuffix(body, "\n") {
			body += "\n"
		}
		body += "- " + text + "\n"
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			a.status = "Could not write the notes: " + err.Error()
			return nil
		}
		a.pushSystem("Noted: " + text)
		return nil
	}
	body, err := a.workspace.ReadRaw(name)
	if err != nil {
		a.pushSystem("No notes yet. /notes add <text> writes one.")
		return nil
	}
	a.pushSystem("Notes:\n" + body)
	return nil
}

// template is a reusable prompt.
type template struct {
	Name string
	Text string
}

// templates are the built-in starting points.
func templates() []template {
	return []template{
		{"bug", "There is a bug in this project. Find it, reproduce it, and fix it. " +
			"Start by looking at the tests and the recent changes."},
		{"review", "Review the code in this workspace. Report the flaws you find, most serious " +
			"first, with the file and line. Do not change anything."},
		{"tests", "Write tests for the code in this workspace. Cover the edges and the failure " +
			"paths, run them, and report what they show."},
		{"explain", "Explain how this project is put together: the entry points, the main files, " +
			"and what each part is for."},
		{"ui", "Redesign the interface of this project. Look at the front end, work out what is " +
			"wrong with it, and make it better without breaking what it does."},
		{"ship", "Take this project from where it is to shipped: fix what is broken, finish what is " +
			"unfinished, and check the work."},
		{"draw", "Draw a picture with the draw tool. Choose pixel, svg, png or ascii mode, describe " +
			"the palette, proportions and composition, save it into the workspace and show the result."},
	}
}

// cmdTemplates lists the prompt templates, or puts one in the composer.
func (a *App) cmdTemplates(args []string) []Command {
	if len(args) == 0 {
		var names []string
		for _, t := range templates() {
			names = append(names, t.Name)
		}
		a.pushSystem("Templates: " + strings.Join(names, ", ") + " — /templates <name> fills the composer")
		return nil
	}
	want := strings.ToLower(args[0])
	for _, t := range templates() {
		if t.Name != want {
			continue
		}
		s := a.mgr.ActiveSession()
		if s == nil {
			return nil
		}
		s.Draft = t.Text
		a.status = "Template: " + t.Name
		a.pushSystem("Template loaded: " + t.Name)
		return nil
	}
	a.status = "Unknown template " + want
	return nil
}

// cmdStatus is the compact overview.
func (a *App) cmdStatus(sessionID string) []Command {
	s := a.mgr.Session(sessionID)
	if s == nil {
		return nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "provider %s · model %s · effort %s · mode %s\n",
		a.CurrentProvider().Label(), a.CurrentModel(), a.Effort().Label(), s.Mode.Label())
	fmt.Fprintf(&b, "approvals %s · session %q · goal %s\n",
		a.policy.Mode.Label(), s.Title, orNone(s.Goal))
	if s.Budget > 0 {
		fmt.Fprintf(&b, "budget %d tokens, about %d spent\n", s.Budget, s.Spent)
	}
	if todos := a.workspaceTodos(); len(todos) > 0 {
		fmt.Fprintf(&b, "tasks: %d (%d done)\n", len(todos), countDone(todos))
	}
	a.pushSystem(b.String())
	return nil
}

// workspaceTodos is the agent's task list, if there is a workspace.
func (a *App) workspaceTodos() []Todo {
	if a.workspace == nil {
		return nil
	}
	return a.workspace.Todos.Todos()
}

// countDone counts the finished tasks.
func countDone(todos []Todo) int {
	n := 0
	for _, t := range todos {
		if t.Done {
			n++
		}
	}
	return n
}

// cmdPin pins or unpins a transcript row.
func (a *App) cmdPin(sessionID string, args []string) []Command {
	s := a.mgr.Session(sessionID)
	if s == nil {
		return nil
	}
	if len(args) == 0 {
		if len(s.Pinned) == 0 {
			a.pushSystem("Nothing is pinned")
			return nil
		}
		var lines []string
		for _, i := range s.Pinned {
			lines = append(lines, "#"+itoa(i+1))
		}
		a.pushSystem("Pinned: " + strings.Join(lines, " "))
		return nil
	}
	n, err := strconv.Atoi(args[0])
	if err != nil || n < 1 || n > len(s.Transcript) {
		a.status = "Usage: /pin <row number>"
		return nil
	}
	index := n - 1
	for i, p := range s.Pinned {
		if p == index {
			s.Pinned = append(s.Pinned[:i], s.Pinned[i+1:]...)
			a.pushSystem("Unpinned row " + itoa(n))
			return nil
		}
	}
	s.Pinned = append(s.Pinned, index)
	a.pushSystem("Pinned row " + itoa(n))
	return nil
}

// cmdReplay shows the last run's tool calls without running anything again.
func (a *App) cmdReplay(sessionID string) []Command {
	s := a.mgr.Session(sessionID)
	if s == nil {
		return nil
	}
	if len(s.Record) == 0 {
		a.pushSystem("No run to replay yet")
		return nil
	}
	var b strings.Builder
	b.WriteString("The last run's calls (nothing was executed again):\n")
	for i, r := range s.Record {
		state := "ok"
		if !r.Success {
			state = "failed"
		}
		fmt.Fprintf(&b, "%d. %s — %s (%s)\n", i+1, r.Tool, r.Summary, state)
	}
	a.pushSystem(b.String())
	return nil
}

// cmdHistory lists the conversation so far.
func (a *App) cmdHistory(sessionID string) []Command {
	s := a.mgr.Session(sessionID)
	if s == nil {
		return nil
	}
	if len(s.Transcript) == 0 {
		a.pushSystem("Nothing has happened yet")
		return nil
	}
	var b strings.Builder
	start := 0
	if len(s.Transcript) > 30 {
		start = len(s.Transcript) - 30
	}
	for i := start; i < len(s.Transcript); i++ {
		e := s.Transcript[i]
		text := strings.TrimSpace(strings.ReplaceAll(e.Text, "\n", " "))
		if len([]rune(text)) > 90 {
			text = string([]rune(text)[:90]) + "…"
		}
		if e.Kind == EntryTool {
			text = e.Tool + " — " + e.Summary
		}
		fmt.Fprintf(&b, "%d. [%s] %s\n", i+1, entryKind(e.Kind), text)
	}
	a.pushSystem(b.String())
	return nil
}

// cmdResume lists the saved conversations, or opens one.
func (a *App) cmdResume(args []string) []Command {
	if len(args) == 0 {
		lines := SavedSessionLines()
		if len(lines) == 0 {
			a.pushSystem("No saved conversations yet")
			return nil
		}
		a.pushSystem("Saved conversations:\n" + strings.Join(lines, "\n") +
			"\n/resume <number> opens one")
		return nil
	}
	n, err := strconv.Atoi(args[0])
	if err != nil {
		a.status = "Usage: /resume <number>"
		return nil
	}
	return a.Resume(n)
}

// keybindLines lists the keyboard shortcuts.
func keybindLines() string {
	return "Keys:\n" +
		"  Enter send · Ctrl+J newline\n" +
		"  Ctrl+K model, provider, effort\n" +
		"  Ctrl+L slash commands · Ctrl+F search\n" +
		"  Ctrl+/ or F1 help\n" +
		"  Ctrl+Y approve · Ctrl+N deny (deny wins while a call is pending)\n" +
		"  Ctrl+C copy highlighted text (stop the run when nothing is highlighted)\n" +
		"  Ctrl+T new session · Ctrl+W close it\n" +
		"  Ctrl+N / Ctrl+P next / previous session\n" +
		"  Ctrl+U clear the composer · Ctrl+M mute\n" +
		"  F11 full screen · right-click a tab to rename or delete it"
}

// projectRules reads every layer of standing instructions, OpenCode-style:
// the global AGENTS.md from the profile directory first, then the
// workspace's own files (AGENTS.md and the Mech spellings), concatenated
// so project files come later and win ties. These load automatically on
// every prompt — /rules only pins a snapshot into the session on demand.
func (a *App) projectRules() string {
	var parts []string
	add := func(label, body string) {
		if strings.TrimSpace(body) != "" {
			parts = append(parts, "## "+label+"\n"+strings.TrimSpace(body))
		}
	}
	if dir, ok := profileDir(); ok {
		if body, err := os.ReadFile(filepath.Join(dir, "AGENTS.md")); err == nil {
			add("Global instructions (AGENTS.md)", string(body))
		}
	}
	if a.workspace != nil {
		for _, name := range []string{"AGENTS.md", ".mech/rules.md", "MECH_RULES.md", ".mechrules"} {
			if body, err := a.workspace.ReadRaw(name); err == nil {
				add(name, body)
			}
		}
	}
	return truncateRunes(strings.Join(parts, "\n\n"), 12000)
}

// autonomyLine says what an autonomy level means to the model.
func autonomyLine(level string) string {
	switch strings.ToLower(level) {
	case "low":
		return "Autonomy: low — ask before any decision that is not obvious, and offer options."
	case "high":
		return "Autonomy: high — decide and act on your own; do not ask questions unless you are " +
			"genuinely blocked."
	default:
		return "Autonomy: medium — make the obvious calls yourself and check the unusual ones."
	}
}
