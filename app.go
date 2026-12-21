package mech

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Focus is which overlay, if any, owns the keyboard.
type Focus int

const (
	FocusComposer Focus = iota
	FocusModelPicker
	FocusAPIKey
)

// Effect is work the App cannot do itself and hands back to the host loop,
// which owns the runtime and the network.
type Effect int

const (
	EffectNone Effect = iota
	// EffectStartRun begins a run for a prompt with the session's history.
	EffectStartRun
	EffectCancelRun
	EffectApprove
	EffectDeny
	// EffectAnswer carries the operator's answer to a question the agent
	// asked.
	EffectAnswer
	// EffectFetchModels asks the host to GET the provider's model list.
	EffectFetchModels
	// EffectShutdown stops the runtime on exit.
	EffectShutdown
)

// Command is a queued Effect carrying whatever it needs.
type Command struct {
	Kind     Effect
	Session  string
	TaskID   string
	Prompt   string
	Mode     Mode
	History  []Turn
	Images   []ChatImage
	Provider ProviderID
	// Quiet marks a background model fetch (launch prefetch): store the
	// list without opening the picker or stealing focus.
	Quiet  bool
	CallID string
	Reason string
}

// App holds all the app state and the logic that does not need I/O.
type App struct {
	mgr       *SessionManager
	runtime   Runtime
	workspace *Workspace

	focus  Focus
	status string

	paletteFilter   string
	paletteSelected int

	searchQuery string
	searchMatch int
	searchTotal int

	pickerIdx     [3]int
	pickerPreset  ProviderID
	pickerSection int

	apiKeyBuf string
	apiKeyFor ProviderID

	// liveByProvider holds each connected provider's fetched model list,
	// filled at launch (BootCommands) and on picker visits. One slot for
	// every provider — a single shared list is why switching showed the
	// 4 built-ins until the provider was clicked again.
	liveByProvider map[ProviderID][]string
	// modelCache is the on-disk mirror of liveByProvider (plus reported
	// windows/efforts), hydrated at boot so the picker is instant while
	// the launch prefetch is still in flight (modelcache.go).
	modelCache    ModelCache
	modelsLoading bool
	// modelFetchErr/FetchedAt remember how each provider's last catalog
	// fetch went, so the picker can say "401" instead of silently showing
	// built-in models as if they were the real catalog.
	modelFetchErr  map[ProviderID]string
	modelFetchedAt map[ProviderID]time.Time
	// modelsRev bumps on every stored catalog; sentModelsRev is the rev
	// the last Snapshot shipped. Snapshots include ModelsByProvider only
	// when the rev moved, so the 250ms poll does not resend every
	// provider's whole catalog each time.
	modelsRev     int
	sentModelsRev int
	// modelEfforts holds live-reported effort levels per "provider/model".
	modelEfforts map[string][]Effort
	// modelContexts holds context windows the provider reported with its
	// model list, keyed "provider/model". A reported number beats a guessed
	// one; the map is merged across fetches.
	modelContexts map[string]int

	// runtimeGen increments on every runtime swap. The host watches it and
	// re-subscribes, because each runtime owns its own event channel.
	runtimeGen int
	// runtimeSwap is closed and replaced on every swap. A pump blocked on the
	// old runtime's channel (which may never emit, like Offline's) wakes here
	// instead of waiting for an event that will not come.
	runtimeSwap chan struct{}

	scroll int
	quit   bool

	// policy says which tool calls need an explicit yes.
	policy ApprovalPolicy

	// prefs are the operator's display preferences.
	prefs UIPrefs

	// settings are the persisted choices: look, sound, compression, skills.
	settings Settings

	// closeArmedID is the session whose draft-holding close was refused. The
	// confirmation is per tab: arming one tab's close must never confirm a
	// close of another.
	closeArmedID string

	// bench/speed are the live and last speed-test readings (speedtest.go).
	bench benchState
	speed *SpeedResult

	// customDepth bounds custom-command template expansion recursion.
	customDepth int
}

// NewApp builds the app against a runtime, already focused on the composer.
func NewApp(runtime Runtime, ws *Workspace, workspaceLabel string) *App {
	mgr := NewSessionManager(workspaceLabel)
	a := &App{
		mgr:            mgr,
		runtime:        runtime,
		workspace:      ws,
		focus:          FocusComposer,
		policy:         ApprovalPolicyBalanced(),
		prefs:          DefaultUIPrefs(),
		settings:       DefaultSettings(),
		runtimeSwap:    make(chan struct{}),
		modelContexts:  map[string]int{},
		liveByProvider: map[ProviderID][]string{},
		modelEfforts:   map[string][]Effort{},
		modelFetchErr:  map[ProviderID]string{},
		modelFetchedAt: map[ProviderID]time.Time{},
	}
	a.pickerIdx[2] = 1
	return a
}

