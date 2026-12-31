package mech

import (
	"fmt"
	"strings"
	"time"
)

// This file holds the app's own commands: sending a prompt, closing a tab,
// running a slash command. The desktop window drives them through the same
// methods, so there is one implementation of each.

// Submit sends the composer contents.
func (a *App) Submit() []Command { return a.submit() }

// submit sends the composer contents.
func (a *App) submit() []Command {
	s := a.mgr.ActiveSession()
	if s == nil {
		return nil
	}
	line := strings.TrimSpace(s.Draft)
	if line == "" && len(s.Attachments) == 0 {
		return nil
	}
	if strings.HasPrefix(line, "/") {
		s.Draft = ""
		return a.runSlash(s.ID, line)
	}
	// One run per session. Accepting a second prompt here pushes a user row for
	// work that can never start (the registry refuses the task) and makes the
	// transcript look like two prompts were sent while only one ran.
	if s.Status == StatusRunning || s.Status == StatusNeedsInput || s.ActiveTask != "" {
		a.status = "A run is already active in this session — stop it first"
		return nil
	}
	// A 429 pause is spent in the composer, not in a request: echoing the
	// prompt first would claim work the provider never saw.
	if c, ok := a.runtime.(interface {
		Cooldown() (time.Duration, string)
	}); ok {
		if left, why := c.Cooldown(); left > 0 {
			a.status = fmt.Sprintf("%s is rate limiting this key — try again in %s",
				a.CurrentProvider().Label(), waitLabel(left))
			if why != "" {
				a.status += ": " + why
			}
			return nil
		}
	}
	// A budget is a budget: a session that has spent its allowance stops
	// before the request, not after.
	if s.Budget > 0 {
		spent := a.usage(s.ID)
		if s.Spent > spent {
			// What the session has already recorded counts, even if the
			// runtime does not know the number.
			spent = s.Spent
		}
		s.Spent = spent
		if spent >= s.Budget {
			a.status = fmt.Sprintf("This session has spent its budget (%d of %d tokens) — /budget none to lift it",
				spent, s.Budget)
			return nil
		}
	}
	// History before the push: History() keeps an unanswered user row as a
	// pending turn, so pushing first would replay this prompt twice.
	history := a.mgr.History(s.ID)
	// Read the attached files before touching the transcript or the draft:
	// a file that vanished must leave the operator's prompt intact.
	atts := append([]Attachment(nil), s.Attachments...)
	display := line
	if display == "" {
		display = "Please look at the attached file(s)."
	}
	extra, images, err := attachmentPayload(atts)
	if err != nil {
		a.status = err.Error()
		return nil
	}
	s.PushEntry(TranscriptEntry{Kind: EntryUser, Text: display, Attachments: atts})
	s.Draft = ""
	s.Attachments = nil
	// A tab that has never been used takes its name from the first prompt, so
	// a workspace full of "New session" tabs is still readable.
	if s.Title == "Welcome" || s.Title == "New session" {
		s.Title = shortTitle(display)
		_ = SaveWorkbench(a.mgr)
	}
	mode := s.Mode
	return []Command{{Kind: EffectStartRun, Session: s.ID, Prompt: a.promptWithGoal(s, display+extra), Mode: mode, History: history, Images: images}}
}

// promptWithGoal prepends the session's own instructions, so the goal the
// operator set, the project's rules, the chosen style and the selected skill
// are something the model actually reads instead of labels in the chrome. The
// transcript still shows the prompt on its own.
func (a *App) promptWithGoal(s *Session, line string) string {
	var b strings.Builder
	if goal := strings.TrimSpace(s.Goal); goal != "" {
		b.WriteString("Session goal: " + goal + "\n\n")
	}
	/* Standing instructions: the session's pinned copy if /rules loaded
	   one, otherwise whatever the workspace (and profile) provide right
	   now — AGENTS.md and friends load themselves, no command needed. */
	rules := strings.TrimSpace(s.Rules)
	if rules == "" {
		rules = a.projectRules()
	}
	if rules != "" {
		b.WriteString("Project rules:\n" + rules + "\n\n")
	}
	if ctx := ProjectContext(a.workspace); ctx != "" {
		b.WriteString("Project context:\n" + ctx + "\n\n")
	}
	if mem := strings.TrimSpace(LoadMemory()); mem != "" {
		b.WriteString("Long-term memory:\n" + truncateRunes(mem, 8000) + "\n\n")
	}
	if prof := strings.TrimSpace(LoadUserProfile()); prof != "" {
		b.WriteString("Operator profile:\n" + truncateRunes(prof, 4000) + "\n\n")
	}
	if style := strings.TrimSpace(s.Style); style != "" {
		b.WriteString("Style for this session: " + style + "\n\n")
	}
	if autonomy := strings.TrimSpace(s.Autonomy); autonomy != "" {
		b.WriteString(autonomyLine(autonomy) + "\n\n")
	}
	if sk, ok := a.settings.FindSkill(s.Skill); ok && sk.Prompt != "" {
		b.WriteString("Skill — " + sk.Name + ":\n" + sk.Prompt + "\n\n")
	}
	b.WriteString(line)
	return b.String()
}

