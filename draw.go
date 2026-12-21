package mech

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// The draw tool renders pixel art, vector scenes and ASCII art into the
// workspace. It exists because "draw me a logo / sprite / diagram" is a
// normal thing to ask an agent, and a coding agent with no way to make a
// picture ends up writing a shell script to do it badly.
//
// Four modes share one vocabulary:
//
//	pixel  a character grid + palette (or pixel rects) rasterized to PNG
//	svg    shapes written as an SVG document
//	png    the same shapes rasterized to PNG with the stdlib
//	ascii  a character grid or plain text written as a .txt file
//
// Nothing here touches the filesystem outside the workspace: every output
// goes through Workspace.Resolve.

// DrawOptions is the parsed argument set for the draw tool.
type DrawOptions struct {
	Mode       string
	Path       string
	Width      int
	Height     int
	Scale      int
	Background string
	Palette    string
	Grid       string
	Pixels     string
	Shapes     string
	Text       string
	Preview    bool
}

// drawRGB is an 8-bit colour with straight alpha.
type drawRGB struct {
	r, g, b, a uint8
}

func (c drawRGB) nrgba() color.NRGBA { return color.NRGBA{R: c.r, G: c.g, B: c.b, A: c.a} }

// drawDefaultPalette is the built-in single-character palette for pixel grids.
// Upper case is the bright tone, lower case the darker one.
var drawDefaultPalette = map[rune]drawRGB{
	' ': {0, 0, 0, 0},
	'.': {0, 0, 0, 0},
	'#': {17, 19, 24, 255},
	'W': {245, 247, 250, 255},
	'w': {176, 184, 196, 255},
	'R': {232, 62, 62, 255},
	'r': {140, 30, 38, 255},
	'O': {244, 138, 42, 255},
	'o': {160, 80, 20, 255},
	'Y': {248, 214, 72, 255},
	'y': {176, 140, 28, 255},
	'G': {62, 200, 92, 255},
	'g': {30, 118, 56, 255},
	'B': {62, 124, 240, 255},
	'b': {28, 64, 148, 255},
	'P': {160, 92, 236, 255},
	'p': {88, 42, 140, 255},
	'C': {56, 208, 220, 255},
	'c': {24, 112, 128, 255},
	'M': {236, 72, 168, 255},
	'm': {136, 32, 92, 255},
	'S': {148, 158, 172, 255},
	's': {84, 92, 106, 255},
	'N': {118, 82, 52, 255}, // brown
	'n': {72, 48, 30, 255},
	'K': {0, 0, 0, 255},
	'k': {0, 0, 0, 255},
}

// drawNamedColours covers the usual CSS names so both shapes and palettes
// can say "red" instead of a hex code.
var drawNamedColours = map[string]drawRGB{
	"black":       {0, 0, 0, 255},
	"white":       {255, 255, 255, 255},
	"red":         {255, 0, 0, 255},
	"green":       {0, 160, 64, 255},
	"blue":        {0, 96, 255, 255},
	"yellow":      {255, 224, 0, 255},
	"orange":      {255, 140, 0, 255},
	"purple":      {150, 70, 230, 255},
	"pink":        {255, 120, 180, 255},
	"cyan":        {0, 210, 230, 255},
	"magenta":     {230, 60, 200, 255},
	"gray":        {128, 128, 128, 255},
	"grey":        {128, 128, 128, 255},
	"darkgray":    {64, 64, 64, 255},
	"darkgrey":    {64, 64, 64, 255},
	"lightgray":   {200, 200, 200, 255},
	"lightgrey":   {200, 200, 200, 255},
	"brown":       {120, 78, 46, 255},
	"transparent": {0, 0, 0, 0},
	"none":        {0, 0, 0, 0},
}

// parseDrawColour parses #rgb, #rrggbb, #rrggbbaa, named colours and "".
func parseDrawColour(s string) (drawRGB, error) {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" {
		return drawRGB{0, 0, 0, 0}, nil
	}
	if c, ok := drawNamedColours[s]; ok {
		return c, nil
	}
	if strings.HasPrefix(s, "#") {
		h := s[1:]
		switch len(h) {
		case 3, 4:
			expand := make([]byte, 0, 8)
			for i := 0; i < len(h); i++ {
				expand = append(expand, h[i], h[i])
			}
			h = string(expand)
		case 6, 8:
		default:
			return drawRGB{}, fmt.Errorf("bad colour %q (use #rgb, #rrggbb or a name)", s)
		}
		v, err := strconv.ParseUint(h, 16, 32)
		if err != nil {
			return drawRGB{}, fmt.Errorf("bad colour %q", s)
		}
		switch len(h) {
		case 6:
			return drawRGB{uint8(v >> 16), uint8(v >> 8), uint8(v), 255}, nil
		case 8:
			return drawRGB{uint8(v >> 24), uint8(v >> 16), uint8(v >> 8), uint8(v)}, nil
		}
	}
	return drawRGB{}, fmt.Errorf("unknown colour %q (use #rrggbb or a CSS colour name)", s)
}

