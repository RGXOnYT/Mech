package mech

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Real gopls over stdio: definition jumps to the declaration line and
// diagnostics surface a type error. Skips cleanly without gopls.
func TestLSPGoplsDefinitionAndDiagnostics(t *testing.T) {
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("gopls not installed")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module lspx\n\ngo 1.22\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	main := "package main\n\nfunc Target() int { return 42 }\n\nfunc main() { _ = Target() }\n"
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(main), 0o600); err != nil {
		t.Fatal(err)
	}
	ws, err := NewWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseLSP()

	// Line 5, Target() call starts at column 19 (1-based, as read_file prints).
	out, err := ws.LSPAction("definition", "main.go", 5, 19)
	if err != nil {
		t.Fatalf("definition: %v", err)
	}
	if !strings.Contains(out, "main.go:3") {
		t.Fatalf("definition = %q, want main.go:3 (the declaration)", out)
	}

	if err := os.WriteFile(filepath.Join(dir, "main.go"),
		[]byte("package main\n\nfunc Target() int { return undef }\n\nfunc main() { _ = Target() }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err = ws.LSPAction("diagnostics", "main.go", 1, 1)
	if err != nil {
		t.Fatalf("diagnostics: %v", err)
	}
	if !strings.Contains(out, "undefined") {
		t.Fatalf("diagnostics = %q, want the undefined error", out)
	}
}