// Settings returns the app's current settings.
func (a *App) Settings() Settings { return a.settings }

// ApplySettings adopts s without writing it to disk. The desktop calls this
// once at boot with the saved file; UpdateSettings persists a change.
func (a *App) ApplySettings(s Settings) {
	a.settings = s.Clamp()
	a.prefs = UIPrefs{
		Theme:    a.settings.Theme,
		Accent:   a.settings.Accent,
		Compact:  a.settings.Compact,
		FontSize: a.settings.FontSize,
		Layout:   a.settings.Layout,
	}
	if a.prefs.Layout == "" {
		a.prefs.Layout = "wide"
	}
	if s.ApprovalMode != "" {
		tools := make(map[string]bool, len(s.ApprovalTools))
		for k, v := range s.ApprovalTools {
			tools[k] = v
		}
		a.policy = ApprovalPolicy{Mode: ParseApprovalMode(s.ApprovalMode), Tools: tools}
	}
	if rt, ok := a.runtime.(*LiveRuntime); ok {
		rt.SetCompression(CompressionSettingsOf(a.settings))
		rt.SetSkills(a)
		rt.SetCron(a)
	}
}

// UpdateSettings persists s and applies it.
func (a *App) UpdateSettings(s Settings) error {
	s = s.Clamp()
	a.ApplySettings(s)
	if err := SaveSettings(s); err != nil {
		a.status = "Settings changed but not saved: " + err.Error()
		return err
	}
	a.status = "Settings saved"
	return nil
}

// ResetSettings restores the appearance, sound and compression defaults.
// The workspace, provider choice, skills and approval policy stay put: this
// is the "I fiddled with the look and want it back" button, not a wipe.
func (a *App) ResetSettings() error {
	d := DefaultSettings()
	s := a.settings
	s.Theme, s.Accent, s.Compact, s.FontSize, s.Layout = d.Theme, d.Accent, d.Compact, d.FontSize, d.Layout
	s.SeasonalThemes, s.SeasonOverride = d.SeasonalThemes, d.SeasonOverride
	s.MusicEnabled, s.MusicVolume, s.Muffle = d.MusicEnabled, d.MusicVolume, d.Muffle
	s.AutoCompress, s.CompressFloor, s.CompressPctSmall, s.CompressPctMid =
		d.AutoCompress, d.CompressFloor, d.CompressPctSmall, d.CompressPctMid
	s.FinishSound = d.FinishSound
	if err := a.UpdateSettings(s); err != nil {
		return err
	}
	a.status = "Settings reset to defaults"
	return nil
}

// MarkSetupDone records that the first-run wizard was completed.
func (a *App) MarkSetupDone() error {
	s := a.settings
	s.SetupDone = true
	return a.UpdateSettings(s)
}

// AddSkill stores an operator-defined skill. Built-in ids are reserved.
func (a *App) AddSkill(sk Skill) (Skill, error) {
	sk.Builtin = false
	sk = normaliseSkill(sk)
	if sk.Name == "" {
		return Skill{}, fmt.Errorf("a skill needs a name")
	}
	if sk.Prompt == "" {
		return Skill{}, fmt.Errorf("a skill needs instructions")
	}
	if _, ok := a.settings.FindSkill(sk.ID); ok {
		return Skill{}, fmt.Errorf("a skill called %q already exists", sk.Name)
	}
	s := a.settings
	s.Skills = append(s.Skills, sk)
	if err := a.UpdateSettings(s); err != nil {
		return Skill{}, err
	}
	a.status = "Skill added: " + sk.Name
	return sk, nil
}

// RemoveSkill deletes an operator-defined skill. Built-ins cannot be removed.
func (a *App) RemoveSkill(id string) error {
	s := a.settings
	kept := s.Skills[:0]
	found := false
	for _, sk := range s.Skills {
		if sk.ID == id {
			found = true
			continue
		}
		kept = append(kept, sk)
	}
	if !found {
		return fmt.Errorf("no custom skill called %q", id)
	}
	s.Skills = kept
	// A session using the skill falls back to Build.
	for _, sess := range a.mgr.Tabs {
		if sess.Skill == id {
			sess.Skill = "build"
			sess.Mode = ModeBuild
		}
	}
	if err := a.UpdateSettings(s); err != nil {
		return err
	}
	a.status = "Skill removed"
	return nil
}

// SetSkill gives the active session a skill and the mode it implies.
func (a *App) SetSkill(id string) {
	s := a.mgr.ActiveSession()
	if s == nil {
		return
	}
	sk, ok := a.settings.FindSkill(id)
	if !ok {
		a.status = "No skill called " + id
		return
	}
	s.Skill = sk.ID
	s.Mode = ModeOfSkill(sk)
	a.status = "Skill: " + sk.Name
}