// ---------------------------------------------------------------------------
// Grid and palette parsing
// ---------------------------------------------------------------------------

// parseGridRows accepts a JSON array of strings or a newline-separated block.
func parseGridRows(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if strings.HasPrefix(raw, "[") {
		var rows []string
		if json.Unmarshal([]byte(raw), &rows) == nil {
			for i := range rows {
				rows[i] = strings.TrimRight(rows[i], "\r")
			}
			return rows
		}
	}
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	rows := strings.Split(raw, "\n")
	// A trailing newline in a literal block is not an extra blank row.
	for len(rows) > 0 && strings.TrimSpace(rows[len(rows)-1]) == "" && len(rows) > 1 {
		rows = rows[:len(rows)-1]
	}
	return rows
}

// parsePalette overlays a JSON object ({"#":"#ff0000"}) or a JSON array of
// hex colours (mapped onto the default palette characters in order) onto the
// built-in palette.
func parsePalette(raw string) (map[rune]drawRGB, error) {
	pal := make(map[rune]drawRGB, len(drawDefaultPalette))
	for k, v := range drawDefaultPalette {
		pal[k] = v
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return pal, nil
	}
	if strings.HasPrefix(raw, "{") {
		var obj map[string]string
		if err := json.Unmarshal([]byte(raw), &obj); err != nil {
			return nil, fmt.Errorf("palette must be a JSON object of char -> colour: %v", err)
		}
		for k, v := range obj {
			rs := []rune(k)
			if len(rs) != 1 {
				return nil, fmt.Errorf("palette key %q must be one character", k)
			}
			c, err := parseDrawColour(v)
			if err != nil {
				return nil, err
			}
			pal[rs[0]] = c
		}
		return pal, nil
	}
	if strings.HasPrefix(raw, "[") {
		var arr []string
		if err := json.Unmarshal([]byte(raw), &arr); err != nil {
			return nil, fmt.Errorf("palette array must hold colour strings: %v", err)
		}
		order := []rune("#WwRrOoYyGgBbPpCcMmSsNnKk")
		for i, v := range arr {
			c, err := parseDrawColour(v)
			if err != nil {
				return nil, err
			}
			if i < len(order) {
				pal[order[i]] = c
			}
		}
		return pal, nil
	}
	// Comma-separated colours, same mapping as the array form.
	parts := strings.Split(raw, ",")
	order := []rune("#WwRrOoYyGgBbPpCcMmSsNnKk")
	for i, v := range parts {
		c, err := parseDrawColour(v)
		if err != nil {
			return nil, err
		}
		if i < len(order) {
			pal[order[i]] = c
		}
	}
	return pal, nil
}

// ---------------------------------------------------------------------------
// Shapes
// ---------------------------------------------------------------------------

type drawShape struct {
	Type        string          `json:"type"`
	X           float64         `json:"x"`
	Y           float64         `json:"y"`
	W           float64         `json:"w"`
	H           float64         `json:"h"`
	Width       float64         `json:"width"`
	Height      float64         `json:"height"`
	CX          float64         `json:"cx"`
	CY          float64         `json:"cy"`
	R           float64         `json:"r"`
	RX          float64         `json:"rx"`
	RY          float64         `json:"ry"`
	X1          float64         `json:"x1"`
	Y1          float64         `json:"y1"`
	X2          float64         `json:"x2"`
	Y2          float64         `json:"y2"`
	Fill        string          `json:"fill"`
	Stroke      string          `json:"stroke"`
	StrokeWidth float64         `json:"strokeWidth"`
	Opacity     float64         `json:"opacity"`
	Points      json.RawMessage `json:"points"`
	D           string          `json:"d"`
	Text        string          `json:"text"`
	Size        float64         `json:"size"`
	Font        string          `json:"font"`
}

