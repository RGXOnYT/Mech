package mech

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// This file is the desktop GUI's window onto the App.
//
// The window posts an action and reads one snapshot. Everything here is a
// thin wrapper over the app's own state; there is no second copy of the state
// machine.

// SnapEntry is one transcript row.
type SnapEntry struct {
	Kind        string           `json:"kind"` // user | assistant | tool | system | goal
	Text        string           `json:"text"`
	Tool        string           `json:"tool,omitempty"`
	Summary     string           `json:"summary,omitempty"`
	Success     bool             `json:"success"`
	Pinned      bool             `json:"pinned"`
	At          string           `json:"at"`
	Attachments []SnapAttachment `json:"attachments,omitempty"`
}

// SnapAttachment is one file the composer or a sent prompt carries. The disk
// path stays in the backend.
type SnapAttachment struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	MIME string `json:"mime"`
	Kind string `json:"kind"` // image | text
	Size int    `json:"size"`
}

// SnapSession is one tab.
type SnapSession struct {
	ID      string      `json:"id"`
	Title   string      `json:"title"`
	Mode    string      `json:"mode"`
	Status  string      `json:"status"`
	Goal    string      `json:"goal,omitempty"`
	Draft   string      `json:"draft,omitempty"`
	Entries []SnapEntry `json:"entries"`
	// Attachments are the files waiting in the composer.
	Attachments []SnapAttachment `json:"attachments,omitempty"`
	Pending     int              `json:"pending"`
	// Task is the id of the run in flight, if there is one.
	Task string `json:"task,omitempty"`
	// Usage is the estimated tokens this session has spent so far, and Spent
	// is the last value committed at the end of a run. The window shows the
	// larger of the two, so a run in progress still counts.
	Usage  int `json:"usage"`
	Spent  int `json:"spent"`
	Budget int `json:"budget"`
	// Skill is the selected way of working; ContextUsed/ContextLimit describe
	// how full the model's window is for this session.
	Skill        string `json:"skill"`
	ContextUsed  int    `json:"contextUsed"`
	ContextLimit int    `json:"contextLimit"`
	ContextPct   int    `json:"contextPct"`
}

// SnapApproval is the tool call waiting on the operator. Old and New hold the
// two sides of a pending write so the operator can see the change, not just
// the tool name.
type SnapApproval struct {
	CallID string   `json:"callID"`
	Tool   string   `json:"tool"`
	Reason string   `json:"reason"`
	Path   string   `json:"path,omitempty"`
	Old    []string `json:"old,omitempty"`
	New    []string `json:"new,omitempty"`
}

// SnapRate is the provider's own quota report, as it sent it.
type SnapRate struct {
	Limit     int    `json:"limit"`
	Remaining int    `json:"remaining"`
	Reset     string `json:"reset,omitempty"`
}

// SnapProvider is one provider preset and whether a key is saved for it.
type SnapProvider struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	HasKey bool   `json:"hasKey"`
	Live   bool   `json:"live"`
	// FetchErr is the last catalog fetch failure, FetchAt when the catalog
	// last landed. Empty when the provider was never fetched (the list on
	// screen is the built-in fallback, and says so by omission).
	FetchErr string `json:"fetchErr,omitempty"`
	FetchAt  string `json:"fetchAt,omitempty"`
}

// SnapEffort is one effort level.
type SnapEffort struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Hint  string `json:"hint"`
}

// SnapToolPolicy is one tool's place in the approval policy.
type SnapToolPolicy struct {
	Tool    string `json:"tool"`
	Allowed bool   `json:"allowed"`
	Risky   bool   `json:"risky"`
}

// SnapQuestionOption is one tappable choice on a structured question.
type SnapQuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// SnapQuestion is a question the agent asked.
type SnapQuestion struct {
	CallID    string               `json:"callID"`
	Questions string               `json:"questions"`
	Header    string               `json:"header,omitempty"`
	Options   []SnapQuestionOption `json:"options,omitempty"`
	Multiple  bool                 `json:"multiple,omitempty"`
}

// SnapBundle is one installable bundle for the Bundles panel.
type SnapBundle struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Note        string   `json:"note,omitempty"`
	Skills      []string `json:"skills"`
	MCPServers  []string `json:"mcpServers"`
	Plugins     []string `json:"plugins"`
	Installed   bool     `json:"installed"`
}

// SnapTodo is one item on the agent's task list.
type SnapTodo struct {
	Text string `json:"text"`
	Done bool   `json:"done"`
}

// SnapCommand is one slash command.
type SnapCommand struct {
	Name string `json:"name"`
	Hint string `json:"hint"`
}