// ActiveSkill returns the active session's skill id.
func (a *App) ActiveSkill() string {
	if s := a.mgr.ActiveSession(); s != nil {
		return s.Skill
	}
	return "build"
}

// ClearSandbox empties the open workspace. The workspace is rebuilt so the
// todo list and any cached state go with the files.
func (a *App) ClearSandbox() (int, error) {
	if a.workspace == nil {
		return 0, fmt.Errorf("no sandbox is open")
	}
	root := a.workspace.Root()
	n, err := ClearSandbox(root)
	if err != nil {
		a.status = "Could not clear the sandbox: " + err.Error()
		return n, err
	}
	if ws, err := NewWorkspace(root); err == nil {
		a.workspace = ws
		if l, ok := a.runtime.(*LiveRuntime); ok {
			l.workspace = ws
		}
	}
	a.status = fmt.Sprintf("Sandbox cleared — %d item(s) removed", n)
	a.pushSystem(fmt.Sprintf("Sandbox cleared: %d item(s) removed from %s", n, root))
	return n, nil
}

// usage reports what a session has spent, if the runtime knows.
func (a *App) usage(sessionID string) int {
	if r, ok := a.runtime.(interface{ Usage(string) int }); ok {
		return r.Usage(sessionID)
	}
	return 0
}

// Policy returns the approval policy.
func (a *App) Policy() ApprovalPolicy { return a.policy }

// SetApprovalMode switches how much the app asks before a tool runs. The
// per-tool list follows the mode, so the operator can then fine-tune it.
func (a *App) SetApprovalMode(m ApprovalMode) {
	switch m {
	case ApprovalBalanced:
		a.policy = ApprovalPolicyBalanced()
	case ApprovalFull:
		a.policy = ApprovalPolicyFull()
	case ApprovalCustom:
		a.policy.Mode = ApprovalCustom
		if a.policy.Tools == nil {
			a.policy.Tools = map[string]bool{}
		}
	default:
		a.policy = ApprovalPolicyZero()
	}
	a.persistApproval()
	a.status = "Approvals: " + a.policy.Mode.Label()
}

// SetToolAllowed turns one tool on or off in the custom list. Touching the
// list moves the policy to custom, because that is what the operator is
// doing.
func (a *App) SetToolAllowed(tool string, allowed bool) {
	if a.policy.Tools == nil {
		a.policy.Tools = map[string]bool{}
	}
	a.policy.Tools[tool] = allowed
	if a.policy.Mode != ApprovalCustom {
		a.policy.Mode = ApprovalCustom
	}
	a.persistApproval()
	a.status = "Approvals: custom · " + tool + " " + map[bool]string{true: "approved", false: "asks"}[allowed]
}

// persistApproval writes the live policy into settings (and mirrors it
// into the in-memory copy the snapshot serves), so approvals survive a
// restart instead of resetting to the constructor default every launch.
func (a *App) persistApproval() {
	tools := make(map[string]bool, len(a.policy.Tools))
	for k, v := range a.policy.Tools {
		tools[k] = v
	}
	mode := strings.ToLower(a.policy.Mode.Label())
	_ = UpdateSettings(func(s *Settings) {
		s.ApprovalMode = mode
		s.ApprovalTools = tools
	})
	a.settings.ApprovalMode = mode
	a.settings.ApprovalTools = tools
}

// SetRuntime swaps the runtime and bumps runtimeGen so the host re-subscribes.
// The Rust port shipped a bug here: replacing the runtime without telling the
// event loop meant every later event went to the dead channel and runs hung
// on "running" forever.
func (a *App) SetRuntime(r Runtime) {
	a.runtime = r
	// A runtime built after the settings screen opened still has to honour the
	// compression policy; otherwise going live from Offline silently turns
	// auto-compression off until the next settings change.
	if rt, ok := r.(*LiveRuntime); ok {
		rt.SetCompression(CompressionSettingsOf(a.settings))
		rt.SetContextWindows(a.modelContexts)
		rt.SetSkills(a)
		rt.SetCron(a)
	}
	a.runtimeGen++
	// Wake the pump: it may be blocked on the old runtime's event channel,
	// which can be silent forever (Offline never sends). Without this the
	// window keeps listening to a runtime that is gone.
	if a.runtimeSwap != nil {
		close(a.runtimeSwap)
	}
	a.runtimeSwap = make(chan struct{})
}

// RuntimeSwap returns the channel that closes on the next runtime swap. The
// host selects on it so a silent runtime cannot hide the swap forever.
func (a *App) RuntimeSwap() <-chan struct{} { return a.runtimeSwap }

// RuntimeGen reports the current generation counter.
func (a *App) RuntimeGen() int { return a.runtimeGen }

