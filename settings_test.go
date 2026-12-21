package mech

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "mech-test-settings")
	if err != nil {
		os.Exit(1)
	}
	// Hermetic settings for the whole test binary: selection-saving code
	// (picker apply, /model, /effort) writes settings.json, and without
	// this a test run overwrites the operator's real saved model.
	localAppDataOverride = dir
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// /layout used to evaporate: prefs carried it but Settings did not, and
// ApplySettings reset it to wide on every settings save. It persists now,
// and an unknown layout normalizes to wide instead of breaking the window.
func TestLayoutPersistsAndValidates(t *testing.T) {
	useTempStore(t)

	a := NewApp(NewFakeRuntime(), nil, "proj")
	a.RunSlash("/layout focus")
	if got := LoadSettings().Layout; got != "focus" {
		t.Fatalf("saved layout = %q, want focus", got)
	}
	a.ApplySettings(LoadSettings())
	if got := a.Snapshot().Prefs.Layout; got != "focus" {
		t.Fatalf("layout after re-apply = %q, want focus", got)
	}
	if err := SaveSettings(Settings{Layout: "bogus"}); err != nil {
		t.Fatal(err)
	}
	if got := LoadSettings().Layout; got != "wide" {
		t.Fatalf("bogus layout normalized to %q, want wide", got)
	}
}

// Seasonal pixel themes are on by default, including for a settings file
// written before the setting existed (version 1). An explicit off, saved at
// version 2, must survive a reload — "on by default" is not "always on".
func TestSeasonalThemesDefaultOnAndStayOff(t *testing.T) {
	useTempStore(t)

	if got := DefaultSettings(); !got.SeasonalThemes || got.SeasonOverride != "auto" {
		t.Fatalf("fresh install seasonal = %v/%q, want true/auto", got.SeasonalThemes, got.SeasonOverride)
	}
	// A v1 file (no seasonal key at all) migrates to on, exactly once.
	if err := SaveSettings(Settings{Version: 1}); err != nil {
		t.Fatal(err)
	}
	if got := LoadSettings(); !got.SeasonalThemes || got.SeasonOverride != "auto" || got.Version != settingsVersion {
		t.Fatalf("v1 migration = %v/%q v%d, want true/auto v%d", got.SeasonalThemes, got.SeasonOverride, got.Version, settingsVersion)
	}
	// Turning them off at the current version sticks across a reload.
	if err := SaveSettings(Settings{Version: settingsVersion, SeasonalThemes: false, SeasonOverride: "spring"}); err != nil {
		t.Fatal(err)
	}
	if got := LoadSettings(); got.SeasonalThemes || got.SeasonOverride != "spring" {
		t.Fatalf("explicit off = %v/%q, want false/spring", got.SeasonalThemes, got.SeasonOverride)
	}
	// Every theme the front end can draw survives Clamp, including the
	// newer holiday and observance scenes.
	for _, season := range []string{
		"auto", "winter", "spring", "summer", "autumn",
		"newyear", "orthodoxxmas", "lunarnewyear", "valentines", "stpatrick",
		"aprilfools", "easter", "cincodemayo", "europeday", "childrensday",
		"july4", "chessday", "obon", "memorial911", "halloween",
		"stnicholas", "christmaseve", "christmas",
	} {
		if got := (Settings{Version: settingsVersion, SeasonOverride: season}).Clamp(); got.SeasonOverride != season {
			t.Fatalf("valid override %q normalized to %q, want unchanged", season, got.SeasonOverride)
		}
	}
	// A bogus override names no season the front end can draw.
	if got := (Settings{Version: settingsVersion, SeasonOverride: "festivus"}).Clamp(); got.SeasonOverride != "auto" {
		t.Fatalf("bogus override normalized to %q, want auto", got.SeasonOverride)
	}
}

// The workspace is the one setting the app must remember: opening somewhere
// else every morning is the bug these tests pin down.