// Snapshot is everything the GUI renders, in one value.
type Snapshot struct {
	Workspace     string         `json:"workspace"`
	WorkspaceName string         `json:"workspaceName"`
	Provider      string         `json:"provider"`
	ProviderLabel string         `json:"providerLabel"`
	Model         string         `json:"model"`
	Effort        string         `json:"effort"`
	Live          bool           `json:"live"`
	Status        string         `json:"status"`
	Active        string         `json:"active"`
	Sessions      []SnapSession  `json:"sessions"`
	Pending       *SnapApproval  `json:"pending"`
	Rate          *SnapRate      `json:"rate"`
	Providers     []SnapProvider `json:"providers"`
	Models        []string       `json:"models"`
	Efforts       []SnapEffort   `json:"efforts"`
	Commands      []SnapCommand  `json:"commands"`
	Search        string         `json:"search"`
	SearchHits    int            `json:"searchHits"`
	Tools         []string       `json:"tools"`
	// ApprovalMode and ApprovalTools describe the approval policy: which
	// calls may run without asking.
	ApprovalMode  string           `json:"approvalMode"`
	ApprovalTools []SnapToolPolicy `json:"approvalTools"`
	// Question is the question the agent asked, if it asked one.
	Question *SnapQuestion `json:"question"`
	// Bundles are the one-click install sets (see bundles.go).
	Bundles []SnapBundle `json:"bundles"`
	// Todos is the agent's task list.
	Todos []SnapTodo `json:"todos"`
	// Prefs are the display preferences.
	Prefs UIPrefs `json:"prefs"`
	// Settings are the persisted choices: look, sound, compression, skills.
	Settings Settings `json:"settings"`
	// Skills are the built-ins plus the operator's own.
	Skills []Skill `json:"skills"`
	// ActiveSkill is the skill of the active session.
	ActiveSkill string `json:"activeSkill"`
	// SetupDone records whether the first-run wizard was completed.
	SetupDone bool `json:"setupDone"`
	// DefaultSandbox is ~/Mech/Sandbox, for the settings panel.
	DefaultSandbox string `json:"defaultSandbox"`
	// SandboxIsDefault reports whether the open workspace is that folder.
	SandboxIsDefault bool `json:"sandboxIsDefault"`
	// ProviderReady reports whether the current provider can actually run.
	ProviderReady bool `json:"providerReady"`
	// Picker is the provider/model/effort chooser under the cursor.
	PickerProvider string   `json:"pickerProvider"`
	PickerModel    string   `json:"pickerModel"`
	PickerModels   []string `json:"pickerModels"`
	PickerEffort   string   `json:"pickerEffort"`
	PickerIdx      []int    `json:"pickerIdx"`
	ModelsLoading  bool     `json:"modelsLoading"`
	// NeedsKey names the provider whose key the app is waiting for.
	NeedsKey string `json:"needsKey"`
	// Speed is the live/last speed-test reading (speedtest.go), nil until
	// the first test runs.
	Speed *SpeedResult `json:"speed,omitempty"`
	// ModelsByProvider carries every fetched catalog, but only in the
	// snapshot right after one changed (modelsRev in app.go): the window
	// caches it for /model argument completion between polls.
	ModelsByProvider map[string][]string `json:"modelsByProvider,omitempty"`
	// Proxy is the configured outbound proxy endpoint, empty when direct.
	// Its default port is MECH in A1Z26 (13538).
	Proxy string `json:"proxy,omitempty"`
	// ModelEfforts lists the effort ids the current model reported supporting;
	// empty means every effort level is offered.
	ModelEfforts []string `json:"modelEfforts,omitempty"`
}

// containsInt reports whether a list holds a number.
func containsInt(list []int, want int) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func entryKind(k EntryKind) string {
	switch k {
	case EntryUser:
		return "user"
	case EntryAssistant:
		return "assistant"
	case EntryTool:
		return "tool"
	case EntryGoal:
		return "goal"
	case EntryReasoning:
		return "reasoning"
	default:
		return "system"
	}
}

func modeID(m Mode) string {
	switch m {
	case ModeBuild:
		return "build"
	case ModeAsk:
		// Ask was retired; saved Ask sessions come back as Build.
		return "build"
	case ModeReview:
		return "review"
	case ModeResearch:
		return "research"
	default:
		return "plan"
	}
}

func effortID(e Effort) string {
	switch e {
	case EffortMedium:
		return "med"
	case EffortHigh:
		return "high"
	case EffortXHigh:
		return "xhigh"
	case EffortMax:
		return "max"
	default:
		return "low"
	}
}