// Runtime exposes the live runtime so the host can re-subscribe after a swap.
func (a *App) Runtime() Runtime { return a.runtime }

// HasKey reports whether a usable key exists for a provider, from either env
// or the encrypted store.
func (a *App) HasKey(p ProviderID) bool { return a.hasKey(p) }

// AvailableProviders lists the providers the picker should show.
func (a *App) AvailableProviders() []ProviderID { return a.availableProviders() }

// SetStatus sets the one-line status message.
func (a *App) SetStatus(s string) { a.status = s }

// WorkspaceLabel is the folder name shown when no runtime reports a sandbox.
func (a *App) WorkspaceLabel() string {
	if s := a.mgr.ActiveSession(); s != nil {
		return s.Workspace
	}
	return "workspace"
}

// CurrentModel is the model id in use, for the picker to preselect.
func (a *App) CurrentModel() string { return a.runtimeLabel() }

// LiveFor reports whether a fetched list belongs to this provider.
func (a *App) LiveFor(p ProviderID) bool { return len(a.liveByProvider[p]) > 0 }

// Manager exposes the session manager.
func (a *App) Manager() *SessionManager { return a.mgr }

// Quit reports whether the app should exit.
func (a *App) Quit() bool { return a.quit }

// Status returns the one-line status message.
func (a *App) Status() string { return a.status }

// Focus returns the current focus.
func (a *App) Focus() Focus { return a.focus }

// Scroll returns the transcript scroll offset.
func (a *App) Scroll() int { return a.scroll }

// SearchQuery returns the active search text.
func (a *App) SearchQuery() string { return a.searchQuery }

// SearchTotal returns the match count.
func (a *App) SearchTotal() int { return a.searchTotal }

// APIKeyBuf returns the masked-entry buffer.
func (a *App) APIKeyBuf() string { return a.apiKeyBuf }

// ModelsLoading reports an in-flight model fetch.
func (a *App) ModelsLoading() bool { return a.modelsLoading }

// ModelChoices returns the model list for p: its live-fetched list when we
// have one, else the built-in fallback.
func (a *App) ModelChoices(p ProviderID) []string {
	if live := a.liveByProvider[p]; len(live) > 0 {
		return live
	}
	return p.BuiltinModels()
}

// BootCommands asks the host to live-fetch models for every provider with a
// saved key, quietly (no picker stealing focus). Run once at launch so the
// picker never opens on the built-in fallback for a connected provider.
func (a *App) BootCommands() []Command {
	return bootCommandsFor(LoadAllKeys())
}

// bootCommandsFor is BootCommands over an explicit key set, so the launch
// prefetch can be tested without the operator's real key store.
func bootCommandsFor(keys map[ProviderID]string) []Command {
	var cmds []Command
	for _, p := range AllProviders {
		// Every connected provider: a saved key for the hosted ones, and
		// every keyless one (a local daemon is connected by being there).
		if keys[p] != "" || !p.NeedsKey() {
			cmds = append(cmds, Command{Kind: EffectFetchModels, Provider: p, Quiet: true})
		}
	}
	return cmds
}

// ApplyModelCache hydrates the picker from the saved catalogs. Entries the
// app already fetched this session win; the cache only fills gaps. The
// launch prefetch still runs and overwrites anything stale.
func (a *App) ApplyModelCache(c ModelCache) {
	if len(c) == 0 {
		return
	}
	a.modelsRev++
	if a.liveByProvider == nil {
		a.liveByProvider = map[ProviderID][]string{}
	}
	if a.modelContexts == nil {
		a.modelContexts = map[string]int{}
	}
	if a.modelEfforts == nil {
		a.modelEfforts = map[string][]Effort{}
	}
	if a.modelCache == nil {
		a.modelCache = ModelCache{}
	}
	windows := map[string]int{}
	efforts := map[string][]Effort{}
	for p, infos := range c {
		a.modelCache[p] = append([]ModelInfo(nil), infos...)
		if len(a.liveByProvider[p]) == 0 {
			ids := make([]string, 0, len(infos))
			for _, m := range infos {
				if m.ID != "" {
					ids = append(ids, m.ID)
				}
			}
			if len(ids) > 0 {
				a.liveByProvider[p] = ids
			}
		}
		for _, m := range infos {
			key := modelKey(p, m.ID)
			if m.Context > 0 {
				if _, ok := a.modelContexts[key]; !ok {
					a.modelContexts[key] = m.Context
				}
				windows[key] = a.modelContexts[key]
			}
			if len(m.Efforts) > 0 {
				if _, ok := a.modelEfforts[key]; !ok {
					a.modelEfforts[key] = m.Efforts
				}
				efforts[key] = a.modelEfforts[key]
			}
		}
	}
	if rt, ok := a.runtime.(*LiveRuntime); ok {
		rt.SetContextWindows(windows)
		rt.SetModelEfforts(efforts)
	}
}

