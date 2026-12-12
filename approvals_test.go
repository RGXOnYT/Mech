package mech

import "testing"

// Approvals persist like every other setting now: mode + per-tool ticks
// survive a restart instead of resetting to the constructor default.
func TestApprovalSettingsPersist(t *testing.T) {
	useTempStore(t)
	s := Settings{Version: settingsVersion, ApprovalMode: "custom", ApprovalTools: map[string]bool{"write_file": true}}
	if err := SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	got := LoadSettings()
	if got.ApprovalMode != "custom" || !got.ApprovalTools["write_file"] {
		t.Fatalf("reloaded approvals = %q/%v", got.ApprovalMode, got.ApprovalTools)
	}
	if got := (Settings{Version: settingsVersion, ApprovalMode: "yolo"}).Clamp(); got.ApprovalMode != "" {
		t.Fatalf("bogus approval mode normalized to %q, want empty (app default)", got.ApprovalMode)
	}

	a := NewApp(NewFakeRuntime(), nil, "proj")
	a.ApplySettings(Settings{Version: settingsVersion, ApprovalMode: "full"})
	if a.Policy().Mode != ApprovalFull {
		t.Fatalf("policy after apply = %v, want Full", a.Policy().Mode)
	}
	a.SetApprovalMode(ApprovalZero)
	if got := LoadSettings(); got.ApprovalMode != "zero" {
		t.Fatalf("persisted approval mode = %q, want zero", got.ApprovalMode)
	}
	a.SetToolAllowed("read_file", true)
	if got := LoadSettings(); got.ApprovalMode != "custom" || !got.ApprovalTools["read_file"] {
		t.Fatalf("persisted custom approvals = %q/%v", got.ApprovalMode, got.ApprovalTools)
	}
}

// The finish sound is on by default from v3, exactly once: a v2 file
// gains it in the migration, an explicit off at v3 stays off.
func TestFinishSoundMigration(t *testing.T) {
	if got := (Settings{Version: 2}).Clamp(); !got.FinishSound || got.Version != settingsVersion {
		t.Fatalf("v2 migration = finish %v v%d, want true v%d", got.FinishSound, got.Version, settingsVersion)
	}
	useTempStore(t)
	if err := SaveSettings(Settings{Version: settingsVersion, FinishSound: false}); err != nil {
		t.Fatal(err)
	}
	if got := LoadSettings(); got.FinishSound {
		t.Fatal("explicit finish-sound off did not stay off")
	}
}

// xhigh/max parse from provider vocabularies and clamp onto wire values
// the model actually accepts.
func TestEffortXHighMax(t *testing.T) {
	if e, ok := EffortByID("xhigh"); !ok || e != EffortXHigh {
		t.Errorf("EffortByID(xhigh) = %v,%v", e, ok)
	}
	if e, ok := EffortByID("max"); !ok || e != EffortMax {
		t.Errorf("EffortByID(max) = %v,%v", e, ok)
	}
	if e, ok := effortFromLevel("XHigh"); !ok || e != EffortXHigh {
		t.Errorf("effortFromLevel(XHigh) = %v,%v", e, ok)
	}
	if e, ok := effortFromLevel("max"); !ok || e != EffortMax {
		t.Errorf("effortFromLevel(max) = %v,%v", e, ok)
	}
	cases := []struct {
		e     Effort
		model string
		want  string
	}{
		{EffortMax, "gpt-4o", "xhigh"},
		{EffortMax, "gpt-5.2-mini", "max"},
		{EffortMax, "gpt-5.4", "max"},
		{EffortMax, "o3-mini", "high"},
		{EffortXHigh, "o3-mini", "high"},
		{EffortXHigh, "gpt-5.1-codex", "xhigh"},
		{EffortHigh, "gpt-4o", "high"},
	}
	for _, c := range cases {
		if got := openAIEffortName(c.e, c.model); got != c.want {
			t.Errorf("openAIEffortName(%v,%q) = %q, want %q", c.e, c.model, got, c.want)
		}
	}
	if len(AllEfforts) != 5 {
		t.Errorf("AllEfforts = %d levels, want 5", len(AllEfforts))
	}
}
