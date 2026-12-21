package mech

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Forking branches a conversation into a new tab. A fork copies the
// conversation and its settings; a duplicate also carries the unsent draft
// and attachments.
func TestForkAndDuplicateSession(t *testing.T) {
	a := NewApp(NewFakeRuntime(), nil, "proj")
	s := a.Manager().ActiveSession()
	s.Title = "Exporter"
	s.Goal = "ship it"
	s.Mode = ModeResearch
	s.Skill = "research"
	s.Style = "terse"
	s.Rules = "no new deps"
	s.Autonomy = "low"
	s.Budget = 1234
	s.PushEntry(TranscriptEntry{Kind: EntryUser, Text: "hello"})
	s.PushEntry(TranscriptEntry{Kind: EntryAssistant, Text: "hi there"})
	base := len(s.Transcript)
	if base < 2 {
		t.Fatalf("setup transcript = %d rows", base)
	}
	s.Draft = "half typed"
	s.Attachments = []Attachment{{ID: "a1", Name: "shot.png", MIME: "image/png", Kind: "image", Size: 12}}

	if cmds := a.ForkSession(s.ID, false); len(cmds) != 0 {
		t.Fatalf("fork returned commands: %+v", cmds)
	}
	fork := a.Manager().ActiveSession()
	if fork.ID == s.ID {
		t.Fatal("fork did not open a new active tab")
	}
	if fork.Title != "Exporter (fork)" {
		t.Errorf("fork title = %q", fork.Title)
	}
	if fork.Goal != s.Goal || fork.Mode != s.Mode || fork.Skill != s.Skill ||
		fork.Style != s.Style || fork.Rules != s.Rules || fork.Autonomy != s.Autonomy || fork.Budget != s.Budget {
		t.Errorf("fork did not carry the settings: %+v", fork)
	}
	if len(fork.Transcript) != base || fork.Transcript[base-2].Text != "hello" || fork.Transcript[base-1].Text != "hi there" {
		t.Errorf("fork transcript = %+v", fork.Transcript)
	}
	if fork.Draft != "" || len(fork.Attachments) != 0 {
		t.Errorf("a plain fork must not carry the draft/attachments: draft=%q att=%d", fork.Draft, len(fork.Attachments))
	}
	if !strings.Contains(a.Status(), "Forked") {
		t.Errorf("status = %q, want it to say Forked", a.Status())
	}
	// The source tab keeps its own transcript and draft.
	if len(s.Transcript) != base || s.Draft != "half typed" {
		t.Errorf("source changed after fork: %+v", s)
	}
	// The transcript slice must be independent.
	fork.PushEntry(TranscriptEntry{Kind: EntryUser, Text: "only in the fork"})
	if len(s.Transcript) != base {
		t.Errorf("forking shared the transcript slice: source has %d rows, want %d", len(s.Transcript), base)
	}

	// A duplicate carries the draft and attachments too.
	if cmds := a.ForkSession(s.ID, true); len(cmds) != 0 {
		t.Fatalf("duplicate returned commands: %+v", cmds)
	}
	dup := a.Manager().ActiveSession()
	if dup.ID == s.ID || dup.ID == fork.ID {
		t.Fatal("duplicate did not open its own tab")
	}
	if dup.Title != "Exporter (copy)" {
		t.Errorf("duplicate title = %q", dup.Title)
	}
	if dup.Draft != "half typed" || len(dup.Attachments) != 1 || dup.Attachments[0].Name != "shot.png" {
		t.Errorf("duplicate did not carry the draft/attachments: draft=%q att=%+v", dup.Draft, dup.Attachments)
	}
	dup.Attachments[0].Name = "changed.png"
	if s.Attachments[0].Name != "shot.png" {
		t.Error("duplicate shared the attachment slice with the source")
	}
	if !strings.Contains(a.Status(), "Duplicated") {
		t.Errorf("status = %q, want it to say Duplicated", a.Status())
	}

	// A missing tab says so instead of panicking.
	if cmds := a.ForkSession("nope", false); len(cmds) != 0 || !strings.Contains(a.Status(), "No session") {
		t.Errorf("fork of missing tab: cmds=%v status=%q", cmds, a.Status())
	}
}

