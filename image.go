package mech

import (
	"bytes"
	"image"
	"image/png"
)

// A full screen is a few megabytes of PNG, and a model pays for every byte.
// The judge only needs to see the layout, so the capture is shrunk to a width
// a vision model can take without complaint.

const judgeImageWidth = 1024

// shrinkPNG scales a PNG down so it is at most maxWidth wide, keeping the
// aspect ratio. A picture that is already small enough is left alone.
func shrinkPNG(data []byte, maxWidth int) ([]byte, error) {
	if maxWidth <= 0 {
		return data, nil
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return data, err
	}
	b := img.Bounds()
	if b.Dx() <= maxWidth {
		return data, nil
	}
	scale := float64(maxWidth) / float64(b.Dx())
	w, h := maxWidth, int(float64(b.Dy())*scale)
	if h < 1 {
		h = 1
	}
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		sy := b.Min.Y + y*int(1/scale)
		if sy > b.Max.Y {
			sy = b.Max.Y
		}
		for x := 0; x < w; x++ {
			sx := b.Min.X + x*int(1/scale)
			if sx > b.Max.X {
				sx = b.Max.X
			}
			out.Set(x, y, img.At(sx, sy))
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, out); err != nil {
		return data, err
	}
	return buf.Bytes(), nil
}