// EmptySnapshot is a complete, valid snapshot for the brief moment before the
// app has booted, and for a boot that failed. Every list is present and empty
// so the window can render a loading state without special-casing nulls.
func EmptySnapshot() Snapshot {
	settings := DefaultSettings()
	return Snapshot{
		Provider:       string(Offline),
		ProviderLabel:  Offline.Label(),
		Effort:         effortID(EffortMedium),
		Sessions:       []SnapSession{},
		Providers:      []SnapProvider{},
		Models:         []string{},
		Efforts:        []SnapEffort{},
		Commands:       []SnapCommand{},
		Tools:          []string{},
		ApprovalTools:  []SnapToolPolicy{},
		Todos:          []SnapTodo{},
		Skills:         settings.AllSkills(),
		Settings:       settings,
		DefaultSandbox: DefaultSandbox(),
		PickerIdx:      []int{0, 0, 1},
	}
}

// Snapshot renders the whole app state for the GUI.
func (a *App) Snapshot() Snapshot {
	mgr := a.mgr
	snap := Snapshot{
		Workspace:      a.workspaceRoot(),
		WorkspaceName:  a.WorkspaceLabel(),
		Provider:       string(a.CurrentProvider()),
		ProviderLabel:  a.CurrentProvider().Label(),
		Model:          a.runtimeLabel(),
		Effort:         effortID(a.Effort()),
		Live:           a.providerReady(),
		Status:         a.status,
		Active:         mgr.Active,
		Tools:          AllowedTools,
		ApprovalMode:   a.policy.Mode.Label(),
		Search:         a.searchQuery,
		SearchHits:     a.searchTotal,
		Prefs:          a.prefs,
		Settings:       a.settings,
		Skills:         a.settings.AllSkills(),
		ActiveSkill:    a.ActiveSkill(),
		SetupDone:      a.settings.SetupDone,
		DefaultSandbox: DefaultSandbox(),
		ProviderReady:  a.providerReady(),
		Proxy:          ProxyURL(),
	}
	snap.SandboxIsDefault = samePath(a.workspaceRoot(), snap.DefaultSandbox)
	if a.speed != nil {
		v := *a.speed
		snap.Speed = &v
	}
	for _, t := range AllowedTools {
		snap.ApprovalTools = append(snap.ApprovalTools, SnapToolPolicy{
			Tool:    t,
			Allowed: a.policy.Allows(t, nil),
			Risky:   riskyTool(t, nil),
		})
	}
	if snap.Model == "" {
		snap.Model = a.CurrentProvider().DefaultModel()
	}
	if sup := a.SupportedEfforts(a.CurrentProvider(), snap.Model); len(sup) > 0 {
		for _, e := range sup {
			snap.ModelEfforts = append(snap.ModelEfforts, effortID(e))
		}
	}

	for _, s := range mgr.Tabs {
		ss := SnapSession{
			ID:          s.ID,
			Title:       s.Title,
			Mode:        modeID(s.Mode),
			Status:      s.Status.Label(),
			Goal:        s.Goal,
			Draft:       s.Draft,
			Attachments: snapAttachments(s.Attachments),
			Pending:     len(s.PendingApprovals),
			Task:        s.ActiveTask,
			Usage:       a.usage(s.ID),
			Spent:       s.Spent,
			Budget:      s.Budget,
			Skill:       s.Skill,
		}
		ss.ContextUsed, ss.ContextLimit = a.contextMeter(s)
		if ss.ContextLimit > 0 {
			ss.ContextPct = ss.ContextUsed * 100 / ss.ContextLimit
			if ss.ContextPct > 100 {
				ss.ContextPct = 100
			}
			if ss.ContextPct < 0 {
				ss.ContextPct = 0
			}
		}
		// Only the active session carries its transcript. The window renders
		// one transcript at a time, and shipping every session's rows made
		// each poll heavy enough to make the app feel laggy.
		if s.ID == mgr.Active {
			for i, e := range s.Transcript {
				ss.Entries = append(ss.Entries, SnapEntry{
					Kind:        entryKind(e.Kind),
					Text:        e.Text,
					Tool:        e.Tool,
					Summary:     e.Summary,
					Success:     e.Success,
					Pinned:      containsInt(s.Pinned, i),
					At:          e.CreatedAt.Format("15:04:05"),
					Attachments: snapAttachments(e.Attachments),
				})
			}
		}
		snap.Sessions = append(snap.Sessions, ss)
	}

	if s := mgr.ActiveSession(); s != nil && len(s.PendingApprovals) > 0 {
		p := s.PendingApprovals[0]
		ap := SnapApproval{CallID: p.CallID, Tool: p.Tool, Reason: p.Reason}
		ap.Path, ap.Old, ap.New = a.approvalPreview(p)
		snap.Pending = &ap
	}
	if s := mgr.ActiveSession(); s != nil && s.PendingQuestion != nil {
		pq := s.PendingQuestion
		sq := &SnapQuestion{
			CallID:    pq.CallID,
			Questions: pq.Questions,
			Header:    pq.Header,
			Multiple:  pq.Multiple,
		}
		for _, o := range pq.Options {
			sq.Options = append(sq.Options, SnapQuestionOption{Label: o.Label, Description: o.Description})
		}
		snap.Question = sq
	}
	for _, b := range BuiltinBundles() {
		sb := SnapBundle{ID: b.ID, Name: b.Name, Description: b.Description, Note: b.Note, Installed: a.bundleInstalled(b)}
		for _, sk := range b.Skills {
			sb.Skills = append(sb.Skills, sk.Name)
		}
		for name := range b.MCPServers {
			sb.MCPServers = append(sb.MCPServers, name)
		}
		for name := range b.Plugins {
			sb.Plugins = append(sb.Plugins, name)
		}
		sort.Strings(sb.MCPServers)
		sort.Strings(sb.Plugins)
		snap.Bundles = append(snap.Bundles, sb)
	}
	if a.workspace != nil {
		for _, t := range a.workspace.Todos.Todos() {
			snap.Todos = append(snap.Todos, SnapTodo{Text: t.Text, Done: t.Done})
		}
	}

	for _, p := range a.availableProviders() {
		sp := SnapProvider{
			ID:     string(p),
			Label:  p.Label(),
			HasKey: a.hasKey(p),
			Live:   true,
		}
		if errText := a.modelFetchErr[p]; errText != "" {
			sp.FetchErr = errText
		} else if at, ok := a.modelFetchedAt[p]; ok && !at.IsZero() {
			sp.FetchAt = at.Format("Jan 2 15:04")
		}
		snap.Providers = append(snap.Providers, sp)
	}
	if a.modelsRev != a.sentModelsRev {
		a.sentModelsRev = a.modelsRev
		if len(a.liveByProvider) > 0 {
			snap.ModelsByProvider = make(map[string][]string, len(a.liveByProvider))
			for p, ids := range a.liveByProvider {
				if len(ids) > 0 {
					snap.ModelsByProvider[string(p)] = ids
				}
			}
		}
	}
	snap.Models = a.ModelChoices(a.CurrentProvider())

	for _, e := range AllEfforts {
		hint := ""
		switch e {
		case EffortLow:
			hint = "fastest, cheapest"
		case EffortMedium:
			hint = "balanced"
		case EffortHigh:
			hint = "slowest, deepest"
		case EffortXHigh:
			hint = "extra deep (where supported)"
		case EffortMax:
			hint = "maximum reasoning (where supported)"
		}
		snap.Efforts = append(snap.Efforts, SnapEffort{ID: effortID(e), Label: e.Label(), Hint: hint})
	}

	for _, c := range slashCommands {
		snap.Commands = append(snap.Commands, SnapCommand{Name: c.name, Hint: c.hint})
	}
	for _, c := range a.customCommands() {
		snap.Commands = append(snap.Commands, SnapCommand{Name: c.Name, Hint: c.Description})
	}

	// The picker's cursor, not the running provider's: the user is choosing
	// the next one.
	if presets := a.availableProviders(); len(presets) > 0 {
		pp, pm, pe := a.PickerDraft()
		snap.PickerProvider = string(pp)
		snap.PickerModel = pm
		snap.PickerModels = a.ModelChoices(pp)
		snap.PickerEffort = effortID(pe)
	}
	snap.PickerIdx = []int{a.PickerIndex(0), a.PickerIndex(1), a.PickerIndex(2)}
	snap.ModelsLoading = a.ModelsLoading()
	if a.focus == FocusAPIKey {
		snap.NeedsKey = string(a.apiKeyFor)
	}
	// Empty lists go out as [], never null: the front end reads .length on
	// every one of them.
	for _, list := range []*[]string{&snap.Models, &snap.PickerModels, &snap.Tools} {
		if *list == nil {
			*list = []string{}
		}
	}
	if snap.Providers == nil {
		snap.Providers = []SnapProvider{}
	}
	if snap.ApprovalTools == nil {
		snap.ApprovalTools = []SnapToolPolicy{}
	}
	if snap.Todos == nil {
		snap.Todos = []SnapTodo{}
	}
	if snap.Efforts == nil {
		snap.Efforts = []SnapEffort{}
	}
	if snap.Commands == nil {
		snap.Commands = []SnapCommand{}
	}
	for i := range snap.Sessions {
		if snap.Sessions[i].Entries == nil {
			snap.Sessions[i].Entries = []SnapEntry{}
		}
	}
	return snap
}