// "Always allow" resolves the pending call and turns the tool on in the
// custom allow-list so it does not ask again.
func TestApproveAlwaysAllowsTheTool(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	a := NewApp(NewFakeRuntime(), nil, "proj")
	s := a.Manager().ActiveSession()
	s.PendingApprovals = []PendingApproval{{CallID: "c1", Tool: "draw", Reason: "draw pixel → sprite.png"}}
	if a.Policy().Allows("draw", nil) {
		t.Fatal("balanced policy should ask about draw before approval")
	}

	cmds := a.ApproveAlways()
	if len(cmds) != 1 || cmds[0].Kind != EffectApprove || cmds[0].CallID != "c1" {
		t.Fatalf("cmds = %+v, want one approve for c1", cmds)
	}
	if len(s.PendingApprovals) != 0 {
		t.Errorf("pending approvals = %d, want 0", len(s.PendingApprovals))
	}
	if !a.Policy().Allows("draw", nil) {
		t.Error("draw must be allowed without asking after Always allow")
	}
	if a.Policy().Mode != ApprovalCustom {
		t.Errorf("policy mode = %v, want custom", a.Policy().Mode)
	}
	if !strings.Contains(a.Status(), "draw") || !strings.Contains(a.Status(), "always") {
		t.Errorf("status = %q, want it to mention draw and always", a.Status())
	}

	// Nothing pending is a no-op with a clear status.
	cmds = a.ApproveAlways()
	if len(cmds) != 0 || !strings.Contains(a.Status(), "Nothing") {
		t.Errorf("empty approve always: cmds=%v status=%q", cmds, a.Status())
	}
}

// Reset defaults restores appearance, sound and compression without wiping
// the approval policy, workspace or provider choice.
func TestResetSettingsRestoresDefaultsOnly(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	a := NewApp(NewFakeRuntime(), nil, "proj")
	a.SetApprovalMode(ApprovalZero)

	s := a.Settings()
	s.Theme = "light"
	s.Accent = "#ff0000"
	s.Compact = true
	s.FontSize = 18
	s.Layout = "focus"
	s.SeasonalThemes = false
	s.SeasonOverride = "winter"
	s.MusicEnabled = false
	s.MusicVolume = 80
	s.Muffle = false
	s.AutoCompress = false
	s.CompressFloor = 1234
	s.FinishSound = false
	if err := a.UpdateSettings(s); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}

	if err := a.ResetSettings(); err != nil {
		t.Fatalf("ResetSettings: %v", err)
	}
	got := a.Settings()
	want := DefaultSettings()
	if got.Theme != want.Theme || got.Accent != want.Accent || got.Compact != want.Compact ||
		got.FontSize != want.FontSize || got.Layout != want.Layout ||
		got.SeasonalThemes != want.SeasonalThemes || got.SeasonOverride != want.SeasonOverride ||
		got.MusicEnabled != want.MusicEnabled || got.MusicVolume != want.MusicVolume || got.Muffle != want.Muffle ||
		got.AutoCompress != want.AutoCompress || got.CompressFloor != want.CompressFloor ||
		got.CompressPctSmall != want.CompressPctSmall || got.CompressPctMid != want.CompressPctMid ||
		got.FinishSound != want.FinishSound {
		t.Errorf("settings after reset = %+v, want defaults %+v", got, want)
	}
	if a.Policy().Mode != ApprovalZero {
		t.Errorf("reset changed the approval mode to %v, want it kept", a.Policy().Mode)
	}
	if !strings.Contains(a.Status(), "reset") {
		t.Errorf("status = %q, want it to say the settings were reset", a.Status())
	}
	// The reset is persisted, not only held in memory.
	if saved := LoadSettings(); saved.Theme != want.Theme || saved.MusicEnabled != want.MusicEnabled {
		t.Errorf("saved settings after reset = %+v, want defaults", saved)
	}
}

