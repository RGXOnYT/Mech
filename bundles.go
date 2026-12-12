package mech

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Bundles are one-click installs of everything at once — skills, MCP
// servers and plugins — in the spirit of Hermes/OpenCode plugin bundles:
// click Install (or /bundles install <id>) and the whole set lands in the
// operator's profile config, live, with no relaunch: skills appear in
// Settings immediately and the MCP/plugin managers restart in place.
//
//go:embed bundles/roblox-skills/*.md
var robloxSkillsFS embed.FS

// BundleSkill is one skill as a bundle carries it: display name plus the
// instruction text that becomes a Mech custom skill on install.
type BundleSkill struct {
	Name   string
	Mode   string
	Prompt string
}

// Bundle is one installable set.
type Bundle struct {
	ID          string
	Name        string
	Description string
	Note        string
	Skills      []BundleSkill
	MCPServers  map[string]MCPServerConfig
	Plugins     map[string]MCPServerConfig
}

// BuiltinBundles returns the bundles that ship with the app.
func BuiltinBundles() []Bundle {
	return []Bundle{robloxStudioBundle()}
}

func robloxStudioBundle() Bundle {
	var skills []BundleSkill
	entries, _ := fs.ReadDir(robloxSkillsFS, "bundles/roblox-skills")
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		body, err := robloxSkillsFS.ReadFile("bundles/roblox-skills/" + e.Name())
		if err != nil {
			continue
		}
		name, prompt := parseSkillFile(e.Name(), string(body))
		skills = append(skills, BundleSkill{Name: name, Mode: "build", Prompt: prompt})
	}
	sort.Slice(skills, func(i, j int) bool { return skills[i].Name < skills[j].Name })
	return Bundle{
		ID:          "roblox-studio",
		Name:        "Roblox Studio",
		Description: "23 Roblox skills (architecture, Luau, UI, world building, security, liveops and more) plus the official Roblox Studio MCP server.",
		Note: "Skills by EL4CTEO (MIT — vendored in bundles/roblox-skills with its license). " +
			"To enable the MCP server in Roblox Studio: open Studio Settings → Plugins and enable the " +
			"MCP server (Model Context Protocol), keep Studio open while Mech uses it, then run /mcp reload in Mech if needed.",
		Skills: skills,
		MCPServers: map[string]MCPServerConfig{
			"roblox": {
				Command: "cmd.exe",
				Args:    []string{"/c", `%LOCALAPPDATA%\Roblox\mcp.bat`},
			},
		},
	}
}

// parseSkillFile splits an upstream SKILL.md into its frontmatter name
// and its instruction body.
func parseSkillFile(filename, body string) (name, prompt string) {
	name = strings.TrimSuffix(filename, ".md")
	prompt = strings.TrimSpace(body)
	if strings.HasPrefix(body, "---\n") {
		rest := body[4:]
		if end := strings.Index(rest, "\n---"); end >= 0 {
			for _, line := range strings.Split(rest[:end], "\n") {
				if strings.HasPrefix(line, "name:") {
					name = strings.TrimSpace(strings.TrimPrefix(line, "name:"))
				}
			}
			prompt = strings.TrimSpace(rest[end+4:])
		}
	}
	return name, prompt
}

// bundleInstalled reports whether everything in b is already in the
// operator's profile (skills in settings, servers in the config files).
func (a *App) bundleInstalled(b Bundle) bool {
	for _, bs := range b.Skills {
		if _, ok := a.settings.FindSkill(slugID(bs.Name)); !ok {
			return false
		}
	}
	mcp := LoadMCPConfig(nil)
	for name := range b.MCPServers {
		if _, ok := mcp[name]; !ok {
			return false
		}
	}
	plugins := loadProfilePlugins()
	for name := range b.Plugins {
		if _, ok := plugins[name]; !ok {
			return false
		}
	}
	return true
}

// ApplyBundle installs one bundle into the profile and hot-reloads the
// managers, so skills, MCP servers and plugins take effect immediately.
func (a *App) ApplyBundle(id string) (string, error) {
	var b *Bundle
	for i, cand := range BuiltinBundles() {
		if cand.ID == id {
			b = &BuiltinBundles()[i]
			break
		}
	}
	if b == nil {
		return "", fmt.Errorf("unknown bundle %q (see /bundles)", id)
	}

	added, skipped := 0, 0
	var toAdd []Skill
	for _, bs := range b.Skills {
		if _, ok := a.settings.FindSkill(slugID(bs.Name)); ok {
			skipped++
			continue
		}
		toAdd = append(toAdd, Skill{Name: bs.Name, Mode: bs.Mode, Prompt: bs.Prompt})
		added++
	}
	if len(toAdd) > 0 {
		err := UpdateSettings(func(s *Settings) {
			s.Skills = append(s.Skills, toAdd...)
		})
		if err != nil {
			return "", err
		}
		a.settings.Skills = LoadSettings().Skills
	}

	mcpAdded := 0
	if len(b.MCPServers) > 0 {
		servers := LoadMCPConfig(nil)
		for name, cfg := range b.MCPServers {
			if _, ok := servers[name]; !ok {
				servers[name] = cfg
				mcpAdded++
			}
		}
		if mcpAdded > 0 {
			if err := saveProfileMCPs(servers); err != nil {
				return "", err
			}
		}
	}

	pluginAdded := 0
	if len(b.Plugins) > 0 {
		plugins := loadProfilePlugins()
		for name, cfg := range b.Plugins {
			if _, ok := plugins[name]; !ok {
				plugins[name] = cfg
				pluginAdded++
			}
		}
		if pluginAdded > 0 {
			if err := saveProfilePlugins(plugins); err != nil {
				return "", err
			}
		}
	}

	defaultMCP.Reload(a.workspace)
	defaultPlugins.Reload(a.workspace)

	summary := fmt.Sprintf("Bundle %q installed: %d skill(s) added, %d already present; %d MCP server(s) and %d plugin(s) added. Live now, no relaunch needed — skills are in Settings, MCP/plugin tools register as their handshakes land (/mcp, /plugin).",
		b.Name, added, skipped, mcpAdded, pluginAdded)
	a.pushSystem(summary)
	a.status = "Bundle installed: " + b.Name
	return summary, nil
}

func saveProfileMCPs(servers map[string]MCPServerConfig) error {
	dir, ok := profileDir()
	if !ok {
		return fmt.Errorf("no profile directory: %%LOCALAPPDATA%% is not set")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	body, err := json.MarshalIndent(map[string]any{"mcpServers": servers}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "mcp.json"), append(body, '\n'), 0o600)
}