// SetWorkspace points the tool sandbox at another directory. The runtime
// holds its own workspace pointer, so it moves too.
func (a *App) SetWorkspace(dir string) error {
	ws, err := NewWorkspace(dir)
	if err != nil {
		return err
	}
	a.workspace = ws
	a.settings.Workspace = ws.Root()
	if l, ok := a.runtime.(*LiveRuntime); ok {
		l.workspace = ws
	}
	/* The new workspace may declare its own MCP servers and plugins. */
	defaultMCP.Start(ws)
	defaultPlugins.Start(ws)
	label := filepath.Base(ws.Root())
	for _, s := range a.mgr.Tabs {
		s.Workspace = label
		/* Pinned project rules belong to the old project; dropping them
		   lets the new workspace's AGENTS.md load itself on the next prompt. */
		s.Rules = ""
	}
	a.status = "Workspace: " + ws.Root()
	if err := SaveWorkspace(ws.Root()); err != nil {
		// The switch worked; remembering it failed. Say so rather than let the
		// next launch silently open somewhere else.
		a.status += " (not saved: " + err.Error() + ")"
	}
	return nil
}

// workspaceRoot is the real sandbox root — the directory tools resolve
// against — not the short label the tab strip shows.
func (a *App) workspaceRoot() string {
	if a.workspace != nil {
		return a.workspace.Root()
	}
	return a.activeWorkspace()
}