// ExportSession writes the chosen tab's transcript without switching focus.
func TestExportSessionByID(t *testing.T) {
	dir := t.TempDir()
	ws, err := NewWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp(NewFakeRuntime(), ws, "proj")
	first := a.Manager().ActiveSession()
	first.Title = "First Tab"
	first.Goal = "the goal"
	first.PushEntry(TranscriptEntry{Kind: EntryUser, Text: "question one"})
	first.PushEntry(TranscriptEntry{Kind: EntryAssistant, Text: "answer one"})
	a.NewSession()
	second := a.Manager().ActiveSession()
	second.Title = "Second Tab"

	if cmds := a.ExportSession(first.ID, "md"); len(cmds) != 0 {
		t.Fatalf("ExportSession returned commands: %+v", cmds)
	}
	if a.Manager().Active != second.ID {
		t.Error("exporting another tab must not switch focus")
	}
	entries, err := os.ReadDir(filepath.Join(dir, "exports"))
	if err != nil {
		t.Fatalf("exports folder: %v", err)
	}
	if len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), ".md") {
		t.Fatalf("exports = %v, want one .md file", entries)
	}
	body, err := os.ReadFile(filepath.Join(dir, "exports", entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	for _, want := range []string{"# First Tab", "**Goal:** the goal", "question one", "answer one"} {
		if !strings.Contains(text, want) {
			t.Errorf("markdown export is missing %q:\n%s", want, text)
		}
	}
	if !strings.Contains(a.Status(), "First Tab") {
		t.Errorf("status = %q, want it to name the exported tab", a.Status())
	}

	// JSON and plain text are valid formats too.
	a.ExportSession(first.ID, "json")
	a.ExportSession(first.ID, "txt")
	entries, _ = os.ReadDir(filepath.Join(dir, "exports"))
	if len(entries) != 3 {
		t.Errorf("exports after md/json/txt = %d, want 3", len(entries))
	}
	if cmds := a.ExportSession(first.ID, "pdf"); len(cmds) != 0 || !strings.Contains(a.Status(), "Usage") {
		t.Errorf("bad export format: cmds=%v status=%q", cmds, a.Status())
	}

	// An unknown id falls back to the active tab.
	a.ExportSession("nope", "md")
	entries, _ = os.ReadDir(filepath.Join(dir, "exports"))
	if len(entries) != 4 {
		t.Errorf("exports after unknown-id fallback = %d, want 4", len(entries))
	}
}

// Saved conversations carry a one-line preview and can be deleted from the
// switcher without touching open tabs.
func TestSavedSessionsPreviewAndDelete(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	a := NewApp(NewFakeRuntime(), nil, "proj")
	s := a.Manager().ActiveSession()
	s.Title = "Keep me"
	s.PushEntry(TranscriptEntry{Kind: EntryUser, Text: "the preview line that should show"})
	s.PushEntry(TranscriptEntry{Kind: EntryAssistant, Text: "answer"})
	rows := len(s.Transcript)
	if err := SaveSessions(a.Manager()); err != nil {
		t.Fatalf("SaveSessions: %v", err)
	}

	list := SavedSessionList()
	if len(list) != 1 {
		t.Fatalf("saved list = %+v, want one entry", list)
	}
	if list[0].Count != rows {
		t.Errorf("saved count = %d, want %d", list[0].Count, rows)
	}
	if !strings.Contains(list[0].Preview, "the preview line") {
		t.Errorf("saved preview = %q, want the first user message", list[0].Preview)
	}
	if len([]rune(list[0].Preview)) > 140 {
		t.Errorf("saved preview is too long: %d runes", len([]rune(list[0].Preview)))
	}

	if err := DeleteSavedSession("  "); err == nil {
		t.Error("DeleteSavedSession with an empty id must fail")
	}
	if err := DeleteSavedSession("missing"); err == nil {
		t.Error("DeleteSavedSession with an unknown id must fail")
	}
	if err := DeleteSavedSession(list[0].ID); err != nil {
		t.Fatalf("DeleteSavedSession: %v", err)
	}
	if got := SavedSessionList(); len(got) != 0 {
		t.Errorf("saved list after delete = %+v, want empty", got)
	}
	if err := DeleteSavedSession(list[0].ID); err == nil {
		t.Error("deleting the same saved conversation twice must fail")
	}
	// The open tab is untouched.
	if a.Manager().Session(s.ID) == nil || len(s.Transcript) != rows {
		t.Error("deleting a saved copy must not touch the open tab")
	}
}

// The snapshot carries the effort levels the current model reported so the
// window can cycle only the levels that exist.
func TestSnapshotCarriesModelEfforts(t *testing.T) {
	a := NewApp(NewFakeRuntime(), nil, "proj")
	key := modelKey(a.CurrentProvider(), a.Snapshot().Model)
	a.modelEfforts[key] = []Effort{EffortLow, EffortHigh}
	snap := a.Snapshot()
	if len(snap.ModelEfforts) != 2 || snap.ModelEfforts[0] != "low" || snap.ModelEfforts[1] != "high" {
		t.Errorf("snapshot.ModelEfforts = %v, want [low high]", snap.ModelEfforts)
	}
}

// /templates includes the drawing starter, so the new draw tool is
// discoverable from the slash list too.
func TestTemplatesIncludeDraw(t *testing.T) {
	found := false
	for _, tpl := range templates() {
		if tpl.Name == "draw" {
			found = true
			if !strings.Contains(strings.ToLower(tpl.Text), "draw") {
				t.Errorf("draw template text = %q", tpl.Text)
			}
		}
	}
	if !found {
		t.Error("templates() has no draw starter")
	}
	a := NewApp(NewFakeRuntime(), nil, "proj")
	a.RunSlash("/templates draw")
	s := a.Manager().ActiveSession()
	if !strings.Contains(strings.ToLower(s.Draft), "draw") {
		t.Errorf("draft after /templates draw = %q", s.Draft)
	}
}