// shortTitle makes a tab title out of a prompt: a few words on one line.
func shortTitle(line string) string {
	t := strings.Join(strings.Fields(line), " ")
	r := []rune(t)
	if len(r) > 40 {
		return string(r[:40]) + "…"
	}
	return t
}

// closeTab closes the active session.
func (a *App) closeTab() []Command {
	return a.closeOne(a.mgr.ActiveSession(), false)
}

// closeOne closes a tab, asking twice when it holds unsent text: the text is
// kept and the status says what to do, so a stray close cannot lose a
// paragraph. The confirmation is bound to the session named, so a close
// request for one tab cannot spend another tab's confirmation.
func (a *App) closeOne(s *Session, force bool) []Command {
	if s == nil {
		return nil
	}
	draft := s.Draft
	atts := s.Attachments
	if s.HasDraft() || len(atts) > 0 {
		if !force && a.closeArmedID != s.ID {
			a.closeArmedID = s.ID
			a.status = "This session has unsent text or attachments — close again to discard them"
			return nil
		}
		s.Draft = ""
		s.Attachments = nil
	}
	a.closeArmedID = ""
	cmds, closed := a.closeSession(s)
	if !closed {
		// The manager refused the close (the last session, or one with a
		// pending approval). Clearing the draft was only meant for a close
		// that happened; put the operator's unsent work back.
		s.Draft = draft
		s.Attachments = atts
		return nil
	}
	if len(atts) > 0 {
		a.discardAttachments(&Session{Attachments: atts})
	}
	return cmds
}

// closeSession closes a tab and stops its run.
func (a *App) closeSession(s *Session) ([]Command, bool) {
	if s == nil {
		return nil, false
	}
	task := s.ActiveTask
	if err := a.mgr.Close(s.ID); err != nil {
		a.status = err.Error()
		return nil, false
	}
	a.afterTabSwitch()
	if task != "" {
		// Closing a running tab must stop the run: the provider would keep
		// billing for work nobody can see any more.
		return []Command{{Kind: EffectCancelRun, Session: s.ID, TaskID: task}}, true
	}
	return nil, true
}

func (a *App) afterTabSwitch() {
	a.scroll = 0
	// Match counts are per transcript, so a tab switch invalidates them.
	a.refreshSearch()
	// A crash should reopen the window the operator was last looking at.
	_ = SaveWorkbench(a.mgr)
}

func trimLastRune(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return string(r[:len(r)-1])
}

func (a *App) activeWorkspace() string {
	if s := a.mgr.ActiveSession(); s != nil && s.Workspace != "" {
		return s.Workspace
	}
	if len(a.mgr.Tabs) > 0 {
		return a.mgr.Tabs[0].Workspace
	}
	return "workspace"
}

