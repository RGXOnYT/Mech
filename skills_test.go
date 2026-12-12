package mech

import (
	"strings"
	"testing"
)

// Skills replaced modes: plan, review and research must still gate tools
// exactly as the modes did, and an operator's own skill must be able to pick a
// gate of its own. Ask was retired entirely.

func TestBuiltinSkillsCarryTheirMode(t *testing.T) {
	if _, ok := SkillByID("ask"); ok {
		t.Fatal("retired ask skill is still built in")
	}
	for _, id := range []string{"plan", "review", "research", "build"} {
		sk, ok := SkillByID(id)
		if !ok {
			t.Fatalf("built-in skill %q is missing", id)
		}
		if !sk.Builtin {
			t.Errorf("skill %q is not marked built-in", id)
		}
		if sk.Name == "" {
			t.Errorf("skill %q has no name", id)
		}
		if ModeOfSkill(sk) != modeForID(id) {
			t.Errorf("skill %q gates to %v, want %v", id, ModeOfSkill(sk), modeForID(id))
		}
	}
	if sk, _ := SkillByID("plan"); sk.Prompt == "" {
		t.Error("plan has no instructions for the model")
	}
	if sk, _ := SkillByID("build"); sk.Prompt != "" {
		t.Error("build must stay the plain base prompt")
	}
}

func modeForID(id string) Mode {
	switch id {
	case "plan":
		return ModePlan
	case "review":
		return ModeReview
	case "research":
		return ModeResearch
	default:
		return ModeBuild
	}
}

func TestNormaliseSkillSlugsAndClampsTheMode(t *testing.T) {
	sk := normaliseSkill(Skill{Name: "  Threat   Model  ", Prompt: "  look  ", Mode: "REVIEW"})
	if sk.ID != "threat-model" {
		t.Errorf("id = %q, want threat-model", sk.ID)
	}
	if sk.Mode != "review" {
		t.Errorf("mode = %q, want review", sk.Mode)
	}
	if sk.Prompt != "look" || sk.Builtin {
		t.Errorf("normalise kept %q / builtin=%v", sk.Prompt, sk.Builtin)
	}
	if got := normaliseSkill(Skill{Name: "x", Mode: "sideways"}).Mode; got != "build" {
		t.Errorf("unknown mode = %q, want build", got)
	}
}

func TestFindSkillSeesBuiltinsAndCustomSkills(t *testing.T) {
	s := Settings{Skills: []Skill{{ID: "threat-model", Name: "Threat Model", Mode: "review"}}}
	if sk, ok := s.FindSkill("plan"); !ok || sk.Name != "Plan" {
		t.Fatalf("built-in lookup failed: %+v %v", sk, ok)
	}
	if sk, ok := s.FindSkill("threat-model"); !ok || sk.Mode != "review" {
		t.Fatalf("custom lookup failed: %+v %v", sk, ok)
	}
	if _, ok := s.FindSkill("nope"); ok {
		t.Fatal("unknown skill was found")
	}
	all := s.AllSkills()
	if len(all) != len(AllSkills())+1 {
		t.Fatalf("AllSkills = %d rows, want %d", len(all), len(AllSkills())+1)
	}
	if all[len(all)-1].ID != "threat-model" {
		t.Fatalf("custom skill is not last: %+v", all[len(all)-1])
	}
}

func TestAppSkillLifecycle(t *testing.T) {
	useTempStore(t)
	a := NewApp(NewFakeRuntime(), nil, "proj")

	added, err := a.AddSkill(Skill{Name: "Threat Model", Mode: "review", Prompt: "Find the attack path."})
	if err != nil {
		t.Fatalf("AddSkill: %v", err)
	}
	if added.ID != "threat-model" || added.Builtin {
		t.Fatalf("added skill = %+v", added)
	}
	if _, err := a.AddSkill(Skill{Name: "Threat Model", Prompt: "again"}); err == nil {
		t.Fatal("a duplicate skill was accepted")
	}
	if _, err := a.AddSkill(Skill{Name: "plan", Prompt: "shadow"}); err == nil {
		t.Fatal("a built-in id was shadowed")
	}

	a.SetSkill(added.ID)
	s := a.mgr.ActiveSession()
	if s == nil {
		t.Fatal("no active session")
	}
	if s.Skill != added.ID || s.Mode != ModeReview {
		t.Fatalf("session skill/mode = %q/%v, want %q/review", s.Skill, s.Mode, added.ID)
	}
	if saved := LoadSettings(); len(saved.Skills) != 1 || saved.Skills[0].ID != added.ID {
		t.Fatalf("skill was not persisted: %+v", saved.Skills)
	}

	// The instructions reach the model, not just the chrome.
	prompt := a.promptWithGoal(s, "do the thing")
	if !strings.Contains(prompt, "Find the attack path.") {
		t.Fatalf("prompt does not carry the skill: %q", prompt)
	}

	if err := a.RemoveSkill(added.ID); err != nil {
		t.Fatalf("RemoveSkill: %v", err)
	}
	if s.Skill != "build" || s.Mode != ModeBuild {
		t.Fatalf("removed skill left session at %q/%v", s.Skill, s.Mode)
	}
	if err := a.RemoveSkill("plan"); err == nil {
		t.Fatal("a built-in skill was removed")
	}
}

func TestModeCommandKeepsSkillInStep(t *testing.T) {
	a := NewApp(NewFakeRuntime(), nil, "proj")
	s := a.Manager().ActiveSession()

	a.RunSlash("/mode research")
	if s.Mode != ModeResearch || s.Skill != "research" {
		t.Fatalf("/mode research left mode/skill at %v/%q", s.Mode, s.Skill)
	}
	a.RunSlash("/mode")
	if s.Skill != skillIDForMode(s.Mode) {
		t.Fatalf("/mode cycle left mode/skill at %v/%q", s.Mode, s.Skill)
	}
}

func TestForkAndResumeKeepTheSkill(t *testing.T) {
	useTempStore(t)
	t.Setenv("LOCALAPPDATA", t.TempDir())

	a := NewApp(NewFakeRuntime(), nil, "proj")
	added, err := a.AddSkill(Skill{Name: "Threat Model", Mode: "review", Prompt: "x"})
	if err != nil {
		t.Fatal(err)
	}
	a.SetSkill(added.ID)
	a.Manager().ActiveSession().PushEntry(TranscriptEntry{Kind: EntryUser, Text: "keep me"})

	a.RunSlash("/fork")
	if got := a.Manager().ActiveSession().Skill; got != added.ID {
		t.Fatalf("fork skill = %q, want %q", got, added.ID)
	}
	if err := SaveSessions(a.Manager()); err != nil {
		t.Fatal(err)
	}

	b := NewApp(NewFakeRuntime(), nil, "proj")
	b.Resume(1)
	if got := b.Manager().ActiveSession().Skill; got != added.ID {
		t.Fatalf("resumed skill = %q, want %q", got, added.ID)
	}
}

func TestSetRuntimeKeepsTheCompressionPolicy(t *testing.T) {
	useTempStore(t)
	a := NewApp(NewFakeRuntime(), nil, "proj")
	s := DefaultSettings()
	s.AutoCompress = true
	s.CompressFloor = 12345
	a.ApplySettings(s)

	rt, err := NewLiveRuntime(map[ProviderID]string{OpenAI: "stub"}, OpenAI, "m", EffortLow, nil)
	if err != nil {
		t.Fatal(err)
	}
	a.SetRuntime(rt)
	if got := rt.Compression(); !got.Auto || got.Floor != 12345 {
		t.Fatalf("compression after SetRuntime = %+v", got)
	}
}
