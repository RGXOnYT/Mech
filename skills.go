package mech

import (
	"fmt"
	"strings"
	"unicode"
)

// Skills are optional instruction packs. Build is always the base behaviour;
// a skill adds focus, and the ones that used to be modes (plan, review,
// research) keep their tool gate so "review" still cannot write and "plan"
// still cannot call anything. Ask was retired entirely: Build with a
// question is just a conversation.
//
// A skill is plain data: a name for the menu, a hint for the card, and the
// sentences the model reads. Adding a built-in is adding one entry; operators
// can add their own from Settings and those live in Settings.Skills.

// Skill is one instruction pack.
type Skill struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Hint string `json:"hint,omitempty"`
	// Mode is the tool gate the skill implies: build, plan, ask, review or
	// research. Empty means build.
	Mode    string `json:"mode,omitempty"`
	Prompt  string `json:"prompt,omitempty"`
	Builtin bool   `json:"builtin,omitempty"`
}

// builtinSkills is the set that ships with the app, in menu order.
var builtinSkills = []Skill{
	{
		ID:      "build",
		Name:    "Build",
		Hint:    "The default: read, write, run, and finish the work",
		Mode:    "build",
		Builtin: true,
	},
	{
		ID:      "plan",
		Name:    "Plan",
		Hint:    "Outline the work before touching anything",
		Mode:    "plan",
		Builtin: true,
		Prompt: "Produce a short numbered plan (3-6 steps) for the task. Do not call tools, " +
			"do not write files, and keep code blocks under 10 lines. End by naming the first step.",
	},
	{
		ID:      "review",
		Name:    "Review",
		Hint:    "Read and judge; never edit",
		Mode:    "review",
		Builtin: true,
		Prompt: "You are reviewing, not building. Read what you need, then report the flaws you " +
			"found, most serious first, with the file and line. Do not change anything.",
	},
	{
		ID:      "research",
		Name:    "Research",
		Hint:    "Read the workspace and the web, cite sources",
		Mode:    "research",
		Builtin: true,
		Prompt: "You are researching. Use the workspace and the web, and cite where each fact came " +
			"from. Say plainly when you could not confirm something.",
	},
	{
		ID:      "debug",
		Name:    "Debug",
		Hint:    "Find the root cause before patching",
		Mode:    "build",
		Builtin: true,
		Prompt: "Work like a debugger: reproduce, minimise, form one hypothesis, test it, then fix the " +
			"root cause. Say what evidence changed your mind. Do not paper over a failure.",
	},
	{
		ID:      "test",
		Name:    "Test",
		Hint:    "Write and run fast, deterministic tests",
		Mode:    "build",
		Builtin: true,
		Prompt: "Focus on tests. Prefer fast, deterministic checks that pin behaviour. Run the tests " +
			"you add and report the real output, including failures.",
	},
	{
		ID:      "docs",
		Name:    "Docs",
		Hint:    "Explain why, close to the code",
		Mode:    "build",
		Builtin: true,
		Prompt: "Write documentation that answers why, stays close to the code, and can be checked. " +
			"Prefer a short example over a paragraph of adjectives.",
	},
	{
		ID:      "refactor",
		Name:    "Refactor",
		Hint:    "Small, behaviour-preserving steps",
		Mode:    "build",
		Builtin: true,
		Prompt: "Refactor in small, behaviour-preserving steps. Keep the public behaviour identical, " +
			"run the checks after each step, and stop if a step cannot be verified.",
	},
	{
		ID:      "security",
		Name:    "Security",
		Hint:    "Audit for OWASP-class flaws",
		Mode:    "review",
		Builtin: true,
		Prompt: "Audit the change for security. Look for injection, path escape, secret leakage, " +
			"missing authorisation and unsafe defaults. Report exploitability and a concrete fix; do not edit.",
	},
	{
		ID:      "simplify",
		Name:    "Simplify",
		Hint:    "Remove what is not needed",
		Mode:    "build",
		Builtin: true,
		Prompt: "Reduce complexity: delete dead code, flatten needless layers, and make illegal states " +
			"unrepresentable. Do not add options or abstractions for a future that is not here.",
	},
}