// persistModelCache saves provider p's current catalog (ids with their
// reported windows/efforts) to the on-disk cache, best-effort: a failed
// write only costs the next launch its head start.
func (a *App) persistModelCache(p ProviderID) {
	ids := a.liveByProvider[p]
	if len(ids) == 0 {
		return
	}
	infos := make([]ModelInfo, 0, len(ids))
	for _, id := range ids {
		key := modelKey(p, id)
		infos = append(infos, ModelInfo{
			ID:      id,
			Context: a.modelContexts[key],
			Efforts: a.modelEfforts[key],
		})
	}
	if a.modelCache == nil {
		a.modelCache = ModelCache{}
	}
	a.modelCache[p] = infos
	_ = SaveModelCache(a.modelCache)
}

// SupportedEfforts returns the live-reported effort levels for a model, or
// nil when the provider reported none (unknown = all levels offered).
func (a *App) SupportedEfforts(p ProviderID, model string) []Effort {
	return a.modelEfforts[modelKey(p, model)]
}

// clampEffortFor moves e to the nearest level the model reported supporting.
func (a *App) clampEffortFor(p ProviderID, model string, e Effort) Effort {
	sup := a.SupportedEfforts(p, model)
	if len(sup) == 0 {
		return e
	}
	for _, s := range sup {
		if s == e {
			return e
		}
	}
	best := sup[0]
	for _, s := range sup {
		d, bd := int(s)-int(e), int(best)-int(e)
		if d < 0 {
			d = -d
		}
		if bd < 0 {
			bd = -bd
		}
		if d < bd {
			best = s
		}
	}
	return best
}

// CurrentProvider is the provider in use.
func (a *App) CurrentProvider() ProviderID {
	// Any runtime that can report a target is the source of truth; the
	// offline placeholder reports Offline. Using the interface (rather than a
	// concrete type list) keeps the app free of test-only runtimes.
	if t, ok := a.runtime.(interface{ Target() LiveTarget }); ok {
		return t.Target().Preset
	}
	return Offline
}

// SetModels applies a fetched model list and opens the picker on Model.
func (a *App) SetModels(p ProviderID, models []string, fetchErr error) {
	infos := make([]ModelInfo, 0, len(models))
	for _, m := range models {
		infos = append(infos, ModelInfo{ID: m})
	}
	a.SetModelInfo(p, infos, fetchErr)
}

// SetModelInfo applies a fetched list and opens the picker on Model.
func (a *App) SetModelInfo(p ProviderID, infos []ModelInfo, fetchErr error) {
	a.setModelInfo(p, infos, fetchErr, true)
}

// SetModelInfoQuiet stores a fetched list without touching the picker —
// the launch prefetch path.
func (a *App) SetModelInfoQuiet(p ProviderID, infos []ModelInfo, fetchErr error) {
	a.setModelInfo(p, infos, fetchErr, false)
}

func (a *App) setModelInfo(p ProviderID, infos []ModelInfo, fetchErr error, openPicker bool) {
	a.modelsLoading = false
	if a.liveByProvider == nil {
		a.liveByProvider = map[ProviderID][]string{}
	}
	if a.modelEfforts == nil {
		a.modelEfforts = map[string][]Effort{}
	}
	models := make([]string, 0, len(infos))
	windows := map[string]int{}
	efforts := map[string][]Effort{}
	for _, m := range infos {
		if m.ID == "" {
			continue
		}
		models = append(models, m.ID)
		if m.Context > 0 {
			windows[modelKey(p, m.ID)] = m.Context
		}
		if len(m.Efforts) > 0 {
			efforts[modelKey(p, m.ID)] = m.Efforts
		}
	}
	if fetchErr != nil {
		if a.modelFetchErr == nil {
			a.modelFetchErr = map[ProviderID]string{}
		}
		a.modelFetchErr[p] = fetchErr.Error()
		if openPicker {
			a.status = fetchErr.Error() + " — showing built-in models"
			a.openPickerOn(1)
		}
		return
	}
	if a.modelFetchErr == nil {
		a.modelFetchErr = map[ProviderID]string{}
	}
	if a.modelFetchedAt == nil {
		a.modelFetchedAt = map[ProviderID]time.Time{}
	}
	delete(a.modelFetchErr, p)
	a.modelFetchedAt[p] = time.Now()
	if len(models) == 0 {
		delete(a.liveByProvider, p)
		if openPicker {
			a.status = p.Label() + " returned no models"
		}
	} else {
		a.liveByProvider[p] = models
		a.modelsRev++
		if openPicker {
			a.status = fmt.Sprintf("%d models fetched from %s", len(models), p.Label())
		}
	}
	if a.modelContexts == nil {
		a.modelContexts = map[string]int{}
	}
	for k, v := range windows {
		a.modelContexts[k] = v
	}
	for k, v := range efforts {
		a.modelEfforts[k] = v
	}
	if rt, ok := a.runtime.(*LiveRuntime); ok {
		rt.SetContextWindows(windows)
		rt.SetModelEfforts(efforts)
	}
	// Mirror a successful fetch to the on-disk cache so the next launch
	// opens on this list while its own prefetch is still in flight.
	a.persistModelCache(p)
	if openPicker {
		a.openPickerOn(1)
	}
}