// runSlash executes a slash command.
func (a *App) runSlash(sessionID, line string) []Command {
	fields := strings.Fields(line)
	cmd := fields[0]
	args := fields[1:]
	switch cmd {
	case "/connect":
		if len(args) == 0 {
			// Bare /connect opens the menu; the old Rust version dumped a text
			// block and left you to find the picker yourself.
			a.openPicker()
			a.pickerSection = 0
			a.status = "Pick a provider · Enter to choose · one without a key will ask for it"
			return nil
		}
		p, ok := ParseProvider(args[0])
		if !ok {
			a.status = "Unknown provider " + args[0] + " — /connect lists providers"
			return nil
		}
		for i, candidate := range a.availableProviders() {
			if candidate == p {
				a.pickerIdx[0] = i
				a.pickerPreset = p
				break
			}
		}
		// Fresh provider means a fresh model cursor: the old index belongs
		// to a different list length.
		a.pickerIdx[1] = 0
		a.pickerSection = 0
		a.focus = FocusModelPicker
		return a.pickerProviderChanged()

	case "/model":
		if len(args) == 0 {
			p := a.CurrentProvider()
			if p == Offline {
				a.openPicker()
				a.pickerSection = 0
				a.status = "No provider connected — choose one first"
				return nil
			}
			a.modelsLoading = true
			return []Command{{Kind: EffectFetchModels, Provider: p}}
		}
		return a.cmdModelDirect(args)

	case "/keys":
		return a.cmdKeys(args)

	case "/mode":
		s := a.mgr.Session(sessionID)
		if s == nil {
			return nil
		}
		if len(args) == 0 {
			// Cycle the roster modes (plan, build). Review/Research are
			// skills now; they are picked from the skills menu, not cycled.
			for i, m := range AllModes {
				if m == s.Mode {
					s.Mode = AllModes[(i+1)%len(AllModes)]
					s.Skill = skillIDForMode(s.Mode)
					break
				}
			}
			a.status = "Mode: " + s.Mode.Label()
			return nil
		}
		for _, m := range AllModes {
			if strings.EqualFold(m.Label(), args[0]) {
				s.Mode = m
				s.Skill = skillIDForMode(m)
				a.status = "Mode: " + m.Label()
				return nil
			}
		}
		/* Review/Research are skills, not roster modes, but typing their
		   name still selects the gated mode they imply. */
		if m, ok := ModeByID(args[0]); ok {
			s.Mode = m
			s.Skill = skillIDForMode(m)
			a.status = "Mode: " + m.Label()
			return nil
		}
		a.status = "Unknown mode " + args[0]
		return nil

	case "/workspace":
		// the path may hold spaces, so take the rest of the line
		rest := strings.TrimSpace(strings.TrimPrefix(line, cmd))
		if rest == "" {
			a.status = "Workspace: " + a.workspaceRoot()
			return nil
		}
		if err := a.SetWorkspace(rest); err != nil {
			a.status = "Workspace: " + err.Error()
		}
		return nil
	case "/goal":
		s := a.mgr.Session(sessionID)
		if s == nil {
			return nil
		}
		if len(args) == 0 {
			if s.Goal == "" {
				a.status = "No goal set"
			} else {
				a.pushSystem("Goal: " + s.Goal)
			}
			return nil
		}
		s.Goal = strings.Join(args, " ")
		a.pushSystem("Goal set: " + s.Goal)
		return nil

	case "/clear":
		s := a.mgr.Session(sessionID)
		if s != nil {
			s.Transcript = nil
		}
		a.pushSystem("Transcript cleared")
		// The match count belongs to the transcript that was just emptied.
		a.refreshSearch()
		return nil

	case "/tools":
		// One line each: a system row with an embedded newline would break the
		// terminal's row arithmetic.
		a.pushSystem("Tools the model may call (BUILD mode only, each behind an approval): " +
			strings.Join(AllowedTools, ", "))
		a.pushSystem("A delegated subagent may only read: " + strings.Join(ReadOnlyTools, ", "))
		return nil

	case "/rename":
		s := a.mgr.Session(sessionID)
		if s == nil {
			return nil
		}
		name := strings.Join(args, " ")
		if name == "" {
			a.pushSystem("This session is called: " + s.Title)
			return nil
		}
		a.RenameSession(s.ID, name)
		a.pushSystem("Renamed to: " + s.Title)
		return nil

	case "/fork":
		// A branch of the conversation: the same history, its own tab.
		s := a.mgr.Session(sessionID)
		if s == nil {
			return nil
		}
		id := a.mgr.Create(s.Title+" (fork)", s.Workspace)
		fork := a.mgr.Session(id)
		if fork == nil {
			return nil
		}
		fork.Goal = s.Goal
		fork.Mode = s.Mode
		fork.Skill = s.Skill
		fork.Transcript = append(fork.Transcript, s.Transcript...)
		a.afterTabSwitch()
		a.pushSystem("Forked into a new session")
		return nil

	case "/export":
		return a.cmdExport(args)

	case "/theme":
		return a.cmdTheme(args)

	case "/compact":
		a.prefs.Compact = !a.prefs.Compact
		a.status = "Compact mode: " + onOff(a.prefs.Compact)
		return nil

	case "/font":
		return a.cmdFont(args)

	case "/layout":
		return a.cmdLayout(args)

	case "/profile":
		return a.cmdProfile(args)

	case "/style":
		s := a.mgr.Session(sessionID)
		if s == nil {
			return nil
		}
		if len(args) == 0 {
			a.pushSystem("Style for this session: " + orNone(s.Style))
			return nil
		}
		s.Style = strings.Join(args, " ")
		a.pushSystem("Style set: " + s.Style)
		return nil

	case "/rules":
		s := a.mgr.Session(sessionID)
		if s == nil {
			return nil
		}
		rules := a.projectRules()
		if rules == "" {
			s.Rules = ""
			a.pushSystem("No project instructions found (looking for AGENTS.md, .mech/rules.md, MECH_RULES.md — they load automatically when present)")
			return nil
		}
		s.Rules = rules
		a.pushSystem("Loaded the project rules (" + itoa(len(rules)) + " characters)")
		return nil

	case "/memory":
		if len(args) == 0 {
			if mem := LoadMemory(); mem != "" {
				a.pushSystem("Long-term memory:\n" + mem)
			} else {
				a.pushSystem("Long-term memory is empty — /memory add <fact> to save one (the remember tool does the same mid-run)")
			}
			return nil
		}
		switch args[0] {
		case "add":
			text := strings.Join(args[1:], " ")
			if strings.TrimSpace(text) == "" {
				a.pushSystem("Usage: /memory add <fact>")
				return nil
			}
			if err := AddMemory(text); err != nil {
				a.pushSystem("Memory: " + err.Error())
			} else {
				a.pushSystem("Remembered: " + strings.TrimSpace(text))
			}
		case "clear":
			if err := ClearMemory(); err != nil {
				a.pushSystem("Memory: " + err.Error())
			} else {
				a.pushSystem("Long-term memory cleared")
			}
		default:
			a.pushSystem("Usage: /memory [add <fact> | clear]")
		}
		return nil

	case "/undo":
		if a.workspace == nil {
			a.pushSystem("No workspace open — nothing to undo")
			return nil
		}
		summary, restored, err := RestoreLatestSnapshot(a.workspace)
		switch {
		case err != nil:
			a.pushSystem("Undo failed: " + err.Error())
		case !restored:
			a.pushSystem("No snapshots yet — file edits are snapshotted before they run, then /undo restores the last one")
		default:
			a.pushSystem("Undid the last file change: " + summary)
		}
		return nil

	case "/snapshots":
		if a.workspace == nil {
			a.pushSystem("No workspace open")
			return nil
		}
		a.pushSystem(fmt.Sprintf("%d snapshot(s) stored for this workspace (file tools only; shell/git changes aren't captured). /undo restores the newest.", SnapshotCount(a.workspace)))
		return nil

	case "/redo":
		if a.workspace == nil {
			a.pushSystem("No workspace open — nothing to redo")
			return nil
		}
		summary, restored, err := RestoreLatestSnapshot(a.workspace)
		switch {
		case err != nil:
			a.pushSystem("Redo failed: " + err.Error())
		case !restored:
			a.pushSystem("Nothing to redo — /undo first, then /redo re-applies it")
		default:
			a.pushSystem("Redid the last undone change: " + summary)
		}
		return nil

	case "/mcp":
		defaultMCP.Start(a.workspace)
		if len(args) > 0 && args[0] == "reload" {
			defaultMCP.Reload(a.workspace)
			a.pushSystem("MCP servers reloading — tools appear as handshakes land; /mcp shows status")
			return nil
		}
		lines := defaultMCP.StatusLines()
		if len(lines) == 0 {
			a.pushSystem("No MCP servers configured. Add mcp.json to %LOCALAPPDATA%\\mech or .mech\\mcp.json in the workspace: {\"mcpServers\":{\"name\":{\"command\":\"npx\",\"args\":[\"-y\",\"pkg\"]}}}")
			return nil
		}
		a.pushSystem("MCP servers:\n" + strings.Join(lines, "\n"))
		return nil

	case "/plugin":
		if len(args) == 0 {
			defaultPlugins.Start(a.workspace)
			lines := defaultPlugins.StatusLines()
			if len(lines) == 0 {
				a.pushSystem("No plugins configured. /plugin install <npm-name> (run via npx) or /plugin install ./path.js (run via node) to add one")
				return nil
			}
			a.pushSystem("Plugins:\n" + strings.Join(lines, "\n"))
			return nil
		}
		switch args[0] {
		case "install":
			if len(args) < 2 {
				a.pushSystem("Usage: /plugin install <npm-name | ./path.js>")
				return nil
			}
			name, err := PluginInstall(args[1])
			if err != nil {
				a.pushSystem("Plugin install failed: " + err.Error())
				return nil
			}
			defaultPlugins.Reload(a.workspace)
			a.pushSystem("Installed plugin " + name + " — starting it now; /plugin shows status")
		case "remove":
			if len(args) < 2 {
				a.pushSystem("Usage: /plugin remove <name>")
				return nil
			}
			if err := PluginRemove(args[1]); err != nil {
				a.pushSystem("Plugin remove failed: " + err.Error())
				return nil
			}
			defaultPlugins.Reload(a.workspace)
			a.pushSystem("Removed plugin " + args[1])
		case "reload":
			defaultPlugins.Reload(a.workspace)
			a.pushSystem("Plugins reloading — tools appear as handshakes land; /plugin shows status")
		default:
			a.pushSystem("Usage: /plugin [install <npm-name | ./path.js> | remove <name> | reload]")
		}
		return nil

	case "/cronjob":
		if len(args) == 0 {
			if text, err := a.CronAction("list", "", "", "", "", ""); err == nil {
				a.pushSystem(text)
			}
			return nil
		}
		switch args[0] {
		case "add":
			if len(args) < 3 {
				a.pushSystem("Usage: /cronjob add <schedule> <prompt...> (e.g. /cronjob add @daily tell me the weather in Seattle)")
				return nil
			}
			text, err := a.CronAction("create", "", "", args[1], strings.Join(args[2:], " "), "")
			if err != nil {
				a.pushSystem("Cron: " + err.Error())
			} else {
				a.pushSystem(text)
			}
		case "remove", "pause", "resume", "run":
			if len(args) < 2 {
				a.pushSystem("Usage: /cronjob " + args[0] + " <id>")
				return nil
			}
			text, err := a.CronAction(args[0], args[1], "", "", "", "")
			if err != nil {
				a.pushSystem("Cron: " + err.Error())
			} else {
				a.pushSystem(text)
			}
		default:
			a.pushSystem("Usage: /cronjob [add <schedule> <prompt> | remove|pause|resume|run <id>]")
		}
		return nil

	case "/bundles":
		if len(args) > 0 && args[0] == "install" {
			if len(args) < 2 {
				a.pushSystem("Usage: /bundles install <id> — see /bundles")
				return nil
			}
			if _, err := a.ApplyBundle(args[1]); err != nil {
				a.pushSystem("Bundle install failed: " + err.Error())
			}
			return nil
		}
		lines := []string{"Bundles — click Install in the Bundles panel (or /bundles install <id>):"}
		for _, b := range BuiltinBundles() {
			state := "available"
			if a.bundleInstalled(b) {
				state = "installed"
			}
			lines = append(lines, fmt.Sprintf("%s (%s) — %s [%s]", b.ID, b.Name, b.Description, state))
		}
		a.pushSystem(strings.Join(lines, "\n"))
		return nil

	case "/autonomy":
		s := a.mgr.Session(sessionID)
		if s == nil {
			return nil
		}
		if len(args) == 0 {
			a.pushSystem("Autonomy: " + orNone(s.Autonomy))
			return nil
		}
		level := strings.ToLower(args[0])
		switch level {
		case "low", "med", "medium", "high":
			s.Autonomy = level
			a.pushSystem("Autonomy: " + level)
		default:
			a.status = "Usage: /autonomy low|med|high"
		}
		return nil

	case "/budget":
		return a.cmdBudget(sessionID, args)

	case "/compare":
		return a.cmdCompare(args)

	case "/notes":
		return a.cmdNotes(args)

	case "/templates":
		return a.cmdTemplates(args)

	case "/status":
		return a.cmdStatus(sessionID)

	case "/speedtest":
		return a.cmdSpeedTest(sessionID)

	case "/pin":
		return a.cmdPin(sessionID, args)

	case "/replay":
		return a.cmdReplay(sessionID)

	case "/history":
		return a.cmdHistory(sessionID)

	case "/resume":
		return a.cmdResume(args)

	case "/keybinds":
		a.pushSystem(keybindLines())
		return nil

	case "/new":
		a.mgr.Create("New session", a.activeWorkspace())
		a.afterTabSwitch()
		return nil

	case "/close":
		return a.closeTab()

	case "/effort":
		return a.cmdEffort(args)

	case "/quit":
		a.quit = true
		return []Command{{Kind: EffectShutdown}}

	case "/help":
		a.status = "Type /tools to see the tool surface · /mode to switch · /goal to set the goal"
		return nil

	default:
		/* Custom commands (.mech/commands/*.md): expand the template
		   with the arguments and submit it as the prompt. Depth-guarded
		   so a template that starts with its own name cannot recurse. */
		if a.customDepth == 0 {
			if tmpl, ok := a.customCommand(strings.TrimPrefix(cmd, "/")); ok {
				if s := a.mgr.Session(sessionID); s != nil {
					joined := strings.Join(args, " ")
					expanded := strings.ReplaceAll(strings.ReplaceAll(tmpl, "$ARGUMENTS", joined), "{{args}}", joined)
					s.Draft = expanded
					a.customDepth++
					cmds := a.submit()
					a.customDepth--
					return cmds
				}
			}
		}
		a.status = "Unknown command " + cmd + " — try /help"
	}
	return nil
}