// providerReady reports whether the running provider can actually answer. Only
// a live runtime can; the offline placeholder cannot.
func (a *App) providerReady() bool {
	_, ok := a.runtime.(*LiveRuntime)
	return ok
}

// contextMeter reports how full the session's model window is. A live runtime
// knows the last request's size; a fixture runtime estimates from the
// transcript so the meter is never blank.
func (a *App) contextMeter(s *Session) (used, limit int) {
	if l, ok := a.runtime.(*LiveRuntime); ok {
		used = l.ContextUsed(s.ID)
		limit = l.ContextLimit()
		if used == 0 {
			used = estimateTranscriptTokens(s)
		}
		return used, limit
	}
	return estimateTranscriptTokens(s), ContextWindowFor(a.runtimeLabel())
}

// estimateTranscriptTokens is a rough four-characters-per-token estimate of
// the conversation currently held in memory.
func estimateTranscriptTokens(s *Session) int {
	if s == nil {
		return 0
	}
	n := 0
	for _, e := range s.Transcript {
		n += len([]rune(e.Text)) + len([]rune(e.Summary)) + len([]rune(e.Tool))
	}
	return n / 4
}

// samePath compares two paths the way Windows does: case-insensitively, after
// cleaning them. An empty side never matches.
func samePath(a, b string) bool {
	if strings.TrimSpace(a) == "" || strings.TrimSpace(b) == "" {
		return false
	}
	aa, err := filepath.Abs(a)
	if err != nil {
		aa = a
	}
	bb, err := filepath.Abs(b)
	if err != nil {
		bb = b
	}
	return strings.EqualFold(filepath.Clean(aa), filepath.Clean(bb))
}

// approvalPreview renders the change a pending write or edit would make.
//
// write_file replaces the whole file, so the old and new sides together are
// the whole change. edit_file touches one snippet: the preview applies the
// same replacement the tool would, so the operator sees the file as it would
// be afterwards, not the snippet in isolation.
func (a *App) approvalPreview(p PendingApproval) (path string, oldLines, newLines []string) {
	switch p.Tool {
	case "write_file":
		path = p.Args["path"]
		newLines = splitLines(p.Args["content"])
		if a.workspace != nil {
			if body, err := a.workspace.ReadRaw(path); err == nil {
				oldLines = splitLines(body)
			}
		}
		return path, oldLines, newLines

	case "edit_file":
		path = p.Args["path"]
		oldText, newText := p.Args["old_text"], p.Args["new_text"]
		if a.workspace != nil {
			if body, err := a.workspace.ReadRaw(path); err == nil {
				updated, count, _ := applyEdit(body, oldText, newText, p.Args["replace_all"] == "true")
				if count > 0 {
					return path, splitLines(body), splitLines(updated)
				}
			}
		}
		// The file moved on, or the old text is gone: show the intended change
		// instead of pretending the preview matches the disk.
		return path, splitLines(oldText), splitLines(newText)

	case "draw":
		path = p.Args["path"]
		mode := strings.ToLower(strings.TrimSpace(p.Args["mode"]))
		if mode == "" {
			switch {
			case strings.TrimSpace(p.Args["shapes"]) != "":
				mode = "svg"
			case strings.TrimSpace(p.Args["grid"]) != "" || strings.TrimSpace(p.Args["pixels"]) != "":
				mode = "pixel"
			case strings.TrimSpace(p.Args["text"]) != "":
				mode = "ascii"
			default:
				mode = "pixel"
			}
		}
		if path == "" {
			switch mode {
			case "svg":
				path = "drawing.svg"
			case "ascii":
				path = "drawing.txt"
			default:
				path = "drawing.png"
			}
		}
		newLines = append(newLines, "draw ("+mode+") → "+path)
		if grid := parseGridRows(p.Args["grid"]); len(grid) > 0 {
			newLines = append(newLines, "")
			lines := previewGrid(grid, 64, 40)
			newLines = append(newLines, strings.Split(lines, "\n")...)
		} else if strings.TrimSpace(p.Args["shapes"]) != "" {
			if shapes, err := parseShapes(p.Args["shapes"]); err == nil {
				for _, sh := range shapes {
					desc := sh.Type
					if sh.Text != "" {
						desc += " " + strconv.Quote(sh.Text)
					}
					newLines = append(newLines, desc)
				}
			}
		}
		if a.workspace != nil {
			if body, err := a.workspace.ReadRaw(path); err == nil && mode == "svg" {
				oldLines = splitLines(body)
			}
		}
		return path, oldLines, newLines

	case "multi_edit":
		// The preview shows the first edited file with every edit to it
		// applied in order — the before/after the operator is approving.
		var edits []struct {
			Path       string `json:"path"`
			OldText    string `json:"old_text"`
			NewText    string `json:"new_text"`
			ReplaceAll bool   `json:"replace_all"`
		}
		if json.Unmarshal([]byte(p.Args["edits"]), &edits) != nil || len(edits) == 0 {
			return "", nil, nil
		}
		path = edits[0].Path
		if a.workspace == nil {
			return path, splitLines(edits[0].OldText), splitLines(edits[0].NewText)
		}
		body, err := a.workspace.ReadRaw(path)
		if err != nil {
			return path, splitLines(edits[0].OldText), splitLines(edits[0].NewText)
		}
		updated := body
		applied := false
		for _, e := range edits {
			if e.Path != path {
				continue
			}
			next, count, _ := applyEdit(updated, e.OldText, e.NewText, e.ReplaceAll)
			if count > 0 {
				updated = next
				applied = true
			}
		}
		if applied {
			return path, splitLines(body), splitLines(updated)
		}
		return path, splitLines(body), splitLines(edits[0].NewText)
	}
	return "", nil, nil
}

