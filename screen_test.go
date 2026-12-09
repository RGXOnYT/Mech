package mech

import (
	"bytes"
	"image/png"
	"strings"
	"testing"
)

// The screen capture is what lets a judge subagent see. It has to produce a
// real PNG, not an empty file.
func TestScreenCaptureProducesAPNG(t *testing.T) {
	data, err := CaptureScreen()
	if err != nil {
		t.Skipf("no screen to capture here: %v", err)
	}
	if len(data) < 1000 {
		t.Fatalf("the capture is %d bytes, which is too small to be a screen", len(data))
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("the capture is not a PNG: %v", err)
	}
	b := img.Bounds()
	if b.Dx() < 100 || b.Dy() < 100 {
		t.Errorf("the capture is %dx%d, which is not a screen", b.Dx(), b.Dy())
	}
}

// The screenshot tool saves the capture in the workspace.
func TestScreenshotTool(t *testing.T) {
	ws := testWS(t)
	out := ExecuteTool(ws, ToolCall{Name: "screenshot", Arguments: map[string]any{}})
	if !out.Success {
		t.Skipf("no screen to capture here: %s", out.Detail)
	}
	if !strings.Contains(out.Detail, ".png") {
		t.Errorf("the tool did not say where the capture went: %q", out.Detail)
	}
}
