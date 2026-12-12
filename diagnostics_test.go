package mech

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiagnosticsGoVet(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module diagx\n\ngo 1.22\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bad.go"), []byte("package x\n\nfunc F() int { return undefinedThing }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ws, err := NewWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	out, err := ws.Diagnostics("")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "FAILED") || !strings.Contains(out, "undefinedThing") {
		t.Fatalf("diagnostics should name the failure:\n%s", out)
	}
	if err := os.WriteFile(filepath.Join(dir, "bad.go"), []byte("package x\n\nfunc F() int { return 1 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err = ws.Diagnostics("")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "(ok)") {
		t.Fatalf("clean tree should report ok:\n%s", out)
	}
}

func TestDiagnosticsNoEcosystem(t *testing.T) {
	ws, err := NewWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	out, err := ws.Diagnostics("")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "No diagnostics available") {
		t.Fatalf("out = %q", out)
	}
}
