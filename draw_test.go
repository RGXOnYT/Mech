package mech

import (
	"bytes"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDrawPixelArtWritesPNG(t *testing.T) {
	dir := t.TempDir()
	ws, err := NewWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	detail, summary, err := ws.Draw(DrawOptions{
		Mode:    "pixel",
		Path:    "art/sprite.png",
		Grid:    "RW\nGB",
		Scale:   4,
		Preview: true,
	})
	if err != nil {
		t.Fatalf("Draw: %v", err)
	}
	if !strings.Contains(summary, "pixel") && !strings.Contains(summary, "Pixel") {
		t.Errorf("summary = %q, want it to mention pixel art", summary)
	}
	if !strings.Contains(detail, "Preview:") || !strings.Contains(detail, "RW") {
		t.Errorf("detail = %q, want an ASCII preview", detail)
	}

	data, err := os.ReadFile(filepath.Join(dir, "art", "sprite.png"))
	if err != nil {
		t.Fatalf("output not written: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("output is not a PNG: %v", err)
	}
	if b := img.Bounds(); b.Dx() != 8 || b.Dy() != 8 {
		t.Fatalf("size = %dx%d, want 8x8 (2x2 cells at scale 4)", b.Dx(), b.Dy())
	}
	at := func(x, y int) color.NRGBA {
		return color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
	}
	want := map[[2]int]color.NRGBA{
		{0, 0}: {R: 232, G: 62, B: 62, A: 255},   // R
		{4, 0}: {R: 245, G: 247, B: 250, A: 255}, // W
		{0, 4}: {R: 62, G: 200, B: 92, A: 255},   // G
		{4, 4}: {R: 62, G: 124, B: 240, A: 255},  // B
	}
	for pos, w := range want {
		if got := at(pos[0], pos[1]); got != w {
			t.Errorf("pixel %v = %+v, want %+v", pos, got, w)
		}
	}
}

func TestDrawCustomPaletteAndPixels(t *testing.T) {
	dir := t.TempDir()
	ws, err := NewWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = ws.Draw(DrawOptions{
		Mode:    "pixel",
		Path:    "custom.png",
		Grid:    "X.",
		Scale:   2,
		Palette: `{"X":"#ff8800"}`,
		Preview: true,
	})
	if err != nil {
		t.Fatalf("Draw custom palette: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "custom.png"))
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 4 || b.Dy() != 2 {
		t.Fatalf("size = %dx%d, want 4x2", b.Dx(), b.Dy())
	}
	if got := color.NRGBAModel.Convert(img.At(0, 0)).(color.NRGBA); got != (color.NRGBA{R: 255, G: 136, B: 0, A: 255}) {
		t.Errorf("custom pixel = %+v, want #ff8800", got)
	}
	if got := color.NRGBAModel.Convert(img.At(3, 1)).(color.NRGBA); got.A != 0 {
		t.Errorf("transparent pixel = %+v, want alpha 0", got)
	}

	// A pixel rect list grows the canvas to fit and paints cells at the scale.
	_, _, err = ws.Draw(DrawOptions{
		Mode:   "pixel",
		Path:   "rects.png",
		Pixels: `[[0,0,2,1,"#0000ff"]]`,
		Scale:  3,
	})
	if err != nil {
		t.Fatalf("Draw pixels: %v", err)
	}
	data, err = os.ReadFile(filepath.Join(dir, "rects.png"))
	if err != nil {
		t.Fatal(err)
	}
	img, err = png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 6 || b.Dy() != 3 {
		t.Fatalf("pixel-rect canvas = %dx%d, want 6x3", b.Dx(), b.Dy())
	}
	if got := color.NRGBAModel.Convert(img.At(4, 1)).(color.NRGBA); got != (color.NRGBA{R: 0, G: 0, B: 255, A: 255}) {
		t.Errorf("pixel rect = %+v, want blue", got)
	}
}

func TestDrawSVGShapesAndEscaping(t *testing.T) {
	dir := t.TempDir()
	ws, err := NewWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	shapes := `[
		{"type":"rect","x":10,"y":10,"w":100,"h":50,"fill":"#ff8800","stroke":"black","strokeWidth":2,"rx":6},
		{"type":"circle","cx":200,"cy":120,"r":40,"fill":"#22d3ee"},
		{"type":"ellipse","cx":300,"cy":80,"rx":30,"ry":15,"fill":"green"},
		{"type":"line","x1":0,"y1":0,"x2":100,"y2":100,"stroke":"#fff"},
		{"type":"polygon","points":[[0,0],[40,0],[20,30]],"fill":"blue"},
		{"type":"path","d":"M0 0 L10 10","stroke":"red"},
		{"type":"text","x":12,"y":40,"text":"<Mech & Co>","size":18,"fill":"#111111"}
	]`
	// No mode: shapes imply SVG.
	_, summary, err := ws.Draw(DrawOptions{Path: "scene.svg", Shapes: shapes})
	if err != nil {
		t.Fatalf("Draw SVG: %v", err)
	}
	if !strings.Contains(summary, "SVG") {
		t.Errorf("summary = %q, want SVG", summary)
	}
	body, err := ws.ReadRaw("scene.svg")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`<svg xmlns="http://www.w3.org/2000/svg" width="640" height="480"`,
		`<rect x="10" y="10" width="100" height="50"`,
		`fill="#ff8800"`, `stroke="black"`, `stroke-width="2"`, `rx="6"`,
		`<circle cx="200" cy="120" r="40"`,
		`<ellipse cx="300" cy="80" rx="30" ry="15"`,
		`<line x1="0" y1="0" x2="100" y2="100"`,
		`<polygon points="0,0 40,0 20,30"`,
		`<path d="M0 0 L10 10"`,
		`&lt;Mech &amp; Co&gt;`,
		`</svg>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("SVG is missing %q:\n%s", want, body)
		}
	}
}

func TestDrawPNGShapesRasterize(t *testing.T) {
	dir := t.TempDir()
	ws, err := NewWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	shapes := `[
		{"type":"rect","x":0,"y":0,"w":32,"h":32,"fill":"red"},
		{"type":"circle","cx":48,"cy":48,"r":10,"fill":"#00ff00"},
		{"type":"text","x":5,"y":60,"text":"vector only"}
	]`
	detail, summary, err := ws.Draw(DrawOptions{Mode: "png", Path: "shapes.png", Width: 64, Height: 64, Shapes: shapes})
	if err != nil {
		t.Fatalf("Draw PNG: %v", err)
	}
	if !strings.Contains(summary, "PNG") {
		t.Errorf("summary = %q, want PNG", summary)
	}
	if !strings.Contains(detail, "vector-only") {
		t.Errorf("detail = %q, want it to say the text shape was skipped", detail)
	}
	data, err := os.ReadFile(filepath.Join(dir, "shapes.png"))
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 64 || b.Dy() != 64 {
		t.Fatalf("size = %dx%d, want 64x64", b.Dx(), b.Dy())
	}
	if got := color.NRGBAModel.Convert(img.At(10, 10)).(color.NRGBA); got != (color.NRGBA{R: 255, G: 0, B: 0, A: 255}) {
		t.Errorf("rect pixel = %+v, want red", got)
	}
	if got := color.NRGBAModel.Convert(img.At(48, 48)).(color.NRGBA); got != (color.NRGBA{R: 0, G: 255, B: 0, A: 255}) {
		t.Errorf("circle pixel = %+v, want green", got)
	}
	if got := color.NRGBAModel.Convert(img.At(60, 4)).(color.NRGBA); got.A != 0 {
		t.Errorf("background pixel = %+v, want transparent", got)
	}
}

func TestDrawASCII(t *testing.T) {
	ws := testWS(t)
	_, summary, err := ws.Draw(DrawOptions{Mode: "ascii", Path: "art.txt", Text: "MECH\n/\\/\\"})
	if err != nil {
		t.Fatalf("Draw ASCII: %v", err)
	}
	if !strings.Contains(summary, "ASCII") {
		t.Errorf("summary = %q, want ASCII", summary)
	}
	body, err := ws.ReadRaw("art.txt")
	if err != nil {
		t.Fatal(err)
	}
	if body != "MECH\n/\\/\\\n" {
		t.Errorf("ascii file = %q", body)
	}

	// A grid is valid ASCII input too.
	if _, _, err := ws.Draw(DrawOptions{Mode: "ascii", Path: "grid.txt", Grid: "MECH\nGO"}); err != nil {
		t.Fatalf("Draw ASCII grid: %v", err)
	}
	body, _ = ws.ReadRaw("grid.txt")
	if body != "MECH\nGO\n" {
		t.Errorf("ascii grid file = %q", body)
	}
}

func TestDrawRejectsBadInputAndEscapes(t *testing.T) {
	ws := testWS(t)
	cases := []struct {
		name string
		opts DrawOptions
	}{
		{"unknown grid char", DrawOptions{Mode: "pixel", Grid: "Z"}},
		{"palette key too long", DrawOptions{Mode: "pixel", Grid: "X", Palette: `{"XX":"#fff"}`}},
		{"bad palette colour", DrawOptions{Mode: "pixel", Grid: "X", Palette: `{"X":"nope"}`}},
		{"bad shapes json", DrawOptions{Mode: "svg", Shapes: `[`}},
		{"unknown shape type", DrawOptions{Mode: "png", Shapes: `[{"type":"blob"}]`}},
		{"path without d", DrawOptions{Mode: "svg", Shapes: `[{"type":"path"}]`}},
		{"ascii without input", DrawOptions{Mode: "ascii"}},
		{"canvas too large", DrawOptions{Mode: "png", Width: 5000, Height: 10}},
		{"bad background", DrawOptions{Mode: "pixel", Grid: "#", Background: "chartreuse"}},
		{"escape workspace", DrawOptions{Mode: "pixel", Path: "../outside.png", Grid: "#"}},
		{"absolute escape", DrawOptions{Mode: "ascii", Path: "/tmp/outside.txt", Text: "x"}},
		{"bad pixel colour", DrawOptions{Mode: "pixel", Pixels: `[[0,0,"notacolour"]]`}},
		{"bad pixels json", DrawOptions{Mode: "pixel", Pixels: `nope`}},
	}
	for _, c := range cases {
		if _, _, err := ws.Draw(c.opts); err == nil {
			t.Errorf("%s: Draw succeeded, want an error", c.name)
		}
	}
}

func TestDrawToolIsRegisteredGatedAndDescribed(t *testing.T) {
	found := false
	for _, name := range AllowedTools {
		if name == "draw" {
			found = true
		}
	}
	if !found {
		t.Fatal("draw is not in AllowedTools")
	}
	if !ToolAllowed("draw") {
		t.Fatal("ToolAllowed(draw) = false")
	}
	// Drawing writes a file, so the balanced policy must ask first.
	if !riskyTool("draw", nil) {
		t.Error("draw must be gated as a write")
	}
	if !ApprovalPolicyBalanced().Allows("read_file", nil) || ApprovalPolicyBalanced().Allows("draw", nil) {
		t.Error("balanced policy should allow reads and ask about draw")
	}

	desc := DescribeTool(ToolCall{Name: "draw", Arguments: map[string]any{"mode": "pixel", "path": "sprite.png"}})
	if !strings.Contains(desc, "draw pixel") || !strings.Contains(desc, "sprite.png") {
		t.Errorf("DescribeTool(draw) = %q", desc)
	}
	desc = DescribeTool(ToolCall{Name: "draw", Arguments: map[string]any{"mode": "svg"}})
	if !strings.Contains(desc, "drawing.svg") {
		t.Errorf("DescribeTool(draw svg default path) = %q", desc)
	}

	dir := t.TempDir()
	ws, err := NewWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := ExecuteTool(ws, ToolCall{Name: "draw", Arguments: map[string]any{
		"mode":  "pixel",
		"path":  "tool/sprite.png",
		"grid":  "RR\nRR",
		"scale": 2.0,
	}})
	if !out.Success {
		t.Fatalf("ExecuteTool(draw) failed: %+v", out)
	}
	if !strings.Contains(out.Summary, "tool/sprite.png") {
		t.Errorf("summary = %q, want the output path", out.Summary)
	}
	data, err := os.ReadFile(filepath.Join(dir, "tool", "sprite.png"))
	if err != nil {
		t.Fatalf("draw tool wrote no file: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 4 || b.Dy() != 4 {
		t.Fatalf("size = %dx%d, want 4x4", b.Dx(), b.Dy())
	}
}

func TestDrawApprovalPreview(t *testing.T) {
	ws := testWS(t)
	a := NewApp(NewFakeRuntime(), ws, "proj")
	s := a.Manager().ActiveSession()
	s.PendingApprovals = []PendingApproval{{
		CallID: "c1", Tool: "draw", Reason: "draw a sprite",
		Args: map[string]string{
			"mode": "pixel", "path": "sprite.png", "grid": "RR\nRR", "scale": "4",
		},
	}}
	snap := a.Snapshot()
	if snap.Pending == nil {
		t.Fatal("snapshot must carry the pending draw call")
	}
	if snap.Pending.Path != "sprite.png" {
		t.Errorf("pending path = %q, want sprite.png", snap.Pending.Path)
	}
	joined := strings.Join(snap.Pending.New, "\n")
	if !strings.Contains(joined, "draw (pixel)") || !strings.Contains(joined, "RR") {
		t.Errorf("draw preview = %q, want mode, path and grid preview", joined)
	}
}
