package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sync"

	"mech"

	wruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// App is the desktop backend. It owns the mech app, the runtime host and the
// JSON API the window talks to.
//
// The window never reaches into the app directly: it posts an action and gets
// a snapshot back. One path in, one path out, so the front end cannot see
// half-applied state.
type App struct {
	ctx  context.Context
	app  *mech.App
	host *mech.Host
	ws   *mech.Workspace

	mu   sync.Mutex
	done chan struct{}

	// bootOnce makes the first API request and OnStartup race harmless: both
	// may ask for boot, only one runs it. Before this, a window that fetched
	// state a moment too early could reach a nil host.
	bootOnce sync.Once

	// restoreW and restoreH remember the window size from before full
	// screen, so leaving it can put the window back exactly.
	restoreW int
	restoreH int

	// startupDir, when set from the command line (flag, positional arg,
	// env, or a terminal launch's cwd), wins over the saved workspace.
	startupDir string
}

// NewApp creates the backend before the window exists.
func NewApp() *App {
	return &App{done: make(chan struct{})}
}

// startup boots the runtime and starts the event pump. Wails calls it once
// the window is up; the headless server calls it directly.
func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	a.ensureBoot()
}

// ensureBoot builds the app once. The window's first state fetch and Wails'
// OnStartup can arrive in either order; both are safe now.
func (a *App) ensureBoot() {
	a.bootOnce.Do(a.boot)
}

// boot builds the workspace, the runtime and the app.
func (a *App) boot() {
	cwd, err := os.Getwd()
	if err != nil {
		cwd = "."
	}
	// A fresh install opens the documented sandbox; later launches reopen the
	// folder the operator last chose.
	fallback := mech.DefaultSandbox()
	if fallback == "" {
		fallback = cwd
	}
	saved := mech.LoadSettings()
	dir := mech.StartupWorkspace(fallback)
	if a.startupDir != "" {
		// Launched at a place (`mech <dir>`, -workspace, MECH_WORKSPACE, or
		// from a terminal in that folder): open there and remember it.
		dir = a.startupDir
		_ = mech.SaveWorkspace(dir)
		saved.Workspace = dir
	}
	ws, wsLabel := mech.OpenWorkspace(dir)
	if ws == nil {
		// The saved path vanished between launches. Fall back to the sandbox
		// rather than starting with no tools.
		dir = fallback
		ws, wsLabel = mech.OpenWorkspace(dir)
	}
	if saved.Workspace == "" {
		// Remember where the first launch opened so Settings can tell the
		// difference between "the default" and "somewhere I chose".
		_ = mech.SaveWorkspace(dir)
		saved.Workspace = dir
	}
	keys := mech.LoadAllKeys()
	rt, note := mech.PickRuntime(keys, saved.Provider, saved.Model, ws)
	if rt == nil {
		rt = mech.NewOfflineRuntime()
		note = "No provider connected: " + note
	}
	app := mech.NewApp(rt, ws, wsLabel)
	// The saved look, sound, compression and skills belong to the app before
	// the first snapshot is served.
	app.ApplySettings(saved)
	// Last launch's fetched catalogs hydrate the picker instantly; the
	// prefetch below refreshes them in the background.
	app.ApplyModelCache(mech.LoadModelCache())
	// Restore the effort last chosen alongside the saved provider/model.
	if e, ok := mech.EffortByID(saved.Effort); ok {
		app.SetEffortLevel(e)
	}
	// Reopen the tabs the previous window left behind. This is why every tab
	// change saves the workbench: a crash or a normal quit both land here.
	app.RestoreWorkbench()
	app.StartCronScheduler()
	if note != "" {
		app.PushSystem(note)
	}
	a.ws = ws
	a.app = app
	a.host = mech.NewHost(app, rt)
	go a.host.Pump(a.done)
	// Prefetch every connected provider's model catalog now, in the
	// background, so the picker opens on the real list instead of the
	// built-in fallback while a fetch is still in flight. Each fetch is a
	// network call that can take seconds, so none of them may hold up boot.
	for _, c := range app.BootCommands() {
		go a.host.Run(c)
	}
}