func parseShapes(raw string) ([]drawShape, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var out []drawShape
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("shapes must be a JSON array of shape objects: %v", err)
	}
	for i := range out {
		out[i].Type = strings.ToLower(strings.TrimSpace(out[i].Type))
		if out[i].Width > 0 && out[i].W == 0 {
			out[i].W = out[i].Width
		}
		if out[i].Height > 0 && out[i].H == 0 {
			out[i].H = out[i].Height
		}
	}
	return out, nil
}

// shapePoints accepts [[x,y],...] or ["x,y",...] or [{x,y},...].
func shapePoints(raw json.RawMessage) [][2]float64 {
	if len(raw) == 0 {
		return nil
	}
	var pairs [][]float64
	if json.Unmarshal(raw, &pairs) == nil {
		out := make([][2]float64, 0, len(pairs))
		for _, p := range pairs {
			if len(p) >= 2 {
				out = append(out, [2]float64{p[0], p[1]})
			}
		}
		return out
	}
	var strs []string
	if json.Unmarshal(raw, &strs) == nil {
		out := make([][2]float64, 0, len(strs))
		for _, s := range strs {
			bits := strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' })
			if len(bits) >= 2 {
				x, _ := strconv.ParseFloat(bits[0], 64)
				y, _ := strconv.ParseFloat(bits[1], 64)
				out = append(out, [2]float64{x, y})
			}
		}
		return out
	}
	var objs []struct {
		X float64 `json:"x"`
		Y float64 `json:"y"`
	}
	if json.Unmarshal(raw, &objs) == nil {
		out := make([][2]float64, 0, len(objs))
		for _, o := range objs {
			out = append(out, [2]float64{o.X, o.Y})
		}
		return out
	}
	return nil
}

// ---------------------------------------------------------------------------
// Raster canvas
// ---------------------------------------------------------------------------

type drawCanvas struct {
	w, h int
	img  *image.NRGBA
}

func newDrawCanvas(w, h int, bg drawRGB) *drawCanvas {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	if bg.a > 0 {
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				img.SetNRGBA(x, y, bg.nrgba())
			}
		}
	}
	return &drawCanvas{w: w, h: h, img: img}
}

// blend puts src over dst (straight alpha).
func (c *drawCanvas) blend(x, y int, src drawRGB) {
	if src.a == 0 || x < 0 || y < 0 || x >= c.w || y >= c.h {
		return
	}
	if src.a == 255 {
		c.img.SetNRGBA(x, y, src.nrgba())
		return
	}
	d := c.img.NRGBAAt(x, y)
	sa := float64(src.a) / 255
	da := float64(d.A) / 255
	outA := sa + da*(1-sa)
	if outA <= 0 {
		c.img.SetNRGBA(x, y, color.NRGBA{})
		return
	}
	ch := func(s, dd uint8) uint8 {
		v := (float64(s)*sa + float64(dd)*da*(1-sa)) / outA
		return uint8(math.Round(math.Max(0, math.Min(255, v))))
	}
	c.img.SetNRGBA(x, y, color.NRGBA{R: ch(src.r, d.R), G: ch(src.g, d.G), B: ch(src.b, d.B), A: uint8(math.Round(outA * 255))})
}

func (c *drawCanvas) fillRect(x, y, w, h float64, col drawRGB) {
	x0, y0 := int(math.Floor(x)), int(math.Floor(y))
	x1, y1 := int(math.Ceil(x+w)), int(math.Ceil(y+h))
	for py := y0; py < y1; py++ {
		for px := x0; px < x1; px++ {
			c.blend(px, py, col)
		}
	}
}

func (c *drawCanvas) fillEllipse(cx, cy, rx, ry float64, col drawRGB) {
	if rx <= 0 || ry <= 0 {
		return
	}
	x0, x1 := int(math.Floor(cx-rx)), int(math.Ceil(cx+rx))
	y0, y1 := int(math.Floor(cy-ry)), int(math.Ceil(cy+ry))
	for py := y0; py <= y1; py++ {
		for px := x0; px <= x1; px++ {
			dx := (float64(px) + 0.5 - cx) / rx
			dy := (float64(py) + 0.5 - cy) / ry
			if dx*dx+dy*dy <= 1 {
				c.blend(px, py, col)
			}
		}
	}
}

