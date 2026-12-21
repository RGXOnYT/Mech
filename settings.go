package mech

// Settings persistence.
//
// One small JSON file at %LOCALAPPDATA%\mech\settings.json. It holds choices
// that must survive a restart — the sandbox root, the look of the window, the
// music, and the context budget. Nothing here is a secret, so unlike the key
// store it is written in the clear; a corrupt file is ignored rather than
// blocking startup.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// settingsVersion is bumped when the meaning of the zero value changes. An
// unversioned file is from before the settings screen, so it gets the new
// defaults (auto-compress on, music on, muffle on) rather than every bool
// reading as "off".
//
// Version 2 adds the seasonal pixel themes, which are on by default: a
// version-1 file has no "seasonalThemes" key, and an unqualified false would
// read as the operator turning them off before the setting existed.
//
// Version 3 adds the finish sound, also on by default for the same reason:
// a v2 file has no "finishSound" key.
const settingsVersion = 3

// Settings is the persisted set of user choices.
type Settings struct {
	Version int `json:"version,omitempty"`

	// Workspace is the sandbox root the operator last opened.
	Workspace string `json:"workspace"`
	// SetupDone records that the first-run wizard was completed or skipped.
	SetupDone bool `json:"setupDone,omitempty"`

	// Appearance.
	Theme    string `json:"theme,omitempty"`    // dark | light | system
	Accent   string `json:"accent,omitempty"`   // #rrggbb
	Compact  bool   `json:"compact,omitempty"`  // tighter transcript
	FontSize int    `json:"fontSize,omitempty"` // composer font size in px
	Layout   string `json:"layout,omitempty"`   // wide | focus | inspector

	// SeasonalThemes turns on the pixel-art seasonal look: the four seasons
	// plus the holiday and observance calendar drawn in the front end. It
	// is on by default - see settingsVersion - and deliberately has no
	// omitempty: an operator who turns it off must stay off, so "false"
	// has to reach the file. SeasonOverride picks the theme by hand for a
	// preview; "auto" follows the date in the front end.
	SeasonalThemes bool   `json:"seasonalThemes"`
	SeasonOverride string `json:"seasonOverride,omitempty"` // auto | winter | spring | summer | autumn | newyear | orthodoxxmas | lunarnewyear | valentines | stpatrick | aprilfools | easter | cincodemayo | europeday | childrensday | july4 | chessday | obon | memorial911 | halloween | stnicholas | christmaseve | christmas

	// Music.
	MusicEnabled bool `json:"musicEnabled"`
	MusicVolume  int  `json:"musicVolume"` // 0-100
	Muffle       bool `json:"muffle"`      // duck under overlays and focus loss

	// Context compression.
	AutoCompress     bool `json:"autoCompress"`
	CompressFloor    int  `json:"compressFloor"`    // tokens always kept free
	CompressPctSmall int  `json:"compressPctSmall"` // % kept free under 128k
	CompressPctMid   int  `json:"compressPctMid"`   // % kept free under 199k

	// Skills are the operator's own ways of working. The built-ins are not
	// stored here; they ship with the app.
	Skills []Skill `json:"skills,omitempty"`

	// Last-selected runtime target (provider/model/effort ids), restored at
	// boot — the way Hermes restores its model config. Empty means the
	// app's fallback pick in PickRuntime.
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
	Effort   string `json:"effort,omitempty"`

	// ApprovalMode/ApprovalTools persist the approval policy between
	// launches. Empty mode means the app's built-in default (balanced).
	ApprovalMode  string          `json:"approvalMode,omitempty"` // zero | balanced | full | custom
	ApprovalTools map[string]bool `json:"approvalTools,omitempty"`

	// FinishSound plays a chime (and an OS notification when unfocused)
	// when a response finishes. On by default — see settingsVersion — and
	// deliberately has no omitempty, so an explicit off stays off.
	FinishSound bool `json:"finishSound"`

	// WindowWidth/WindowHeight are the last window size; 0 means the
	// built-in default (1440x900).
	WindowWidth  int `json:"windowWidth,omitempty"`
	WindowHeight int `json:"windowHeight,omitempty"`
}

// CompressionSettings is the subset of Settings the runtime needs. Keeping it
// separate means the run loop does not have to know about music or themes.
type CompressionSettings struct {
	Auto     bool
	Floor    int
	PctSmall int
	PctMid   int
}

// CompressionSettingsOf extracts the compression knobs from settings.
func CompressionSettingsOf(s Settings) CompressionSettings {
	s = s.normalized()
	return CompressionSettings{
		Auto:     s.AutoCompress,
		Floor:    s.CompressFloor,
		PctSmall: s.CompressPctSmall,
		PctMid:   s.CompressPctMid,
	}
}