// shutdown stops the runtime pump and keeps the workbench as it was left.
func (a *App) shutdown(ctx context.Context) {
	if a.ctx != nil {
		if w, h := wruntime.WindowGetSize(a.ctx); w > 0 && h > 0 {
			_ = mech.UpdateSettings(func(s *mech.Settings) {
				s.WindowWidth = w
				s.WindowHeight = h
			})
		}
	}
	select {
	case <-a.done:
	default:
		close(a.done)
	}
	if a.app != nil {
		// Drafts are part of the promise that a close cannot lose typed
		// text, so quitting saves them too. The host guard is still up here:
		// the poll may be reading the same sessions.
		if a.host != nil {
			a.host.Do(func() {
				_ = mech.SaveSessions(a.app.Manager())
				_ = mech.SaveWorkbench(a.app.Manager())
			})
		}
		if rt := a.app.Runtime(); rt != nil {
			rt.Close()
		}
	}
}

// toggleFullscreen flips the native window between full screen and its
// previous size. Headless mode has no window — and Wails' runtime aborts the
// process when asked for one — so the action is a no-op there.
func (a *App) toggleFullscreen() {
	if a.ctx == nil {
		return
	}
	if wruntime.WindowIsFullscreen(a.ctx) {
		wruntime.WindowUnfullscreen(a.ctx)
		a.refitWindow()
		return
	}
	// Remember the size so leaving full screen can put it back exactly.
	if w, h := wruntime.WindowGetSize(a.ctx); w > 0 && h > 0 {
		a.restoreW, a.restoreH = w, h
	}
	wruntime.WindowFullscreen(a.ctx)
}

// refitWindow re-applies the window size after leaving full screen.
//
// The WebView2 surface keeps the fullscreen viewport until the window is
// resized, which left the bottom of the app — the composer — off screen. The
// size is also clamped to the screen: a window that was already taller than
// the display must not come back taller still.
func (a *App) refitWindow() {
	if a.ctx == nil {
		return
	}
	w, h := a.restoreW, a.restoreH
	if w <= 0 || h <= 0 {
		w, h = wruntime.WindowGetSize(a.ctx)
	}
	if sw, sh := workArea(); sw > 0 && sh > 0 {
		if w > sw {
			w = sw
		}
		if h > sh {
			h = sh
		}
	}
	if w <= 0 || h <= 0 {
		return
	}
	wruntime.WindowSetSize(a.ctx, w, h)
}

// minimise drops the window out of sight without closing the run.
func (a *App) minimise() {
	if a.ctx == nil {
		return
	}
	wruntime.WindowMinimise(a.ctx)
}

// toggleMaximise is the green light: zoom to the work area, and back to the
// size it came from. Full screen is still F11.
func (a *App) toggleMaximise() {
	if a.ctx == nil {
		return
	}
	wruntime.WindowToggleMaximise(a.ctx)
}

// ---------------------------------------------------------------------------
// The API
// ---------------------------------------------------------------------------

// actReq is one action from the window.
type actReq struct {
	Op    string `json:"op"`
	Value string `json:"value"`
	Index int    `json:"index"`
	Text  string `json:"text"`
	// Settings carries a whole edited settings object; Skill carries one
	// skill the operator added.
	Settings *mech.Settings `json:"settings,omitempty"`
	Skill    *mech.Skill    `json:"skill,omitempty"`
}