// cmdKeys lists saved keys or revokes one. Saved keys are durable, so revoking
// them needs a UI.
func (a *App) cmdKeys(args []string) []Command {
	if len(args) > 0 && args[0] == "forget" {
		if len(args) < 2 {
			a.status = "Usage: /keys forget <provider>"
			return nil
		}
		p, ok := ParseProvider(args[1])
		if !ok {
			a.status = "Unknown provider " + args[1]
			return nil
		}
		if err := ForgetKey(p); err != nil {
			a.status = "Could not remove key: " + err.Error()
			return nil
		}
		a.pushSystem("Removed saved key for " + p.Label())
		if a.CurrentProvider() == p {
			a.SetRuntime(NewOfflineRuntime())
			return []Command{{Kind: EffectShutdown}}
		}
		return nil
	}
	saved := LoadKeys()
	if len(saved) == 0 {
		a.pushSystem("No saved keys. /connect stores one when you connect.")
		return nil
	}
	var b strings.Builder
	b.WriteString("Saved keys (encrypted with Windows DPAPI):")
	for _, p := range AllProviders {
		if _, ok := saved[p]; ok {
			b.WriteString("\n  " + p.Label() + " — saved")
		}
	}
	b.WriteString("\nRemove with: /keys forget <provider>")
	a.pushSystem(b.String())
	return nil
}

