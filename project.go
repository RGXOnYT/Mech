package mech

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// ProjectContext gives the model an immediate, bounded picture of the workspace
// before it spends a round guessing what kind of project it is looking at.
// Layout, detected stack and the project's own commands, plus git state, are
// derived from disk on each prompt — no configuration, no stale index, and no
// silent drift when files change between turns.
//
// Everything here is capped: a huge monorepo must not push the operator's
// actual message out of the context window.
const maxProjectContextRunes = 4000

func ProjectContext(ws *Workspace) string {
	if ws == nil {
		return ""
	}
	var b strings.Builder
	if layout := projectLayout(ws.root); layout != "" {
		b.WriteString("Project layout (workspace-relative):\n")
		b.WriteString(layout)
	}
	if stack := projectStack(ws.root); stack != "" {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("Stack and project commands:\n")
		b.WriteString(stack)
	}
	if git := projectGit(ws.root); git != "" {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("Git state:\n")
		b.WriteString(git)
	}
	return truncateRunes(strings.TrimRight(b.String(), "\n"), maxProjectContextRunes)
}

// projectLayout lists the root and one level beneath it, with a hard ceiling
// on entries. Only the shape is shown: file sizes and full recursive trees
// belong to list_files/glob, not to every prompt.
func projectLayout(root string) string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return ""
	}
	var files, dirs []string
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") && name != ".github" && name != ".mech" {
			continue
		}
		if skipDirs[name] {
			continue
		}
		if e.IsDir() {
			dirs = append(dirs, name+"/")
		} else {
			files = append(files, name)
		}
	}
	limit := 60
	var b strings.Builder
	for i, f := range files {
		if i >= limit {
			fmt.Fprintf(&b, "… (%d more root files)\n", len(files)-limit)
			break
		}
		b.WriteString(f + "\n")
	}
	for _, d := range dirs {
		if strings.Count(b.String(), "\n") >= limit {
			fmt.Fprintf(&b, "… (%d more directories)\n", len(dirs))
			break
		}
		sub, err := os.ReadDir(filepath.Join(root, strings.TrimSuffix(d, "/")))
		if err != nil {
			b.WriteString(d + "\n")
			continue
		}
		var children []string
		for _, c := range sub {
			cn := c.Name()
			if strings.HasPrefix(cn, ".") || skipDirs[cn] {
				continue
			}
			if c.IsDir() {
				cn += "/"
			}
			children = append(children, cn)
			if len(children) == 8 {
				break
			}
		}
		if len(children) == 0 {
			b.WriteString(d + "\n")
		} else {
			fmt.Fprintf(&b, "%s [%s]\n", d, strings.Join(children, ", "))
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

var goModuleRe = regexp.MustCompile(`(?m)^\s*module\s+(\S+)`)
var makeTargetRe = regexp.MustCompile(`(?m)^([A-Za-z0-9_.-]+):\s*([^=]|$)`)

// projectStack detects manifests and reads the commands the project actually
// defines, rather than guessing from file extensions. Descriptions are short
// so the model knows both what to run and how to run it.
func projectStack(root string) string {
	var lines []string
	add := func(s string) { lines = append(lines, s) }
	has := func(name string) bool {
		_, err := os.Stat(filepath.Join(root, name))
		return err == nil
	}
	read := func(name string) string {
		body, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			return ""
		}
		return string(body)
	}

	if body := read("go.mod"); body != "" {
		line := "Go"
		if m := goModuleRe.FindStringSubmatch(body); len(m) > 1 {
			line += " (module " + strings.Trim(m[1], `"`) + ")"
		}
		add(line + " — checks: `go vet ./...`, `go test ./...`")
	}
	if body := read("package.json"); body != "" {
		var pkg struct {
			Name    string            `json:"name"`
			Scripts map[string]string `json:"scripts"`
		}
		if json.Unmarshal([]byte(body), &pkg) == nil {
			pm := "npm"
			switch {
			case has("pnpm-lock.yaml"):
				pm = "pnpm"
			case has("yarn.lock"):
				pm = "yarn"
			case has("bun.lockb") || has("bun.lock"):
				pm = "bun"
			}
			label := "Node/JS"
			if pkg.Name != "" {
				label += " (" + pkg.Name + ")"
			}
			add(label + " — package manager: " + pm)
			for _, key := range []string{"build", "test", "typecheck", "lint", "check", "dev"} {
				if cmd := pkg.Scripts[key]; cmd != "" {
					add(fmt.Sprintf("  `%s %s` → %s", pm, key, truncateRunes(cmd, 120)))
				}
			}
		}
	}
	if has("Cargo.toml") {
		add("Rust — checks: `cargo check`, `cargo test`")
	}
	if has("pyproject.toml") || has("requirements.txt") || has("setup.py") || has("pytest.ini") {
		add("Python — checks: `ruff check` / `pytest`")
	}
	if body := read("Makefile"); body != "" {
		var targets []string
		for _, m := range makeTargetRe.FindAllStringSubmatch(body, 8) {
			targets = append(targets, m[1])
		}
		if len(targets) > 0 {
			add("Make targets: " + strings.Join(targets, ", "))
		}
	}
	if has("CMakeLists.txt") {
		add("C/C++ (CMake)")
	}
	if matches, _ := filepath.Glob(filepath.Join(root, "*.csproj")); len(matches) > 0 {
		add("C# / .NET — checks: `dotnet build`, `dotnet test`")
	}
	if has("pubspec.yaml") {
		add("Flutter/Dart — checks: `flutter analyze`, `flutter test`")
	}
	if has("composer.json") {
		add("PHP — checks: `composer test`")
	}
	return strings.Join(lines, "\n")
}

// projectGit reports branch, recent commit and uncommitted changes so the
// model can tell a clean tree from one it (or the operator) has already dirtied.
func projectGit(root string) string {
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		return ""
	}
	if _, err := exec.LookPath("git"); err != nil {
		return ""
	}
	run := func(args ...string) string {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = root
		hideConsole(cmd)
		out, err := cmd.Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	var lines []string
	if branch := run("rev-parse", "--abbrev-ref", "HEAD"); branch != "" {
		lines = append(lines, "branch: "+branch)
	}
	if head := run("log", "-1", "--format=%h %s"); head != "" {
		lines = append(lines, "last commit: "+truncateRunes(head, 140))
	}
	if status := run("status", "--porcelain"); status != "" {
		rows := strings.Split(status, "\n")
		if len(rows) > 20 {
			rows = append(rows[:20], fmt.Sprintf("… (%d more changed files)", len(rows)-20))
		}
		lines = append(lines, "working tree:\n"+strings.Join(rows, "\n"))
	} else {
		lines = append(lines, "working tree: clean")
	}
	return strings.Join(lines, "\n")
}