// AllSkills returns the built-in set. The window shows these before the
// operator's own skills, so the familiar names never move.
func AllSkills() []Skill {
	out := make([]Skill, len(builtinSkills))
	copy(out, builtinSkills)
	return out
}

// BuiltinSkill reports whether id names a skill that ships with the app.
func BuiltinSkill(id string) bool {
	want := strings.ToLower(strings.TrimSpace(id))
	for _, s := range builtinSkills {
		if s.ID == want {
			return true
		}
	}
	return false
}

// SkillByID finds a built-in skill.
func SkillByID(id string) (Skill, bool) {
	want := strings.ToLower(strings.TrimSpace(id))
	for _, s := range builtinSkills {
		if s.ID == want {
			return s, true
		}
	}
	return Skill{}, false
}

// FindSkill finds a built-in or an operator-defined skill.
func (s Settings) FindSkill(id string) (Skill, bool) {
	want := strings.ToLower(strings.TrimSpace(id))
	if want == "" {
		want = "build"
	}
	if sk, ok := SkillByID(want); ok {
		return sk, true
	}
	for _, sk := range s.Skills {
		if sk.ID == want {
			return sk, true
		}
	}
	return Skill{}, false
}

// AllSkills returns the built-ins followed by the operator's own, with
// duplicates removed. A stored skill may not shadow a built-in id, but an old
// settings file could still contain one, so the check is repeated here.
func (s Settings) AllSkills() []Skill {
	out := AllSkills()
	seen := make(map[string]bool, len(out)+len(s.Skills))
	for _, sk := range out {
		seen[sk.ID] = true
	}
	for _, sk := range s.Skills {
		sk = normaliseSkill(sk)
		if sk.ID == "" || seen[sk.ID] {
			continue
		}
		seen[sk.ID] = true
		out = append(out, sk)
	}
	return out
}

// ModeOfSkill is the tool gate a skill implies. An explicit mode wins, so an
// operator-defined skill can be a planner or a reviewer; otherwise the id of a
// built-in decides, and anything unknown gets the full tool set.
func ModeOfSkill(sk Skill) Mode {
	switch strings.ToLower(strings.TrimSpace(sk.Mode)) {
	case "plan":
		return ModePlan
	case "review":
		return ModeReview
	case "research":
		return ModeResearch
	case "build":
		return ModeBuild
	}
	switch sk.ID {
	case "plan":
		return ModePlan
	case "review", "security":
		return ModeReview
	case "research":
		return ModeResearch
	default:
		return ModeBuild
	}
}

// normaliseSkill trims a skill and derives an id from its name when it has
// none. It never marks a skill as built-in: that flag belongs to the app.
func normaliseSkill(sk Skill) Skill {
	sk.Name = strings.TrimSpace(sk.Name)
	sk.Hint = strings.TrimSpace(sk.Hint)
	sk.Prompt = strings.TrimSpace(sk.Prompt)
	sk.Mode = strings.ToLower(strings.TrimSpace(sk.Mode))
	switch sk.Mode {
	case "plan", "review", "research", "build":
	default:
		sk.Mode = "build"
	}
	sk.ID = slugID(sk.ID)
	if sk.ID == "" {
		sk.ID = slugID(sk.Name)
	}
	sk.Builtin = false
	return sk
}