// cmdModelDirect implements "/model <provider> <id>" and "/model <id>".
// The picker stays the visual path; this is the scriptable one.
func (a *App) cmdModelDirect(args []string) []Command {
	var preset ProviderID
	var model string
	if p, ok := ParseProvider(args[0]); ok && len(args) >= 2 {
		preset, model = p, strings.Join(args[1:], " ")
	} else if len(args) == 1 {
		preset, model = a.CurrentProvider(), args[0]
		if preset == Offline {
			a.status = "No provider connected — choose one first"
			return nil
		}
	} else {
		a.status = "Usage: /model [<provider>] <id>"
		return nil
	}
	model = strings.TrimSpace(model)
	if model == "" {
		a.status = "Usage: /model [<provider>] <id>"
		return nil
	}
	if preset.NeedsKey() && !a.hasKey(preset) {
		a.apiKeyFor = preset
		a.apiKeyBuf = ""
		a.focus = FocusAPIKey
		a.status = "Paste your " + preset.Label() + " key and press Enter"
		return nil
	}
	if live, ok := a.runtime.(*LiveRuntime); ok {
		if err := live.SetTarget(preset, model); err != nil {
			a.status = "Could not switch runtime: " + err.Error()
			return nil
		}
		a.rememberTarget()
		a.focus = FocusComposer
		a.status = "Runtime: " + preset.Label() + ":" + model
		return nil
	}
	ws := a.workspace
	rt, err := NewLiveRuntime(LoadAllKeys(), preset, model, a.Effort(), ws)
	if err != nil {
		a.status = "Could not go live: " + err.Error()
		return nil
	}
	a.SetRuntime(rt)
	a.rememberTarget()
	a.focus = FocusComposer
	a.status = "Runtime: " + preset.Label() + ":" + model
	return []Command{{Kind: EffectShutdown}}
}