// ---------------------------------------------------------------------------
// Direct setters — a mouse, not a keyboard
// ---------------------------------------------------------------------------

// SetDraft replaces the composer text of the active session.
func (a *App) SetDraft(s string) {
	if sess := a.mgr.ActiveSession(); sess != nil {
		if sess.Draft != s {
			// New text means the old close request no longer applies.
			a.closeArmedID = ""
		}
		sess.Draft = s
	}
}

// Composer puts the input focus back in the composer. The GUI's overlays
// live in the front end, so the app's focus belongs to the composer except
// while a picker or a key prompt is open.
func (a *App) Composer() { a.focus = FocusComposer }

// SetMode sets the active session's mode. Modes are the built-in skills, so
// choosing one also updates the skill label the window shows.
func (a *App) SetMode(m Mode) {
	s := a.mgr.ActiveSession()
	if s == nil {
		return
	}
	s.Mode = m
	s.Skill = skillIDForMode(m)
	a.status = "Mode: " + m.Label()
}

// skillIDForMode names the built-in skill behind a mode.
func skillIDForMode(m Mode) string {
	switch m {
	case ModePlan:
		return "plan"
	case ModeAsk:
		return "build" // Ask retired; its skill id is gone.
	case ModeReview:
		return "review"
	case ModeResearch:
		return "research"
	default:
		return "build"
	}
}

// SetEffortLevel sets the reasoning effort for the next run.
func (a *App) SetEffortLevel(e Effort) { a.setEffort(e) }

// SelectSession makes a tab active.
func (a *App) SelectSession(id string) {
	for _, t := range a.mgr.Tabs {
		if t.ID == id {
			a.mgr.Active = id
			a.afterTabSwitch()
			return
		}
	}
}

// SetSearch sets the transcript search query.
func (a *App) SetSearch(q string) {
	a.searchQuery = q
	a.refreshSearch()
}

// RunSlash runs a slash command in the active session.
func (a *App) RunSlash(line string) []Command {
	s := a.mgr.ActiveSession()
	if s == nil {
		return nil
	}
	return a.runSlash(s.ID, line)
}

// NewSession opens another tab.
func (a *App) NewSession() []Command {
	a.mgr.Create("New session", a.activeWorkspace())
	a.afterTabSwitch()
	return nil
}

// CloseSession closes a tab. An empty id means the active one.
//
// A tab holding unsent text is not closed on the first request: the text is
// kept and the status says what to do, so a stray Ctrl+W cannot lose a
// paragraph. Asking again closes it for real.
func (a *App) CloseSession(id string, force bool) []Command {
	if id == "" {
		if s := a.mgr.ActiveSession(); s != nil {
			id = s.ID
		}
	}
	s := a.mgr.Session(id)
	if s == nil {
		return nil
	}
	return a.closeOne(s, force)
}