func (c *drawCanvas) drawLine(x1, y1, x2, y2 float64, col drawRGB, width float64) {
	if width <= 0 {
		width = 1
	}
	dist := math.Hypot(x2-x1, y2-y1)
	steps := int(math.Ceil(dist * 2))
	if steps < 1 {
		steps = 1
	}
	rad := width / 2
	if width <= 1.5 {
		for i := 0; i <= steps; i++ {
			t := float64(i) / float64(steps)
			c.blend(int(math.Round(x1+(x2-x1)*t)), int(math.Round(y1+(y2-y1)*t)), col)
		}
		return
	}
	for i := 0; i <= steps; i++ {
		t := float64(i) / float64(steps)
		c.fillEllipse(x1+(x2-x1)*t, y1+(y2-y1)*t, rad, rad, col)
	}
}

func (c *drawCanvas) fillPolygon(pts [][2]float64, col drawRGB) {
	if len(pts) < 3 {
		return
	}
	minY, maxY := pts[0][1], pts[0][1]
	for _, p := range pts {
		if p[1] < minY {
			minY = p[1]
		}
		if p[1] > maxY {
			maxY = p[1]
		}
	}
	y0, y1 := int(math.Floor(minY)), int(math.Ceil(maxY))
	for py := y0; py <= y1; py++ {
		scan := float64(py) + 0.5
		var xs []float64
		for i := 0; i < len(pts); i++ {
			a, b := pts[i], pts[(i+1)%len(pts)]
			if (a[1] <= scan && b[1] > scan) || (b[1] <= scan && a[1] > scan) {
				t := (scan - a[1]) / (b[1] - a[1])
				xs = append(xs, a[0]+t*(b[0]-a[0]))
			}
		}
		for i := 0; i+1 < len(xs); i += 2 {
			x0, x1 := xs[i], xs[i+1]
			if x0 > x1 {
				x0, x1 = x1, x0
			}
			for px := int(math.Ceil(x0 - 0.5)); px < int(math.Ceil(x1-0.5)); px++ {
				c.blend(px, py, col)
			}
		}
	}
}

// drawShapeRaster renders one shape onto a raster canvas. Path and text
// shapes are vector-only and return false.
func (c *drawCanvas) drawShape(s drawShape) (bool, error) {
	fill, err := parseDrawColour(s.Fill)
	if err != nil {
		return true, err
	}
	stroke, err := parseDrawColour(s.Stroke)
	if err != nil {
		return true, err
	}
	if s.Opacity > 0 && s.Opacity < 1 {
		fill.a = uint8(float64(fill.a) * s.Opacity)
		stroke.a = uint8(float64(stroke.a) * s.Opacity)
	}
	sw := s.StrokeWidth
	if sw <= 0 {
		sw = 1
	}
	hasFill := fill.a > 0
	hasStroke := stroke.a > 0
	switch s.Type {
	case "rect":
		if hasFill {
			c.fillRect(s.X, s.Y, s.W, s.H, fill)
		}
		if hasStroke {
			c.drawLine(s.X, s.Y, s.X+s.W, s.Y, stroke, sw)
			c.drawLine(s.X+s.W, s.Y, s.X+s.W, s.Y+s.H, stroke, sw)
			c.drawLine(s.X+s.W, s.Y+s.H, s.X, s.Y+s.H, stroke, sw)
			c.drawLine(s.X, s.Y+s.H, s.X, s.Y, stroke, sw)
		}
	case "circle":
		if hasFill {
			c.fillEllipse(s.CX, s.CY, s.R, s.R, fill)
		}
		if hasStroke {
			c.strokeEllipse(s.CX, s.CY, s.R, s.R, stroke, sw)
		}
	case "ellipse":
		rx, ry := s.RX, s.RY
		if rx == 0 {
			rx = s.R
		}
		if ry == 0 {
			ry = s.R
		}
		if hasFill {
			c.fillEllipse(s.CX, s.CY, rx, ry, fill)
		}
		if hasStroke {
			c.strokeEllipse(s.CX, s.CY, rx, ry, stroke, sw)
		}
	case "line":
		if hasStroke {
			c.drawLine(s.X1, s.Y1, s.X2, s.Y2, stroke, sw)
		}
	case "polyline", "polygon":
		pts := shapePoints(s.Points)
		if s.Type == "polygon" && hasFill && len(pts) >= 3 {
			c.fillPolygon(pts, fill)
		}
		if hasStroke {
			for i := 0; i+1 < len(pts); i++ {
				c.drawLine(pts[i][0], pts[i][1], pts[i+1][0], pts[i+1][1], stroke, sw)
			}
			if s.Type == "polygon" && len(pts) > 2 {
				c.drawLine(pts[len(pts)-1][0], pts[len(pts)-1][1], pts[0][0], pts[0][1], stroke, sw)
			}
		}
	case "path", "text":
		return false, nil
	default:
		return true, fmt.Errorf("unknown shape type %q", s.Type)
	}
	return true, nil
}

