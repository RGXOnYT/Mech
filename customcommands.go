package mech

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Custom slash commands, the OpenCode shape: markdown files in
// .mech/commands/ whose body is a prompt template. Typing
// /<filename-stem> <args> submits the template with $ARGUMENTS (or
// {{args}}) replaced by the joined arguments. An optional frontmatter
// `description:` becomes the palette hint; built-in commands win ties.

type customCommand struct {
	Name        string
	Description string
	Template    string
}

func (a *App) customCommands() []customCommand {
	if a.workspace == nil {
		return nil
	}
	dir, err := a.workspace.Resolve(".mech/commands")
	if err != nil {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []customCommand
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".md") {
			continue
		}
		body, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		desc, tmpl := parseCustomCommand(string(body))
		out = append(out, customCommand{
			Name:        strings.TrimSuffix(e.Name(), filepath.Ext(e.Name())),
			Description: desc,
			Template:    tmpl,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (a *App) customCommand(name string) (string, bool) {
	for _, c := range a.customCommands() {
		if strings.EqualFold(c.Name, name) {
			return c.Template, true
		}
	}
	return "", false
}

// parseCustomCommand splits optional frontmatter (description:) from the
// prompt template. Without frontmatter the first non-empty line doubles
// as the description in the palette.
func parseCustomCommand(body string) (desc, tmpl string) {
	tmpl = strings.TrimSpace(body)
	if strings.HasPrefix(tmpl, "---\n") {
		rest := tmpl[4:]
		if end := strings.Index(rest, "\n---"); end >= 0 {
			for _, line := range strings.Split(rest[:end], "\n") {
				if strings.HasPrefix(line, "description:") {
					desc = strings.TrimSpace(strings.TrimPrefix(line, "description:"))
				}
			}
			tmpl = strings.TrimSpace(rest[end+4:])
		}
	}
	if desc == "" {
		for _, line := range strings.Split(tmpl, "\n") {
			if strings.TrimSpace(line) != "" {
				desc = strings.TrimSpace(line)
				break
			}
		}
	}
	return desc, tmpl
}