// ForkSession branches a session into a new tab. A fork copies the
// conversation and its settings; a duplicate also carries the unsent draft
// and attachments, so it is a full snapshot of the tab as it stands.
func (a *App) ForkSession(id string, duplicate bool) []Command {
	if strings.TrimSpace(id) == "" {
		if s := a.mgr.ActiveSession(); s != nil {
			id = s.ID
		}
	}
	s := a.mgr.Session(id)
	if s == nil {
		a.status = "No session to fork"
		return nil
	}
	title := s.Title + " (fork)"
	if duplicate {
		title = s.Title + " (copy)"
	}
	nid := a.mgr.Create(title, s.Workspace)
	fork := a.mgr.Session(nid)
	if fork == nil {
		return nil
	}
	fork.Goal = s.Goal
	fork.Mode = s.Mode
	fork.Skill = s.Skill
	fork.Style = s.Style
	fork.Rules = s.Rules
	fork.Autonomy = s.Autonomy
	fork.Budget = s.Budget
	fork.Transcript = append(fork.Transcript, s.Transcript...)
	if duplicate {
		fork.Draft = s.Draft
		fork.Attachments = append([]Attachment(nil), s.Attachments...)
	}
	a.afterTabSwitch()
	if duplicate {
		a.status = "Duplicated: " + s.Title
	} else {
		a.status = "Forked: " + s.Title
	}
	return nil
}

// ApproveAlways resolves the pending approval and adds its tool to the
// custom allow-list, so the same tool does not ask again this session.
func (a *App) ApproveAlways() []Command {
	s := a.mgr.ActiveSession()
	if s == nil || len(s.PendingApprovals) == 0 {
		a.status = "Nothing awaiting approval"
		return nil
	}
	p := s.PendingApprovals[0]
	a.SetToolAllowed(p.Tool, true)
	cmds := a.Decide(p.CallID, true)
	a.status = "Approved " + p.Tool + " · always allowing it from now on"
	return cmds
}

// RenameSession gives a tab a new name. An empty name is ignored rather than
// leaving the tab nameless.
func (a *App) RenameSession(id, title string) {
	s := a.mgr.Session(id)
	if s == nil {
		return
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return
	}
	if r := []rune(title); len(r) > 60 {
		title = string(r[:60]) + "…"
	}
	s.Title = title
	_ = SaveWorkbench(a.mgr)
}

// Stop cancels the run in the active session.
func (a *App) Stop() []Command {
	s := a.mgr.ActiveSession()
	if s == nil || s.ActiveTask == "" {
		a.status = "No active run to stop"
		return nil
	}
	return []Command{{Kind: EffectCancelRun, Session: s.ID, TaskID: s.ActiveTask}}
}

// Decide resolves one pending approval by call id.
func (a *App) Decide(callID string, approve bool) []Command {
	s := a.mgr.ActiveSession()
	if s == nil || len(s.PendingApprovals) == 0 {
		a.status = "Nothing awaiting approval"
		return nil
	}
	idx := -1
	for i, p := range s.PendingApprovals {
		if p.CallID == callID {
			idx = i
			break
		}
	}
	if idx < 0 {
		// A repeated click or a stale row: the call is already resolved.
		// Deciding a different, still-pending call here would be a silent
		// change of which tool the operator answered.
		a.status = "That approval is no longer waiting"
		return nil
	}
	call := s.PendingApprovals[idx]
	s.PendingApprovals = append(s.PendingApprovals[:idx], s.PendingApprovals[idx+1:]...)
	if len(s.PendingApprovals) > 0 {
		// Another tool is still blocked on the operator.
		s.Status = StatusNeedsInput
	} else {
		s.Status = StatusRunning
	}
	if approve {
		return []Command{{Kind: EffectApprove, CallID: call.CallID}}
	}
	return []Command{{Kind: EffectDeny, CallID: call.CallID, Reason: "denied in the GUI"}}
}

// AnswerQuestion sends the operator's reply back to the agent.
func (a *App) AnswerQuestion(callID, text string) []Command {
	s := a.mgr.ActiveSession()
	if s == nil || s.PendingQuestion == nil || s.PendingQuestion.CallID != callID {
		a.status = "No question is waiting"
		return nil
	}
	s.PendingQuestion = nil
	s.Status = StatusRunning
	s.PushEntry(TranscriptEntry{Kind: EntryUser, Text: text})
	return []Command{{Kind: EffectAnswer, CallID: callID, Reason: text}}
}

// SeedPicker opens the provider/model/effort chooser seeded from the live
// runtime. The window owns the panel, but the cursor belongs to the app: a
// fresh picker must start on what is actually running, not on row zero.
func (a *App) SeedPicker() { a.openPicker() }