// cmdEffort implements "/effort low|med|medium|high".
func (a *App) cmdEffort(args []string) []Command {
	if len(args) == 0 {
		a.status = "Effort: " + a.Effort().Label() + " — usage: /effort low|med|high"
		return nil
	}
	var e Effort
	switch strings.ToLower(args[0]) {
	case "low":
		e = EffortLow
	case "med", "medium":
		e = EffortMedium
	case "high":
		e = EffortHigh
	default:
		a.status = "Unknown effort " + args[0] + " — low|med|high"
		return nil
	}
	a.setEffort(e)
	a.status = "Effort: " + e.Label()
	return nil
}

// saveAPIKey stores the key in the buffer and switches the runtime to its
// provider. The key never reaches the transcript.
func (a *App) saveAPIKey() []Command {
	key := strings.TrimSpace(a.apiKeyBuf)
	if key == "" {
		a.status = "Key is empty — paste one first"
		return nil
	}
	preset := a.apiKeyFor
	savedErr := SaveKey(preset, key)
	a.apiKeyBuf = ""
	a.focus = FocusComposer

	ws := a.workspace
	rt, err := NewLiveRuntime(LoadAllKeys(), preset, preset.DefaultModel(), a.Effort(), ws)
	if err != nil {
		a.status = "Could not connect: " + err.Error()
		return nil
	}
	a.SetRuntime(rt)
	a.rememberTarget()
	a.status = fmt.Sprintf("Connected: %s · %s", preset.Label(), preset.DefaultModel())
	if savedErr != nil {
		a.status += " (key NOT saved: " + savedErr.Error() + ")"
	}
	a.pushSystem(fmt.Sprintf("Connected to %s (%s)", preset.Label(), preset.DefaultModel()))
	// The new provider's catalog lands quietly in the background, so the
	// picker already knows its models instead of showing fallbacks.
	return []Command{
		{Kind: EffectShutdown},
		{Kind: EffectFetchModels, Provider: preset, Quiet: true},
	}
}