// openPickerOn moves focus to an already-open picker section without
// re-seeding it. Model lists arrive asynchronously, and re-seeding here threw
// away whatever provider the cursor was on the moment the fetch landed.
func (a *App) openPickerOn(section int) {
	a.pickerSection = section
	a.focus = FocusModelPicker
}

// openPicker seeds the picker from the live runtime and focuses it. This is
// only for opening the picker fresh, never for reacting to async results.
func (a *App) openPicker() {
	presets := a.availableProviders()
	a.pickerPreset = a.CurrentProvider()
	if a.pickerPreset == Offline || len(presets) == 0 {
		if len(presets) > 0 {
			a.pickerPreset = presets[0]
		}
	}
	a.pickerIdx[0] = 0
	for i, p := range presets {
		if p == a.pickerPreset {
			a.pickerIdx[0] = i
			break
		}
	}
	a.pickerIdx[1] = 0
	if m := a.runtimeLabel(); m != "" {
		for i, c := range a.ModelChoices(a.pickerPreset) {
			if c == m {
				a.pickerIdx[1] = i
				break
			}
		}
	}
	// The effort cursor must start on the effort that is actually running,
	// not on whatever row the last picker visit left behind.
	a.pickerIdx[2] = 0
	for i, e := range AllEfforts {
		if e == a.Effort() {
			a.pickerIdx[2] = i
			break
		}
	}
	a.pickerSection = 0
	a.focus = FocusModelPicker
}

func (a *App) runtimeLabel() string {
	if l, ok := a.runtime.(*LiveRuntime); ok {
		return l.Target().Model
	}
	return ""
}

// PickerDraft returns the (provider, model, effort) currently selected.
func (a *App) PickerDraft() (ProviderID, string, Effort) {
	presets := a.availableProviders()
	if len(presets) == 0 {
		return Offline, "", AllEfforts[a.pickerIdx[2]%len(AllEfforts)]
	}
	// The drafted provider is tracked by id, not by row: the list reorders
	// (the running provider is promoted to the front), so a stored row
	// number can point at a different provider after an apply.
	preset := a.pickerPreset
	if preset == Offline {
		preset = presets[0]
	} else {
		found := false
		for _, p := range presets {
			if p == preset {
				found = true
				break
			}
		}
		if !found {
			preset = presets[0]
		}
	}
	a.pickerPreset = preset
	a.pickerIdx[0] = 0
	for i, p := range presets {
		if p == preset {
			a.pickerIdx[0] = i
			break
		}
	}
	models := a.ModelChoices(preset)
	model := ""
	if len(models) > 0 {
		model = models[a.clampModelIdx(preset, models)]
	}
	effort := AllEfforts[a.pickerIdx[2]%len(AllEfforts)]
	return preset, model, effort
}

// clampModelIdx keeps the model cursor inside the list it is actually
// pointing at. The index is seeded from one provider and then read against
// another, whose built-in and live lists differ in length, so without this
// the highlight silently lands on the wrong model.
func (a *App) clampModelIdx(preset ProviderID, models []string) int {
	if len(models) == 0 {
		return 0
	}
	return a.pickerIdx[1] % len(models)
}

// pickerProviderChanged re-anchors the model cursor when the provider section
// moves, and asks the host for that provider's live list.
func (a *App) pickerProviderChanged() []Command {
	preset, _, _ := a.PickerDraft()
	a.pickerIdx[1] = 0
	if preset == Offline {
		a.modelsLoading = false
		return nil
	}
	if len(a.liveByProvider[preset]) > 0 { // prefetched at launch: no refetch
		a.modelsLoading = false
		return nil
	}
	a.modelsLoading = true
	return []Command{{Kind: EffectFetchModels, Provider: preset}}
}

// availableProviders lists the providers the picker can show. The running
// provider is always first, then every preset in menu order. Choosing one
// without a key is not a dead end: applying it opens the key prompt. Offline
// is the empty state rather than a destination.
func (a *App) availableProviders() []ProviderID {
	cur := a.CurrentProvider()
	out := make([]ProviderID, 0, len(AllProviders)+1)
	if cur != Offline {
		out = append(out, cur)
	}
	for _, p := range AllProviders {
		if p == cur {
			continue
		}
		out = append(out, p)
	}
	return out
}