// SetPickerRow moves the picker's cursor to a row of a section (0 provider,
// 1 model, 2 effort) and returns the commands that move implies.
func (a *App) SetPickerRow(section, idx int) []Command {
	if a.focus != FocusModelPicker {
		a.openPicker()
	}
	if section < 0 || section > 2 {
		return nil
	}
	n := a.PickerLen(section)
	if n == 0 {
		return nil
	}
	if idx < 0 {
		idx = 0
	}
	if idx >= n {
		idx = n - 1
	}
	a.pickerIdx[section] = idx
	if section == 0 {
		presets := a.availableProviders()
		if idx < len(presets) {
			a.pickerPreset = presets[idx]
		}
		// A new provider means a new model list.
		return a.pickerProviderChanged()
	}
	return nil
}

// SetPickerModel drafts a model by name. The window may have filtered the
// list, so a row's visible position is not its index in the full list; the
// name is the stable handle and the app resolves it here.
func (a *App) SetPickerModel(name string) []Command {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	preset, _, _ := a.PickerDraft()
	for i, m := range a.ModelChoices(preset) {
		if m == name {
			return a.SetPickerRow(1, i)
		}
	}
	a.status = "No model called " + name
	return nil
}

// ApplyPickerSelection commits the provider, model and effort under the cursor.
func (a *App) ApplyPickerSelection() []Command { return a.ApplyPicker() }

// SaveAPIKey stores a provider key and switches the runtime to it.
func (a *App) SaveAPIKey(p ProviderID, key string) []Command {
	a.apiKeyFor = p
	a.apiKeyBuf = key
	a.focus = FocusAPIKey
	return a.saveAPIKey()
}

// ProviderByID parses a provider id for the GUI.
func ProviderByID(id string) (ProviderID, bool) { return ParseProvider(id) }

// EffortByID parses an effort id for the GUI.
func EffortByID(id string) (Effort, bool) {
	switch id {
	case "low", "minimal":
		return EffortLow, true
	case "med", "medium":
		return EffortMedium, true
	case "high":
		return EffortHigh, true
	case "xhigh":
		return EffortXHigh, true
	case "max":
		return EffortMax, true
	}
	return EffortMedium, false
}

// ModeByID parses a mode id for the GUI.
func ModeByID(id string) (Mode, bool) {
	switch id {
	case "plan":
		return ModePlan, true
	case "build":
		return ModeBuild, true
	case "ask":
		// Ask was retired; old references read as Build.
		return ModeBuild, true
	case "review":
		return ModeReview, true
	case "research":
		return ModeResearch, true
	}
	return ModePlan, false
}

// OpenWorkspace resolves the tool sandbox to a directory. It is the one place
// that decides where tools may write.
func OpenWorkspace(dir string) (*Workspace, string) {
	ws, err := NewWorkspace(dir)
	if err != nil {
		// A bad directory must not stop the app from starting; we just lose
		// tools.
		return nil, filepath.Base(dir)
	}
	return ws, filepath.Base(dir)
}

// PickRuntime chooses the runtime at startup: a live provider when one is
// asked for and has a key, otherwise the offline placeholder. It returns the
// runtime and a human note about the choice.
func PickRuntime(keys map[ProviderID]string, provider, model string, ws *Workspace) (Runtime, string) {
	var preset ProviderID
	if provider != "" {
		p, ok := ParseProvider(provider)
		if !ok {
			return nil, "unknown provider " + provider
		}
		preset = p
	} else {
		// Prefer OpenCode when its key is saved (it is the provider the app is
		// built around), then OpenRouter, then the first keyed provider.
		preset = Opencode
		if _, ok := keys[Opencode]; !ok {
			preset = OpenRouter
			if _, ok := keys[OpenRouter]; !ok {
				preset = ""
				for _, p := range AllProviders {
					if p.NeedsKey() && keys[p] != "" {
						preset = p
						break
					}
				}
			}
		}
	}

	if preset == "" {
		return NewOfflineRuntime(),
			"No provider connected — open Settings → Providers to add a key, or run /connect."
	}
	if model == "" {
		model = preset.DefaultModel()
	}
	rt, err := NewLiveRuntime(keys, preset, model, EffortMedium, ws)
	if err != nil {
		return NewOfflineRuntime(), "No provider connected — " + err.Error()
	}
	return rt, fmt.Sprintf("Live: %s:%s — tools are sandboxed to this folder and gated on approval.",
		preset.Label(), model)
}

// RateReport reads the provider's own quota report, if the last call carried
// one. Providers that send no headers get nil — the GUI then shows the
// readout as unavailable rather than inventing numbers.
func RateReport(rt Runtime) *SnapRate {
	live, ok := rt.(*LiveRuntime)
	if !ok {
		return nil
	}
	r := live.rateLimit()
	if r == nil {
		return nil
	}
	return &SnapRate{Limit: r.Limit, Remaining: r.Remaining, Reset: r.Reset}
}