// api returns the JSON API. The window and the headless server both mount it,
// so the front end is the same code in both.
func (a *App) api() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/state", func(w http.ResponseWriter, r *http.Request) {
		guard(w, func() { writeJSON(w, a.state()) })
	})
	mux.HandleFunc("/api/act", func(w http.ResponseWriter, r *http.Request) {
		guard(w, func() {
			var req actReq
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			writeJSON(w, a.act(req))
		})
	})
	mux.HandleFunc("/api/saved", func(w http.ResponseWriter, r *http.Request) {
		guard(w, func() { writeJSON(w, mech.SavedSessionList()) })
	})
	// Attachments arrive as base64 JSON. A separate endpoint keeps the act
	// payload small and lets the multipart-heavy part have its own body cap.
	mux.HandleFunc("/api/attach", func(w http.ResponseWriter, r *http.Request) {
		guard(w, func() {
			a.ensureBoot()
			if a.app == nil {
				http.Error(w, "the app is not ready", http.StatusServiceUnavailable)
				return
			}
			if r.Method != http.MethodPost {
				http.Error(w, "POST an attachment", http.StatusMethodNotAllowed)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, mech.MaxAttachRequest)
			var req struct {
				Name string `json:"name"`
				MIME string `json:"mime"`
				Data string `json:"data"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, "bad attachment: "+err.Error(), http.StatusBadRequest)
				return
			}
			data, err := base64.StdEncoding.DecodeString(req.Data)
			if err != nil {
				http.Error(w, "bad attachment data", http.StatusBadRequest)
				return
			}
			var att mech.Attachment
			a.host.Do(func() {
				att, err = a.app.Attach(req.Name, req.MIME, data)
			})
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			writeJSON(w, map[string]string{"id": att.ID})
		})
	})
	mux.HandleFunc("/api/browse", func(w http.ResponseWriter, r *http.Request) {
		guard(w, func() {
			// the native folder picker. There is no window in headless mode.
			if a.ctx == nil {
				http.Error(w, "no folder picker without a window", http.StatusBadRequest)
				return
			}
			dir, err := wruntime.OpenDirectoryDialog(a.ctx, wruntime.OpenDialogOptions{
				Title: "Choose the workspace folder",
			})
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			writeJSON(w, map[string]string{"path": dir})
		})
	})
	// The music library and its import pipeline live in music.go.
	a.mountMusic(mux)
	return mux
}

// guard keeps one bad request from taking the window with it. A panic inside
// a handler is a bug, but the operator should see a failed action, not a dead
// app: recover, log the reason, and answer 500.
func guard(w http.ResponseWriter, fn func()) {
	defer func() {
		if rec := recover(); rec != nil {
			fmt.Fprintf(os.Stderr, "mech api: recovered panic: %v\n", rec)
			http.Error(w, "internal error", http.StatusInternalServerError)
		}
	}()
	fn()
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

// state returns the current snapshot.
func (a *App) state() mech.Snapshot {
	a.ensureBoot()
	if a.host == nil || a.app == nil {
		return mech.EmptySnapshot()
	}
	var snap mech.Snapshot
	a.host.Do(func() {
		snap = a.app.Snapshot()
		snap.Rate = mech.RateReport(a.app.Runtime())
	})
	return snap
}

// act performs one action and returns the new snapshot.
//
// The mutation happens under the host's guard; the commands it produces run
// after the guard is released, because running a command can call back into
// the app.
func (a *App) act(req actReq) mech.Snapshot {
	a.ensureBoot()
	if a.host == nil || a.app == nil {
		return mech.EmptySnapshot()
	}
	var cmds []mech.Command
	var quit bool
	a.host.Do(func() {
		app := a.app
		switch req.Op {
		case "send":
			// The front end owns its overlays, so the app's focus is put
			// back on the composer before a prompt is submitted.
			app.Composer()
			app.SetDraft(req.Value)
			cmds = app.Submit()
		case "approve":
			cmds = app.Decide(req.Value, true)
		case "deny":
			cmds = app.Decide(req.Value, false)
		case "answer":
			// The operator's reply to a question the agent asked.
			cmds = app.AnswerQuestion(req.Value, req.Text)
		case "mode":
			if m, ok := mech.ModeByID(req.Value); ok {
				app.SetMode(m)
			}
		case "effort":
			if e, ok := mech.EffortByID(req.Value); ok {
				app.SetEffortLevel(e)
			}
		case "session":
			app.SelectSession(req.Value)
		case "resume-saved":
			// The switcher sends the saved session's stable id; the index is
			// a fallback for an older window.
			if req.Value != "" {
				cmds = app.ResumeSaved(req.Value)
			} else {
				cmds = app.Resume(req.Index)
			}
		case "new":
			cmds = app.NewSession()
		case "close":
			// Not forced: a session with unsent text asks twice before it
			// is thrown away.
			cmds = app.CloseSession("", false)
		case "close-force":
			// The window already asked. Discard a draft and close the tab
			// named in value; an empty value means the active tab.
			cmds = app.CloseSession(req.Value, true)
		case "composer":
			// A cancelled key prompt leaves the app waiting for a key, which
			// would reopen it on the next poll. Put focus back in the composer.
			app.Composer()
		case "open-picker":
			// Seed the chooser from the running provider before the window
			// shows it, so Apply cannot silently jump to the wrong runtime.
			app.SeedPicker()
		case "approval-mode":
			switch req.Value {
			case "full":
				app.SetApprovalMode(mech.ApprovalFull)
			case "balanced":
				app.SetApprovalMode(mech.ApprovalBalanced)
			case "custom":
				app.SetApprovalMode(mech.ApprovalCustom)
			default:
				app.SetApprovalMode(mech.ApprovalZero)
			}
		case "approval-tool":
			// index 1 allows the tool without asking, 0 asks.
			app.SetToolAllowed(req.Value, req.Index == 1)
		case "rename":
			// The tab's new name travels in the text field, the tab's id in
			// the value field.
			app.RenameSession(req.Value, req.Text)
		case "delete":
			// The tab menu's delete: the same two-step as Ctrl+W, so a
			// session holding unsent text is never thrown away silently.
			cmds = app.CloseSession(req.Value, false)
		case "fork":
			cmds = app.ForkSession(req.Value, false)
		case "duplicate":
			cmds = app.ForkSession(req.Value, true)
		case "delete-saved":
			if err := mech.DeleteSavedSession(req.Value); err != nil {
				app.SetStatus("Saved sessions: " + err.Error())
			} else {
				app.SetStatus("Deleted saved conversation")
			}
		case "always-allow":
			cmds = app.ApproveAlways()
		case "reset-settings":
			if err := app.ResetSettings(); err != nil {
				app.SetStatus("Settings: " + err.Error())
			}
		case "export":
			cmds = app.ExportSession(req.Value, req.Text)
		case "search":
			app.SetSearch(req.Value)
		case "draft":
			app.SetDraft(req.Value)
		case "detach":
			app.Detach(req.Value)
		case "slash":
			cmds = app.RunSlash(req.Value)
		case "provider":
			idx := 0
			for i, p := range app.AvailableProviders() {
				if string(p) == req.Value {
					idx = i
					break
				}
			}
			cmds = app.SetPickerRow(0, idx)
		case "model":
			// A filtered row sends the model's name, not its visible index:
			// the index would point into a different list on this side.
			if req.Value != "" {
				cmds = app.SetPickerModel(req.Value)
			} else {
				cmds = app.SetPickerRow(1, req.Index)
			}
		case "picker-effort":
			cmds = app.SetPickerRow(2, req.Index)
		case "apply":
			cmds = app.ApplyPickerSelection()
		case "key":
			p, ok := mech.ProviderByID(req.Value)
			if ok {
				cmds = app.SaveAPIKey(p, req.Text)
			}
		case "stop":
			cmds = app.Stop()
		case "workspace":
			if err := app.SetWorkspace(req.Value); err != nil {
				app.SetStatus("Workspace: " + err.Error())
			}
		case "workspace-default":
			if err := app.SetWorkspace(mech.DefaultSandbox()); err != nil {
				app.SetStatus("Workspace: " + err.Error())
			}
		case "settings":
			if req.Settings != nil {
				if err := app.UpdateSettings(*req.Settings); err != nil {
					app.SetStatus("Settings: " + err.Error())
				}
			}
		case "setup-done":
			_ = app.MarkSetupDone()
		case "clear-sandbox":
			_, _ = app.ClearSandbox()
		case "skill":
			app.SetSkill(req.Value)
		case "skill-add":
			if req.Skill != nil {
				if _, err := app.AddSkill(*req.Skill); err != nil {
					app.SetStatus("Skill: " + err.Error())
				}
			}
		case "skill-remove":
			if err := app.RemoveSkill(req.Value); err != nil {
				app.SetStatus("Skill: " + err.Error())
			}
		case "bundle-install":
			if _, err := app.ApplyBundle(req.Value); err != nil {
				app.SetStatus("Bundle: " + err.Error())
			}
		case "fullscreen":
			a.toggleFullscreen()
		case "minimise":
			a.minimise()
		case "maximise":
			a.toggleMaximise()
		case "quit":
			/* Not a.quit() here: this switch runs under the host lock, and
			   Wails' Quit drives OnShutdown, whose first move is host.Do —
			   a self-deadlock that left the window open forever. */
			quit = true
		}
	})
	for _, c := range cmds {
		a.host.Run(c)
	}
	if quit {
		go a.quit()
		return mech.EmptySnapshot()
	}
	return a.state()
}

// quit closes the window. The app's own /quit sets a flag the TUI watches;
// the window has no such loop, so it closes here.
func (a *App) quit() {
	if a.ctx != nil {
		wruntime.Quit(a.ctx)
		return
	}
	os.Exit(0)
}