func (a *App) hasKey(p ProviderID) bool {
	return LoadAllKeys()[p] != ""
}

// PickerSection returns which picker section has focus.
func (a *App) PickerSection() int { return a.pickerSection }

// PickerIndex returns the highlighted row in a section.
func (a *App) PickerIndex(section int) int {
	if section == 0 {
		for i, p := range a.availableProviders() {
			if p == a.pickerPreset {
				return i
			}
		}
		return 0
	}
	return a.pickerIdx[section]
}

// PickerLen is the number of rows in a section.
func (a *App) PickerLen(section int) int {
	switch section {
	case 0:
		return len(a.availableProviders())
	case 1:
		preset, _, _ := a.PickerDraft()
		return len(a.ModelChoices(preset))
	default:
		return len(AllEfforts)
	}
}

// PickerReady reports whether the drafted provider is usable right now.
func (a *App) PickerReady() bool {
	preset, _, _ := a.PickerDraft()
	return !preset.NeedsKey() || a.hasKey(preset)
}

// ApplyPicker commits the picker selection and returns the effects to run.
func (a *App) ApplyPicker() []Command {
	preset, model, effort := a.PickerDraft()
	effort = a.clampEffortFor(preset, model, effort)
	a.setEffort(effort)
	if preset.NeedsKey() && !a.hasKey(preset) {
		a.apiKeyFor = preset
		a.apiKeyBuf = ""
		a.focus = FocusAPIKey
		a.status = "Paste your " + preset.Label() + " key and press Enter"
		return nil
	}
	if live, ok := a.runtime.(*LiveRuntime); ok {
		live.RefreshKeys(LoadAllKeys())
		if err := live.SetTarget(preset, model); err != nil {
			a.status = "Could not switch runtime: " + err.Error()
			return nil
		}
		a.rememberTarget()
		a.focus = FocusComposer
		a.status = fmt.Sprintf("Runtime: %s:%s · effort %s", preset.Label(), model, effort.Label())
		return nil
	}
	ws := a.workspace
	rt, err := NewLiveRuntime(LoadAllKeys(), preset, model, effort, ws)
	if err != nil {
		a.status = "Could not go live: " + err.Error()
		return nil
	}
	a.SetRuntime(rt)
	a.rememberTarget()
	a.focus = FocusComposer
	a.status = fmt.Sprintf("Runtime: %s:%s · effort %s", preset.Label(), model, effort.Label())
	return []Command{{Kind: EffectShutdown}}
}

// rememberTarget persists the currently selected provider/model/effort so
// the next launch boots on the same target (Hermes-style model config).
// Offline targets are not selections a live session made, so they are never
// saved.
func (a *App) rememberTarget() {
	t, ok := a.runtime.(interface{ Target() LiveTarget })
	if !ok {
		return
	}
	tgt := t.Target()
	if _, ok := ParseProvider(string(tgt.Preset)); !ok {
		return
	}
	_ = UpdateSettings(func(s *Settings) {
		s.Provider = string(tgt.Preset)
		s.Model = tgt.Model
		s.Effort = effortID(tgt.Effort)
	})
}

func (a *App) setEffort(e Effort) {
	if t, ok := a.runtime.(interface{ Target() LiveTarget }); ok {
		tgt := t.Target()
		e = a.clampEffortFor(tgt.Preset, tgt.Model, e)
	}
	if r, ok := a.runtime.(interface{ SetEffort(Effort) }); ok {
		r.SetEffort(e)
	}
	a.rememberTarget()
}

// Effort is the current reasoning effort, read from the runtime.
func (a *App) Effort() Effort {
	if t, ok := a.runtime.(interface{ Target() LiveTarget }); ok {
		return t.Target().Effort
	}
	return EffortMedium
}

func (a *App) pushSystem(text string) {
	if s := a.mgr.ActiveSession(); s != nil {
		s.PushEntry(TranscriptEntry{Kind: EntrySystem, Text: text})
	}
	a.scroll = 0
}

// PushSystem exposes system rows to the host loop.
func (a *App) PushSystem(text string) { a.pushSystem(text) }