// DefaultSettings is a fresh install's settings: dark, music on, muffle on,
// auto-compression on, and the documented thresholds.
func DefaultSettings() Settings {
	return Settings{}.normalized()
}

// Clamp fills in defaults and bounds every value that would break the UI.
func (s Settings) Clamp() Settings { return s.normalized() }

// normalized fills in defaults and clamps values that would break the UI.
func (s Settings) normalized() Settings {
	if s.Version == 0 {
		s.AutoCompress = true
		s.MusicEnabled = true
		s.Muffle = true
		s.Theme = "dark"
		s.Accent = "#22d3ee"
		s.CompressFloor = 10000
		s.CompressPctSmall = 5
		s.CompressPctMid = 8
		s.MusicVolume = 25
		s.SeasonalThemes = true
		s.SeasonOverride = "auto"
		s.FinishSound = true
		s.Version = settingsVersion
	}
	if s.Version < 2 {
		// The v1 -> v2 step: the seasonal themes did not exist when this
		// file was written, so enable them now. This runs once — the file
		// is rewritten at version 2+, and an explicit "off" saved at v2 is
		// never switched back on here.
		s.SeasonalThemes = true
		if s.SeasonOverride == "" {
			s.SeasonOverride = "auto"
		}
	}
	if s.Version < 3 {
		// The v2 -> v3 step: the finish sound did not exist yet.
		s.FinishSound = true
	}
	if s.Version < settingsVersion {
		s.Version = settingsVersion
	}
	switch strings.ToLower(s.ApprovalMode) {
	case "zero", "balanced", "full", "custom":
		s.ApprovalMode = strings.ToLower(s.ApprovalMode)
	default:
		s.ApprovalMode = ""
	}
	if s.WindowWidth < 0 || s.WindowWidth > 7680 {
		s.WindowWidth = 0
	}
	if s.WindowHeight < 0 || s.WindowHeight > 7680 {
		s.WindowHeight = 0
	}
	switch s.SeasonOverride {
	case "auto", "winter", "spring", "summer", "autumn",
		"newyear", "orthodoxxmas", "lunarnewyear", "valentines", "stpatrick",
		"aprilfools", "easter", "cincodemayo", "europeday", "childrensday",
		"july4", "chessday", "obon", "memorial911", "halloween",
		"stnicholas", "christmaseve", "christmas":
	default:
		s.SeasonOverride = "auto"
	}
	if s.Theme != "light" && s.Theme != "system" {
		s.Theme = "dark"
	}
	switch s.Layout {
	case "wide", "focus", "inspector":
	default:
		s.Layout = "wide"
	}
	if !validHexColour(s.Accent) {
		s.Accent = "#22d3ee"
	}
	if s.FontSize < 9 || s.FontSize > 32 {
		s.FontSize = 13
	}
	if s.MusicVolume < 0 {
		s.MusicVolume = 0
	}
	if s.MusicVolume > 100 {
		s.MusicVolume = 100
	}
	if s.CompressFloor < 1000 {
		s.CompressFloor = 1000
	}
	if s.CompressFloor > 200000 {
		s.CompressFloor = 200000
	}
	if s.CompressPctSmall < 1 || s.CompressPctSmall > 50 {
		s.CompressPctSmall = 5
	}
	if s.CompressPctMid < 1 || s.CompressPctMid > 50 {
		s.CompressPctMid = 8
	}
	// Normalise the operator's skills and refuse one that would shadow a
	// built-in id. A corrupt entry is dropped rather than kept as a blank row.
	if len(s.Skills) > 0 {
		kept := make([]Skill, 0, len(s.Skills))
		for _, sk := range s.Skills {
			sk = normaliseSkill(sk)
			if sk.Name == "" || sk.ID == "" || BuiltinSkill(sk.ID) {
				continue
			}
			kept = append(kept, sk)
		}
		s.Skills = kept
	}
	// A saved runtime target that no longer parses is dropped, not booted:
	// an unknown provider must fall back to the default pick, not fail.
	if _, ok := ParseProvider(s.Provider); !ok {
		s.Provider = ""
	}
	s.Model = strings.TrimSpace(s.Model)
	if _, ok := EffortByID(s.Effort); !ok {
		s.Effort = ""
	}
	return s
}