// slugID turns a name into a stable id: lowercase letters and digits, joined
// by single dashes. It returns "" when nothing usable is left.
func slugID(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
		default:
			dash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// SkillView implements SkillManager: with no name it lists every skill
// Mech offers; with a name it returns that skill's full instructions
// (the OpenCode "skill" load tool).
func (a *App) SkillView(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		var lines []string
		for _, sk := range a.settings.AllSkills() {
			tag := "custom"
			if sk.Builtin {
				tag = "built-in"
			}
			line := fmt.Sprintf("%s (%s, mode %s)", sk.ID, tag, sk.Mode)
			if sk.Name != "" && sk.Name != sk.ID {
				line += " — " + sk.Name
			}
			if sk.Hint != "" {
				line += ": " + sk.Hint
			}
			lines = append(lines, line)
		}
		return "Skills Mech offers (load one by name with the skill tool):\n" + strings.Join(lines, "\n"), nil
	}
	sk, ok := a.settings.FindSkill(name)
	if !ok {
		return "", fmt.Errorf("no skill %q — call skill with no name to list them", name)
	}
	prompt := strings.TrimSpace(sk.Prompt)
	if prompt == "" {
		prompt = "(the plain base behaviour — no extra instructions)"
	}
	return fmt.Sprintf("# %s (%s)\n\n%s", sk.Name, sk.Mode, prompt), nil
}

// SkillManage implements SkillManager: create/edit/delete the operator's
// own skills. Built-ins ship with the app and cannot be edited or removed.
func (a *App) SkillManage(action, name, mode, prompt, oldText, newText string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "list":
		return a.SkillView("")
	case "create":
		if strings.TrimSpace(name) == "" {
			return "", fmt.Errorf("skill_manage create needs a name")
		}
		added, err := a.AddSkill(Skill{Name: name, Mode: mode, Prompt: prompt})
		if err != nil {
			return "", err
		}
		return "created skill " + added.ID + " — load it with the skill tool or pick it in Settings", nil
	case "edit":
		sk, ok := a.settings.FindSkill(name)
		if !ok {
			return "", fmt.Errorf("no skill %q", name)
		}
		if sk.Builtin {
			return "", fmt.Errorf("built-in skills ship with the app and cannot be edited")
		}
		if oldText != "" {
			if newText == "" {
				return "", fmt.Errorf("edit with old_text needs new_text")
			}
			if n := strings.Count(sk.Prompt, oldText); n != 1 {
				return "", fmt.Errorf("old_text matches %d times in %s, want exactly once", n, sk.ID)
			}
		} else if prompt == "" && mode == "" {
			return "", fmt.Errorf("edit needs a new prompt, a mode, or old_text/new_text")
		}
		err := UpdateSettings(func(s *Settings) {
			for i := range s.Skills {
				if s.Skills[i].ID == sk.ID {
					if oldText != "" {
						s.Skills[i].Prompt = strings.Replace(s.Skills[i].Prompt, oldText, newText, 1)
					} else if prompt != "" {
						s.Skills[i].Prompt = prompt
					}
					if mode != "" {
						s.Skills[i].Mode = mode
					}
					break
				}
			}
		})
		if err != nil {
			return "", err
		}
		a.settings.Skills = LoadSettings().Skills
		return "updated skill " + sk.ID, nil
	case "delete":
		sk, ok := a.settings.FindSkill(name)
		if !ok {
			return "", fmt.Errorf("no skill %q", name)
		}
		if sk.Builtin {
			return "", fmt.Errorf("built-in skills ship with the app and cannot be deleted")
		}
		err := UpdateSettings(func(s *Settings) {
			kept := s.Skills[:0]
			for _, k := range s.Skills {
				if k.ID != sk.ID {
					kept = append(kept, k)
				}
			}
			s.Skills = kept
		})
		if err != nil {
			return "", err
		}
		a.settings.Skills = LoadSettings().Skills
		for _, sess := range a.mgr.Tabs {
			if sess.Skill == sk.ID {
				sess.Skill = "build"
				sess.Mode = ModeBuild
			}
		}
		return "deleted skill " + sk.ID, nil
	default:
		return "", fmt.Errorf("unknown skill_manage action %q (create, edit, delete, list)", action)
	}
}