// ApplyEvent folds a runtime event into the transcript and returns effects.
func (a *App) ApplyEvent(e Event) []Command {
	s := a.mgr.Session(e.SessionID)
	if s == nil {
		return nil
	}
	benchCmds := a.benchEvent(e)
	switch e.Kind {
	case EvRunStarted:
		s.ActiveTask = e.TaskID
		s.Status = StatusRunning
	case EvAssistantDelta:
		// Merge into the last assistant row so a streamed reply reads as one
		// block instead of a column of fragments.
		if n := len(s.Transcript); n > 0 && s.Transcript[n-1].Kind == EntryAssistant {
			s.Transcript[n-1].Text += e.Text
		} else {
			s.PushEntry(TranscriptEntry{Kind: EntryAssistant, Text: e.Text})
		}
	case EvReasoningDelta:
		// Same merging for the model's reasoning trace: one row per stretch
		// of thinking, kept separate from the answer.
		if n := len(s.Transcript); n > 0 && s.Transcript[n-1].Kind == EntryReasoning {
			s.Transcript[n-1].Text += e.Text
		} else {
			s.PushEntry(TranscriptEntry{Kind: EntryReasoning, Text: e.Text})
		}
	case EvToolProposed, EvToolStarted, EvApprovalRequired:
		if e.Kind == EvApprovalRequired {
			if e.Tool == "questionnaire" {
				// The agent is asking a question, not asking for a tool.
				pq := &PendingQuestion{
					CallID:    e.CallID,
					Questions: e.Args["questions"],
					Header:    e.Args["header"],
					Multiple:  e.Args["multiple"] == "true",
				}
				if raw := e.Args["options"]; raw != "" {
					var opts []QuestionOption
					if err := json.Unmarshal([]byte(raw), &opts); err == nil {
						pq.Options = opts
					}
				}
				s.PendingQuestion = pq
				s.Status = StatusNeedsInput
				return nil
			}
			s.PendingApprovals = append(s.PendingApprovals,
				PendingApproval{CallID: e.CallID, Tool: e.Tool, Reason: e.Reason, Args: e.Args})
			s.Status = StatusNeedsInput
			if a.policy.Allows(e.Tool, e.Args) {
				// The policy says this call may run. Say so in the
				// transcript: a call that ran without the operator is
				// exactly the thing that must not be invisible.
				s.PendingApprovals = s.PendingApprovals[:len(s.PendingApprovals)-1]
				s.Status = StatusRunning
				s.PushEntry(TranscriptEntry{Kind: EntrySystem,
					Text: "auto-approved (" + a.policy.Mode.Label() + "): " + e.Tool + " — " + e.Reason})
				return []Command{{Kind: EffectApprove, CallID: e.CallID}}
			}
		}
	case EvToolOutput:
		s.PushEntry(TranscriptEntry{Kind: EntryTool, Tool: e.Tool, Text: clipTranscriptText(e.Text),
			Success: true})
	case EvToolFinished:
		s.PendingApprovals = removeApproval(s.PendingApprovals, e.CallID)
		s.PushEntry(TranscriptEntry{Kind: EntryTool, Tool: e.Tool, Summary: e.Summary, Success: e.Success})
		s.Record = append(s.Record, ToolRecord{Tool: e.Tool, Summary: e.Summary, Success: e.Success})
		if s.ActiveTask != "" && s.Status == StatusNeedsInput {
			s.Status = StatusRunning
		}
	case EvRunFinished:
		s.ActiveTask = ""
		s.Status = StatusComplete
		s.Spent = a.usage(s.ID)
		// Keep the conversation on disk, so /resume can pick it up later.
		//
		// This must run on the guarded goroutine: ApplyEvent already holds the
		// host guard, while the window polls Snapshot from another. Saving in
		// a goroutine walked the same transcript the poll was reading, which
		// is a data race and could take the whole process down right after a
		// message was sent.
		_ = SaveSessions(a.mgr)
	case EvRunNotice:
		s.PushEntry(TranscriptEntry{Kind: EntrySystem, Text: e.Text})
	case EvRunFailed:
		s.ActiveTask = ""
		s.Status = StatusFailed
		s.PushEntry(TranscriptEntry{Kind: EntrySystem, Text: e.Text})
	}
	if s == a.mgr.ActiveSession() {
		a.scroll = 0
		a.refreshSearch()
	}
	return benchCmds
}

func removeApproval(list []PendingApproval, callID string) []PendingApproval {
	for i, p := range list {
		if p.CallID == callID {
			return append(list[:i:i], list[i+1:]...)
		}
	}
	return list
}

// MaxTranscriptToolText is how much of a tool's output the transcript keeps.
//
// The model gets the whole thing; the window only needs enough to recognise
// it. A 2000-line read repeated in every poll is what made the app feel
// laggy, and the transcript is not a place for a whole file.
const MaxTranscriptToolText = 4000

// clipTranscriptText shortens a tool's output for the transcript.
func clipTranscriptText(s string) string {
	r := []rune(s)
	if len(r) <= MaxTranscriptToolText {
		return s
	}
	return string(r[:MaxTranscriptToolText]) +
		fmt.Sprintf("\n… (truncated — %d characters in all)", len(r))
}