func TestSettingsWorkspaceRoundTrip(t *testing.T) {
	useTempStore(t)

	dir := t.TempDir()
	if err := SaveWorkspace(dir); err != nil {
		t.Fatalf("SaveWorkspace: %v", err)
	}
	if got := LoadSettings().Workspace; got != dir {
		t.Fatalf("saved workspace = %q, want %q", got, dir)
	}

	// The file is plain JSON at the documented location, not a secret store.
	path, ok := settingsPath()
	if !ok {
		t.Fatal("settingsPath reports no usable file")
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading settings: %v", err)
	}
	if want := filepath.Join(localAppDataOverride, "mech", "settings.json"); path != want {
		t.Fatalf("settings path = %q, want %q", path, want)
	}
	if len(body) == 0 || body[0] != '{' {
		t.Fatalf("settings file is not JSON: %q", body)
	}
}

func TestCorruptSettingsAreIgnored(t *testing.T) {
	useTempStore(t)

	path, _ := settingsPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := LoadSettings().Workspace; got != "" {
		t.Fatalf("corrupt settings yielded workspace %q, want empty", got)
	}
	fallback := t.TempDir()
	if got := StartupWorkspace(fallback); got != fallback {
		t.Fatalf("startup workspace = %q, want the fallback %q", got, fallback)
	}
}

func TestStartupWorkspaceUsesTheSavedDirectory(t *testing.T) {
	useTempStore(t)

	saved := t.TempDir()
	fallback := t.TempDir()
	if err := SaveWorkspace(saved); err != nil {
		t.Fatal(err)
	}
	if got := StartupWorkspace(fallback); got != saved {
		t.Fatalf("startup workspace = %q, want the saved %q", got, saved)
	}
}

func TestStartupWorkspaceFallsBackWhenSavedIsGone(t *testing.T) {
	useTempStore(t)
	gone := filepath.Join(t.TempDir(), "deleted-project")
	fallback := t.TempDir()
	if err := SaveWorkspace(gone); err != nil {
		t.Fatal(err)
	}
	if got := StartupWorkspace(fallback); got != fallback {
		t.Fatalf("startup workspace = %q, want the fallback %q when the saved folder is gone", got, fallback)
	}
}

// Moving the sandbox through the GUI or /workspace must be what the next
// launch opens — a switch that only lasts until shutdown is not a saved path.
func TestSetWorkspacePersistsTheChoice(t *testing.T) {
	useTempStore(t)

	a := NewApp(NewFakeRuntime(), nil, "proj")
	dir := t.TempDir()
	if err := a.SetWorkspace(dir); err != nil {
		t.Fatalf("SetWorkspace: %v", err)
	}

	ws, err := NewWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := LoadSettings().Workspace; got != ws.Root() {
		t.Fatalf("saved workspace = %q, want %q", got, ws.Root())
	}
}

// Clear sandbox is a destructive button, so the guard is part of the feature:
// it may empty a scratch folder and nothing that contains the operator's life.
func TestClearSandboxEmptiesOnlyTheScratchFolder(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}

	n, err := ClearSandbox(dir)
	if err != nil {
		t.Fatalf("ClearSandbox: %v", err)
	}
	if n != 2 {
		t.Fatalf("removed %d entries, want 2", n)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("sandbox still holds %d entries", len(entries))
	}
}

func TestClearSandboxRefusesDangerousFolders(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("no home directory to protect")
	}
	targets := []string{home, filepath.Dir(home), string(filepath.Separator)}
	for _, env := range []string{"SystemRoot", "ProgramFiles", "ProgramData"} {
		if dir := os.Getenv(env); dir != "" {
			targets = append(targets, dir, filepath.Join(dir, "nested"))
		}
	}
	for _, target := range targets {
		if _, err := ClearSandbox(target); err == nil {
			t.Errorf("ClearSandbox(%q) was allowed", target)
		}
	}
}