func (c *drawCanvas) strokeEllipse(cx, cy, rx, ry float64, col drawRGB, width float64) {
	steps := int(math.Ceil(math.Max(rx, ry) * 8))
	if steps < 24 {
		steps = 24
	}
	prevX, prevY := cx+rx, cy
	for i := 1; i <= steps; i++ {
		a := 2 * math.Pi * float64(i) / float64(steps)
		x, y := cx+rx*math.Cos(a), cy+ry*math.Sin(a)
		c.drawLine(prevX, prevY, x, y, col, width)
		prevX, prevY = x, y
	}
}

// ---------------------------------------------------------------------------
// Pixels (rect list)
// ---------------------------------------------------------------------------

type drawPixel struct {
	X, Y, W, H float64
	Col        drawRGB
}

func parsePixels(raw string) ([]drawPixel, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var arr []json.RawMessage
	if err := json.Unmarshal([]byte(raw), &arr); err != nil {
		return nil, fmt.Errorf("pixels must be a JSON array: %v", err)
	}
	out := make([]drawPixel, 0, len(arr))
	for _, item := range arr {
		// [x, y, "colour"] or [x, y, w, h, "colour"]
		var tup []any
		if json.Unmarshal(item, &tup) == nil && len(tup) >= 3 {
			num := func(v any) float64 { f, _ := v.(float64); return f }
			colStr, _ := tup[len(tup)-1].(string)
			col, err := parseDrawColour(colStr)
			if err != nil {
				return nil, err
			}
			p := drawPixel{Col: col}
			if len(tup) >= 5 {
				p.X, p.Y, p.W, p.H = num(tup[0]), num(tup[1]), num(tup[2]), num(tup[3])
			} else {
				p.X, p.Y, p.W, p.H = num(tup[0]), num(tup[1]), 1, 1
			}
			out = append(out, p)
			continue
		}
		var obj struct {
			X     float64 `json:"x"`
			Y     float64 `json:"y"`
			W     float64 `json:"w"`
			H     float64 `json:"h"`
			Color string  `json:"color"`
			Fill  string  `json:"fill"`
		}
		if err := json.Unmarshal(item, &obj); err != nil {
			return nil, fmt.Errorf("bad pixel entry: %v", err)
		}
		cs := obj.Color
		if cs == "" {
			cs = obj.Fill
		}
		col, err := parseDrawColour(cs)
		if err != nil {
			return nil, err
		}
		if obj.W <= 0 {
			obj.W = 1
		}
		if obj.H <= 0 {
			obj.H = 1
		}
		out = append(out, drawPixel{X: obj.X, Y: obj.Y, W: obj.W, H: obj.H, Col: col})
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// SVG rendering
// ---------------------------------------------------------------------------

func svgEsc(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")
	return r.Replace(s)
}

func svgNum(v float64) string {
	if v == math.Trunc(v) {
		return strconv.FormatInt(int64(v), 10)
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func svgPaint(attrs []string, fill, stroke string, strokeWidth, opacity float64) []string {
	if fill != "" {
		attrs = append(attrs, `fill="`+svgEsc(fill)+`"`)
	}
	if stroke != "" {
		attrs = append(attrs, `stroke="`+svgEsc(stroke)+`"`)
		if strokeWidth > 0 {
			attrs = append(attrs, `stroke-width="`+svgNum(strokeWidth)+`"`)
		}
	}
	if opacity > 0 && opacity < 1 {
		attrs = append(attrs, `opacity="`+svgNum(opacity)+`"`)
	}
	return attrs
}

func renderSVG(w, h int, bg string, shapes []drawShape, grid []string, pal map[rune]drawRGB, pixels []drawPixel, scale int) (string, int, error) {
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d">`+"\n", w, h, w, h)
	if bg != "" && strings.ToLower(bg) != "transparent" && strings.ToLower(bg) != "none" {
		if _, err := parseDrawColour(bg); err != nil {
			return "", 0, err
		}
		fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="%s"/>`+"\n", w, h, svgEsc(bg))
	}
	count := 0
	for y, row := range grid {
		for x, ch := range []rune(row) {
			col, ok := pal[ch]
			if !ok {
				return "", 0, fmt.Errorf("grid character %q is not in the palette", string(ch))
			}
			if col.a == 0 {
				continue
			}
			fmt.Fprintf(&b, `<rect x="%d" y="%d" width="%d" height="%d" fill="#%02x%02x%02x"%s/>`+"\n",
				x*scale, y*scale, scale, scale, col.r, col.g, col.b, svgAlpha(col.a))
			count++
		}
	}
	for _, p := range pixels {
		if p.Col.a == 0 {
			continue
		}
		fmt.Fprintf(&b, `<rect x="%s" y="%s" width="%s" height="%s" fill="#%02x%02x%02x"%s/>`+"\n",
			svgNum(p.X*float64(scale)), svgNum(p.Y*float64(scale)),
			svgNum(p.W*float64(scale)), svgNum(p.H*float64(scale)),
			p.Col.r, p.Col.g, p.Col.b, svgAlpha(p.Col.a))
		count++
	}
	for _, s := range shapes {
		attrs := []string{}
		switch s.Type {
		case "rect":
			attrs = append(attrs, `x="`+svgNum(s.X)+`"`, `y="`+svgNum(s.Y)+`"`, `width="`+svgNum(s.W)+`"`, `height="`+svgNum(s.H)+`"`)
			if s.RX > 0 || s.RY > 0 {
				attrs = append(attrs, `rx="`+svgNum(s.RX)+`"`, `ry="`+svgNum(s.RY)+`"`)
			}
			attrs = svgPaint(attrs, s.Fill, s.Stroke, s.StrokeWidth, s.Opacity)
			fmt.Fprintf(&b, `<rect %s/>`+"\n", strings.Join(attrs, " "))
		case "circle":
			attrs = append(attrs, `cx="`+svgNum(s.CX)+`"`, `cy="`+svgNum(s.CY)+`"`, `r="`+svgNum(s.R)+`"`)
			attrs = svgPaint(attrs, s.Fill, s.Stroke, s.StrokeWidth, s.Opacity)
			fmt.Fprintf(&b, `<circle %s/>`+"\n", strings.Join(attrs, " "))
		case "ellipse":
			attrs = append(attrs, `cx="`+svgNum(s.CX)+`"`, `cy="`+svgNum(s.CY)+`"`, `rx="`+svgNum(s.RX)+`"`, `ry="`+svgNum(s.RY)+`"`)
			attrs = svgPaint(attrs, s.Fill, s.Stroke, s.StrokeWidth, s.Opacity)
			fmt.Fprintf(&b, `<ellipse %s/>`+"\n", strings.Join(attrs, " "))
		case "line":
			attrs = append(attrs, `x1="`+svgNum(s.X1)+`"`, `y1="`+svgNum(s.Y1)+`"`, `x2="`+svgNum(s.X2)+`"`, `y2="`+svgNum(s.Y2)+`"`)
			attrs = svgPaint(attrs, "", s.Stroke, s.StrokeWidth, s.Opacity)
			if s.Stroke == "" {
				attrs = append(attrs, `stroke="currentColor"`)
			}
			fmt.Fprintf(&b, `<line %s/>`+"\n", strings.Join(attrs, " "))
		case "polyline", "polygon":
			pts := shapePoints(s.Points)
			var parts []string
			for _, p := range pts {
				parts = append(parts, svgNum(p[0])+","+svgNum(p[1]))
			}
			attrs = append(attrs, `points="`+strings.Join(parts, " ")+`"`)
			attrs = svgPaint(attrs, s.Fill, s.Stroke, s.StrokeWidth, s.Opacity)
			fmt.Fprintf(&b, `<%s %s/>`+"\n", s.Type, strings.Join(attrs, " "))
		case "path":
			if strings.TrimSpace(s.D) == "" {
				return "", 0, fmt.Errorf("path shape needs a d attribute")
			}
			attrs = append(attrs, `d="`+svgEsc(s.D)+`"`)
			attrs = svgPaint(attrs, s.Fill, s.Stroke, s.StrokeWidth, s.Opacity)
			fmt.Fprintf(&b, `<path %s/>`+"\n", strings.Join(attrs, " "))
		case "text":
			size := s.Size
			if size <= 0 {
				size = 16
			}
			font := s.Font
			if font == "" {
				font = "monospace"
			}
			attrs = append(attrs, `x="`+svgNum(s.X)+`"`, `y="`+svgNum(s.Y)+`"`, `font-size="`+svgNum(size)+`"`,
				`font-family="`+svgEsc(font)+`"`)
			fill := s.Fill
			if fill == "" {
				fill = "#111111"
			}
			attrs = svgPaint(attrs, fill, s.Stroke, s.StrokeWidth, s.Opacity)
			fmt.Fprintf(&b, `<text %s>%s</text>`+"\n", strings.Join(attrs, " "), svgEsc(s.Text))
		default:
			return "", 0, fmt.Errorf("unknown shape type %q", s.Type)
		}
		count++
	}
	b.WriteString("</svg>\n")
	return b.String(), count, nil
}

func svgAlpha(a uint8) string {
	if a == 255 {
		return ""
	}
	return fmt.Sprintf(` fill-opacity="%s"`, svgNum(float64(a)/255))
}

// ---------------------------------------------------------------------------
// The Workspace entry point
// ---------------------------------------------------------------------------

// WriteBytes writes binary data into the workspace, creating parent folders.
func (w *Workspace) WriteBytes(rel string, data []byte) (string, error) {
	full, err := w.Resolve(rel)
	if err != nil {
		return "", err
	}
	if len(data) > MaxFileBytes*4 {
		return "", fmt.Errorf("%w: %d bytes is too large", ErrTooLarge, len(data))
	}
	if fi, err := os.Stat(full); err == nil && fi.IsDir() {
		return "", fmt.Errorf("%w: %s", ErrIsDir, rel)
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(full, data, 0o644); err != nil {
		return "", err
	}
	return w.rel(full), nil
}

// Draw renders a picture described by opts and saves it in the workspace.
// It returns the detail text for the transcript and a one-line summary.
func (w *Workspace) Draw(opts DrawOptions) (detail, summary string, err error) {
	mode := strings.ToLower(strings.TrimSpace(opts.Mode))
	if mode == "" {
		switch {
		case strings.TrimSpace(opts.Shapes) != "":
			mode = "svg"
		case strings.TrimSpace(opts.Grid) != "" || strings.TrimSpace(opts.Pixels) != "":
			mode = "pixel"
		case strings.TrimSpace(opts.Text) != "":
			mode = "ascii"
		default:
			mode = "pixel"
		}
	}
	if opts.Scale <= 0 {
		if mode == "pixel" {
			opts.Scale = 8
		} else {
			opts.Scale = 1
		}
	}
	if opts.Scale > 64 {
		opts.Scale = 64
	}
	grid := parseGridRows(opts.Grid)
	for i, row := range grid {
		if len([]rune(row)) > 512 {
			return "", "", fmt.Errorf("grid row %d is wider than 512 cells", i+1)
		}
	}
	if len(grid) > 512 {
		return "", "", fmt.Errorf("grid has more than 512 rows")
	}
	pal, err := parsePalette(opts.Palette)
	if err != nil {
		return "", "", err
	}
	shapes, err := parseShapes(opts.Shapes)
	if err != nil {
		return "", "", err
	}
	pixels, err := parsePixels(opts.Pixels)
	if err != nil {
		return "", "", err
	}

	// Grid dimensions when no explicit canvas size was given.
	gridW, gridH := 0, 0
	for _, row := range grid {
		if n := len([]rune(row)); n > gridW {
			gridW = n
		}
	}
	gridH = len(grid)

	switch mode {
	case "ascii":
		text := opts.Text
		if len(grid) > 0 && text == "" {
			text = strings.Join(grid, "\n")
		}
		if text == "" {
			return "", "", fmt.Errorf("ascii mode needs text or a grid")
		}
		path := opts.Path
		if path == "" {
			path = "drawing.txt"
		}
		written, err := w.WriteFile(path, text+"\n")
		if err != nil {
			return "", "", err
		}
		lines := len(strings.Split(strings.TrimRight(text, "\n"), "\n"))
		return written + "\n" + text, fmt.Sprintf("drew ASCII art (%d lines) → %s", lines, path), nil

	case "svg":
		width, height := opts.Width, opts.Height
		if width <= 0 {
			if gridW > 0 {
				width = gridW * opts.Scale
			} else {
				width = 640
			}
		}
		if height <= 0 {
			if gridH > 0 {
				height = gridH * opts.Scale
			} else {
				height = 480
			}
		}
		if width > 4096 || height > 4096 {
			return "", "", fmt.Errorf("canvas %dx%d is larger than 4096x4096", width, height)
		}
		doc, count, err := renderSVG(width, height, opts.Background, shapes, grid, pal, pixels, opts.Scale)
		if err != nil {
			return "", "", err
		}
		path := opts.Path
		if path == "" {
			path = "drawing.svg"
		}
		written, err := w.WriteFile(path, doc)
		if err != nil {
			return "", "", err
		}
		detail = fmt.Sprintf("SVG %dx%d, %d element(s), %d bytes\n%s", width, height, count, len(doc), written)
		return detail, fmt.Sprintf("drew SVG (%d elements, %dx%d) → %s", count, width, height, path), nil

	case "png", "pixel":
		width, height := opts.Width, opts.Height
		if mode == "pixel" {
			if gridW > 0 {
				if width <= 0 {
					width = gridW * opts.Scale
				}
				if height <= 0 {
					height = gridH * opts.Scale
				}
			}
			// Pixels are given in grid cells, so the canvas grows to fit them.
			for _, p := range pixels {
				if need := int((p.X + p.W) * float64(opts.Scale)); need > width {
					width = need
				}
				if need := int((p.Y + p.H) * float64(opts.Scale)); need > height {
					height = need
				}
			}
			if width <= 0 {
				width = 64
			}
			if height <= 0 {
				height = 64
			}
		} else {
			if width <= 0 {
				width = 640
			}
			if height <= 0 {
				height = 480
			}
		}
		if width <= 0 || height <= 0 || width > 4096 || height > 4096 {
			return "", "", fmt.Errorf("canvas %dx%d must be between 1x1 and 4096x4096", width, height)
		}
		bg, err := parseDrawColour(opts.Background)
		if err != nil {
			return "", "", err
		}
		c := newDrawCanvas(width, height, bg)
		cell := opts.Scale
		for y, row := range grid {
			for x, ch := range []rune(row) {
				col, ok := pal[ch]
				if !ok {
					return "", "", fmt.Errorf("grid character %q (row %d, col %d) is not in the palette", string(ch), y+1, x+1)
				}
				if col.a == 0 {
					continue
				}
				c.fillRect(float64(x*cell), float64(y*cell), float64(cell), float64(cell), col)
			}
		}
		for _, p := range pixels {
			c.fillRect(p.X*float64(cell), p.Y*float64(cell), p.W*float64(cell), p.H*float64(cell), p.Col)
		}
		skipped := 0
		for _, s := range shapes {
			ok, err := c.drawShape(s)
			if err != nil {
				return "", "", err
			}
			if !ok {
				skipped++
			}
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, c.img); err != nil {
			return "", "", err
		}
		path := opts.Path
		if path == "" {
			if mode == "pixel" {
				path = "drawing.png"
			} else {
				path = "drawing.png"
			}
		}
		written, err := w.WriteBytes(path, buf.Bytes())
		if err != nil {
			return "", "", err
		}
		var b strings.Builder
		if mode == "pixel" && (gridW > 0 || len(pixels) > 0) {
			fmt.Fprintf(&b, "Pixel art %dx%d cells at %dx → %dx%d PNG (%d bytes)\n",
				gridW, gridH, opts.Scale, width, height, buf.Len())
		} else {
			fmt.Fprintf(&b, "PNG %dx%d (%d bytes)\n", width, height, buf.Len())
		}
		b.WriteString(written)
		if skipped > 0 {
			fmt.Fprintf(&b, "\n(%d vector-only shape(s) skipped in PNG mode; use svg mode for paths and text)", skipped)
		}
		if opts.Preview && len(grid) > 0 {
			b.WriteString("\nPreview:\n")
			b.WriteString(previewGrid(grid, 64, 40))
		}
		kind := "PNG"
		if mode == "pixel" {
			kind = "pixel art"
		}
		return b.String(), fmt.Sprintf("drew %s %dx%d → %s", kind, width, height, path), nil

	default:
		return "", "", fmt.Errorf("unknown draw mode %q (use pixel, svg, png or ascii)", mode)
	}
}

// previewGrid clips a grid for the transcript so a large sprite does not
// flood the conversation.
func previewGrid(grid []string, maxCols, maxRows int) string {
	rows := grid
	clippedRows := false
	if len(rows) > maxRows {
		rows = rows[:maxRows]
		clippedRows = true
	}
	var b strings.Builder
	for _, row := range rows {
		rs := []rune(row)
		if len(rs) > maxCols {
			rs = rs[:maxCols]
		}
		b.WriteString(string(rs))
		b.WriteByte('\n')
	}
	if clippedRows {
		fmt.Fprintf(&b, "… (%d more rows)\n", len(grid)-maxRows)
	}
	return strings.TrimRight(b.String(), "\n")
}
