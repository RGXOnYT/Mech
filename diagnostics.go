package mech

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Diagnostics runs the project's own checks and reports them grouped:
// go vet for Go modules, tsc --noEmit for TypeScript projects, cargo
// check for Rust, ruff (or a syntax parse) for Python. Missing toolchains
// are skipped, not errors; with nothing to run the answer says so plainly
// instead of pretending the code is clean.

func (w *Workspace) Diagnostics(rel string) (string, error) {
	scopeDir := w.root
	if strings.TrimSpace(rel) != "" {
		full, err := w.Resolve(rel)
		if err != nil {
			return "", err
		}
		fi, err := os.Stat(full)
		if err != nil {
			return "", fmt.Errorf("%w: %s", ErrNotFound, rel)
		}
		if fi.IsDir() {
			scopeDir = full
		} else {
			scopeDir = filepath.Dir(full)
		}
	}

	var reports []string
	checks := 0
	run := func(name, dir string, timeout time.Duration, args ...string) {
		if _, err := exec.LookPath(args[0]); err != nil {
			return
		}
		checks++
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, args[0], args[1:]...)
		cmd.Dir = dir
		hideConsole(cmd)
		out, err := cmd.CombinedOutput()
		text := clipOutput(string(out))
		status := "ok"
		if err != nil {
			status = "FAILED"
		}
		if text == "" {
			text = "(no output)"
		}
		reports = append(reports, fmt.Sprintf("== %s (%s) ==\n%s", name, status, truncateRunes(text, 6000)))
	}
	relTo := func(dir string) string {
		r, err := filepath.Rel(w.root, dir)
		if err != nil || r == "." {
			return ""
		}
		return filepath.ToSlash(r)
	}
	withinRoot := func(dir string) bool {
		r, err := filepath.Rel(w.root, dir)
		return err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator))
	}

	// Go: find the enclosing module, vet it (or the scoped subtree).
	if modDir := findUpwards(scopeDir, w.root, "go.mod"); modDir != "" {
		pattern := "./..."
		if sub := relTo(scopeDir); sub != "" && withinRoot(scopeDir) {
			pattern = "./" + sub + "/..."
		}
		run("go vet", modDir, 180*time.Second, "go", "vet", pattern)
	}
	// TypeScript: only with a tsconfig in scope.
	if _, err := os.Stat(filepath.Join(scopeDir, "tsconfig.json")); err == nil {
		run("tsc --noEmit", scopeDir, 180*time.Second, "tsc", "--noEmit")
	}
	// Rust.
	if _, err := os.Stat(filepath.Join(scopeDir, "Cargo.toml")); err == nil {
		run("cargo check", scopeDir, 300*time.Second, "cargo", "check")
	}
	// Python: ruff if present, else a syntax parse of the .py files.
	pyFiles := collectPyFiles(scopeDir)
	if len(pyFiles) > 0 {
		if _, err := exec.LookPath("ruff"); err == nil {
			args := append([]string{"ruff", "check"}, pyFiles...)
			run("ruff check", scopeDir, 120*time.Second, args...)
		} else if py, ok := pythonInterpreter(); ok {
			args := append([]string{py, "-c", pySyntaxCheckScript}, pyFiles...)
			run("python syntax", scopeDir, 120*time.Second, args...)
		}
	}

	if checks == 0 {
		return "No diagnostics available here: no go.mod, tsconfig.json, Cargo.toml or .py files found in scope.", nil
	}
	return fmt.Sprintf("%d check(s) ran.\n\n%s", checks, strings.Join(reports, "\n\n")), nil
}

const pySyntaxCheckScript = "import ast,sys\nbad=0\nfor f in sys.argv[1:]:\n    try:\n        ast.parse(open(f,encoding='utf-8').read(),f)\n    except SyntaxError as e:\n        bad=1; print(f'{f}:{e.lineno}: {e.msg}')\nsys.exit(bad)"

func pythonInterpreter() (string, bool) {
	// `python` first: on Windows `python3` is often the Store stub.
	for _, name := range []string{"python", "python3", "py"} {
		if p, err := exec.LookPath(name); err == nil {
			return p, true
		}
	}
	return "", false
}

func findUpwards(start, stopAt, name string) string {
	for dir := start; ; {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return dir
		}
		if filepath.Clean(dir) == filepath.Clean(stopAt) {
			return ""
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

func collectPyFiles(dir string) []string {
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && skipDirs[d.Name()] {
			return filepath.SkipDir
		}
		if !d.IsDir() && strings.HasSuffix(strings.ToLower(d.Name()), ".py") && len(out) < 50 {
			out = append(out, p)
		}
		return nil
	})
	return out
}