// validHexColour reports whether s is a #rrggbb colour the CSS can use.
func validHexColour(s string) bool {
	if len(s) != 7 || s[0] != '#' {
		return false
	}
	for _, c := range s[1:] {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// settingsPath returns the settings file's path and whether one is usable.
func settingsPath() (string, bool) {
	base := localAppDataOverride
	if base == "" {
		v := os.Getenv("LOCALAPPDATA")
		if v == "" {
			return "", false
		}
		base = v
	}
	return filepath.Join(base, "mech", "settings.json"), true
}

// LoadSettings returns the saved settings. A missing, unreadable or corrupt
// file yields the defaults: broken settings must not stop the app.
func LoadSettings() Settings {
	var s Settings
	path, ok := settingsPath()
	if !ok {
		return s.normalized()
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return s.normalized()
	}
	if err := json.Unmarshal(body, &s); err != nil {
		return Settings{}.normalized()
	}
	return s.normalized()
}

// SaveSettings replaces the settings file.
func SaveSettings(s Settings) error {
	path, ok := settingsPath()
	if !ok {
		return errors.New("settings: %LOCALAPPDATA% is not set")
	}
	s = s.normalized()
	body, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, body, 0o600)
}

// UpdateSettings loads, mutates and saves in one step, so a screen cannot
// clobber a setting it does not show.
func UpdateSettings(fn func(*Settings)) error {
	s := LoadSettings()
	fn(&s)
	return SaveSettings(s)
}

// SaveWorkspace remembers dir as the sandbox root for the next launch.
func SaveWorkspace(dir string) error {
	return UpdateSettings(func(s *Settings) { s.Workspace = dir })
}

// DefaultSandbox is where a fresh install keeps its tools: a disposable
// scratch folder under the system temp directory (%TEMP%\mech-sandbox).
// It is deliberately not a project folder — real workspaces arrive via the
// saved workspace, `mech <dir>`, or the folder picker, and temp is the one
// place "clear workspace" can never hurt anything that matters. The folder
// is created if it is missing, because NewWorkspace needs a real directory
// and the first launch should not need the operator to make one.
func DefaultSandbox() string {
	dir := filepath.Join(os.TempDir(), "mech-sandbox")
	_ = os.MkdirAll(dir, 0o700)
	return dir
}

// StartupWorkspace returns the directory to open at boot: the saved workspace
// when it is still a directory, else fallback. A stale path must not leave the
// app without tools.
func StartupWorkspace(fallback string) string {
	saved := LoadSettings().Workspace
	if saved == "" {
		return fallback
	}
	if info, err := os.Stat(saved); err == nil && info.IsDir() {
		return saved
	}
	return fallback
}

// ClearSandbox removes everything inside root, but keeps root itself so the
// workspace stays open. It returns how many top-level entries were removed.
//
// The sandbox is deliberately the only thing this can touch: a drive root or
// the user's home directory is refused, because "clear the sandbox" must never
// become "empty my computer".
func ClearSandbox(root string) (int, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return 0, errors.New("no workspace is open")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return 0, err
	}
	abs = filepath.Clean(abs)
	// Resolve links and junctions first: a sandbox that points at C:\Windows
	// must be judged by where it really leads, not by its harmless name.
	if real, err := filepath.EvalSymlinks(abs); err == nil && real != "" {
		abs = filepath.Clean(real)
	}
	if filepath.Dir(abs) == abs {
		return 0, errors.New("refusing to clear a drive root")
	}
	if err := checkClearTarget(abs); err != nil {
		return 0, err
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(abs, entry.Name())); err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
}

// checkClearTarget refuses folders whose loss would damage the machine or the
// operator's own files. The sandbox is meant to be a scratch folder, so a
// system directory, the home directory, or any folder that contains the home
// directory is never a valid target — even when the operator typed it.
func checkClearTarget(abs string) error {
	home, _ := os.UserHomeDir()
	if home != "" && home != "." {
		home = filepath.Clean(home)
		if samePath(abs, home) || pathContains(abs, home) {
			return errors.New("refusing to clear the home directory or a folder that contains it")
		}
	}
	for _, env := range []string{"SystemRoot", "windir", "ProgramFiles", "ProgramFiles(x86)", "ProgramData"} {
		dir := strings.TrimSpace(os.Getenv(env))
		if dir == "" {
			continue
		}
		dir = filepath.Clean(dir)
		if samePath(abs, dir) || pathContains(dir, abs) {
			return fmt.Errorf("refusing to clear a system folder (%s)", filepath.Base(dir))
		}
	}
	return nil
}

// pathContains reports whether parent is a strict ancestor of child.
func pathContains(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil || rel == "." || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
