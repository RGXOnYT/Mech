package mech

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runGitIn(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestProjectContextDetectsLayoutStackAndGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	dir := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/demo\n\ngo 1.22\n")
	write("main.go", "package main\nfunc main() {}\n")
	write("package.json", `{"name":"demo-ui","scripts":{"build":"vite build","test":"vitest run","dev":"vite"}}`)
	write("pnpm-lock.yaml", "lockfileVersion: 9.0\n")
	write("Makefile", "build:\n\tgo build .\ntest:\n\tgo test ./...\n")
	write("src/app.ts", "export const x = 1;\n")
	write("node_modules/huge/index.js", "ignore me")
	write(".gitignore", "node_modules/\n")
	for _, args := range [][]string{{"init"}, {"add", "-A"}, {"commit", "-m", "first commit"}} {
		if out, err := runGitIn(dir, args...); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	ws, err := NewWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := ProjectContext(ws)
	for _, want := range []string{
		"main.go", "src/", "app.ts", "go.mod", "example.com/demo",
		"go test ./...", "pnpm test", "pnpm build", "Make targets: build, test",
		"branch:", "first commit", "working tree: clean",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("project context missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "huge/index.js") || strings.Contains(got, "node_modules") {
		t.Errorf("project context leaked node_modules:\n%s", got)
	}
}

func TestProjectContextCapsLargeTrees(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 120; i++ {
		name := filepath.Join(dir, "f"+itoa(i)+".txt")
		if err := os.WriteFile(name, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ws, err := NewWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := ProjectContext(ws)
	if len([]rune(got)) > maxProjectContextRunes {
		t.Fatalf("project context = %d runes, cap %d", len([]rune(got)), maxProjectContextRunes)
	}
	if !strings.Contains(got, "more root files") {
		t.Errorf("expected a truncation note:\n%s", got)
	}
}

func TestProjectContextNilWorkspace(t *testing.T) {
	if got := ProjectContext(nil); got != "" {
		t.Fatalf("nil workspace context = %q", got)
	}
}
