//go:build windows

package mech

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Screenshot is the one computer action safe to exercise in a test: it
// proves capture + workspace write without moving the operator's mouse.
func TestComputerScreenshot(t *testing.T) {
	ws, err := NewWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	out, err := ws.ComputerAction("screenshot", 0, 0, 0, "", "", "shot.png")
	if err != nil {
		t.Skipf("screen capture unavailable here: %v", err)
	}
	fi, err := os.Stat(filepath.Join(ws.Root(), "shot.png"))
	if err != nil || fi.Size() == 0 {
		t.Fatalf("screenshot file = %v, %v (%s)", fi, err, out)
	}
	if _, err := ws.ComputerAction("dance", 0, 0, 0, "", "", ""); err == nil || !strings.Contains(err.Error(), "unknown computer action") {
		t.Fatalf("bad action err = %v", err)
	}
}