// slashCommand is one palette entry. The palette is built from this table so
// it cannot drift from the switch in runSlash.
type slashCommand struct{ name, hint string }

var slashCommands = []slashCommand{
	{"connect", "connect a provider (menu, then paste key)"},
	{"keys", "list or forget saved keys"},
	{"model", "pick provider, live model, then effort"},
	{"effort", "set reasoning effort directly"},
	{"mode", "set the mode: plan, build, review or research"},
	{"goal", "show or set the session goal"},
	{"style", "set the style for this session"},
	{"rules", "load the project's own rules"},
	{"memory", "persistent memory: view, add, clear"},
	{"undo", "restore files from before the last tool edit"},
	{"redo", "re-apply the last undone file change"},
	{"snapshots", "list stored file snapshots"},
	{"mcp", "MCP servers: status and tools (/mcp reload to restart)"},
	{"plugin", "plugins: list, install (npm/npx), remove, reload"},
	{"bundles", "install skill + MCP + plugin bundles in one click"},
	{"cronjob", "scheduled prompts: list, add, remove, pause, resume, run"},
	{"autonomy", "how independently the agent may work"},
	{"budget", "cap the tokens this session may spend"},
	{"tools", "list the tools the model may call"},
	{"profile", "apply a saved way of working"},
	{"theme", "dark, light or system"},
	{"layout", "wide, focus or inspector"},
	{"font", "the composer's font size"},
	{"compact", "toggle the compact transcript"},
	{"templates", "reusable prompt templates"},
	{"notes", "the project's own notes"},
	{"compare", "compare two files"},
	{"pin", "pin a message"},
	{"replay", "replay the last run's tool calls"},
	{"history", "browse this conversation"},
	{"export", "export the conversation"},
	{"fork", "branch this conversation"},
	{"resume", "open a saved conversation"},
	{"rename", "rename this session"},
	{"status", "a compact overview"},
	{"speedtest", "Ookla but tok/s — measure this model's speed"},
	{"keybinds", "the keyboard shortcuts"},
	{"new", "open another session"},
	{"workspace", "point the sandbox at another folder"},
	{"close", "close this session"},
	{"help", "what the commands are"},
	{"clear", "clear the transcript"},
	{"quit", "exit mech"},
}
