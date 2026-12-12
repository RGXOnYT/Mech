package mech

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCustomCommandExpands(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".mech", "commands"), 0o755); err != nil {
		t.Fatal(err)
	}
	err := os.WriteFile(filepath.Join(dir, ".mech", "commands", "hello.md"),
		[]byte("---\ndescription: Greet someone warmly\n---\nSay hello to $ARGUMENTS warmly and ask about their day."), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := NewWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp(NewFakeRuntime(), ws, "proj")

	cmds := a.customCommands()
	if len(cmds) != 1 || cmds[0].Name != "hello" || cmds[0].Description != "Greet someone warmly" {
		t.Fatalf("custom commands = %+v", cmds)
	}

	a.RunSlash("/hello big world")
	s := a.Manager().ActiveSession()
	found := false
	for _, e := range s.Transcript {
		if e.Kind == EntryUser && strings.Contains(e.Text, "Say hello to big world warmly") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expanded prompt not in transcript: %+v", s.Transcript)
	}

	a.RunSlash("/nope")
	if !strings.Contains(a.status, "Unknown command") {
		t.Fatalf("status after unknown = %q, want Unknown command", a.status)
	}
}
