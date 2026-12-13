package calib

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"time"

	"p1labelstudio/internal/p1"
	"p1labelstudio/internal/render"
)

// MethodOnly keeps of a tune what decides how the ramp is dithered (method and its options,
// dot cleanup) and drops the adjustments and the curve: the ramp measures the printer, so it
// is made of the plain grays.
func MethodOnly(t *render.ImageTune) *render.ImageTune {
	if t == nil {
		return &render.ImageTune{}
	}
	return &render.ImageTune{Method: t.Method, Level: t.Level, Serpentine: t.Serpentine, CellSize: t.CellSize,
		Angle: t.Angle, MinDot: t.MinDot, MaxBlack: t.MaxBlack}
}

func grayPNG(v int) (string, error) {
	img := image.NewGray(image.Rect(0, 0, 4, 4))
	for i := range img.Pix {
		img.Pix[i] = uint8(v)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

// RampElements returns the elements of the ramp label: 16 numbered gray patches (two
// columns of 8, patch 0 white .. 15 black), each dithered with the tune's method, and a line
// with the density, speed, method and date. Text stays crisp; only the patches are dithered.
func RampElements(s p1.Settings, tune *render.ImageTune, now time.Time) ([]render.Element, error) {
	tune = MethodOnly(tune)
	method := tune.Method
	if method == "" {
		method = render.DitherBayer
	}
	pct := func(v float64) render.Dim { return render.Dim{V: v, Pct: true} }
	var elems []render.Element
	const rows = Patches / 2
	rowH := 90.0 / rows // percent of the content height; the caption takes the rest
	for i := 0; i < Patches; i++ {
		col, row := i/rows, i%rows
		x := float64(col) * 52
		y := float64(row) * rowH
		data, err := grayPNG(PatchGray(i))
		if err != nil {
			return nil, err
		}
		elems = append(elems,
			render.Element{Type: render.ElImage, X: pct(x), Y: pct(y + 0.6), W: pct(33), H: pct(rowH - 1.2), Data: data, Fit: "cover",
				Dither: method, Tune: tune},
			render.Element{Type: render.ElRect, X: pct(x), Y: pct(y + 0.6), W: pct(33), H: pct(rowH - 1.2), Stroke: 1},
			render.Element{Type: render.ElText, X: pct(x + 35), Y: pct(y), W: pct(13), H: pct(rowH), Text: fmt.Sprint(i),
				Size: 30, Bold: true, VAlign: "middle", Shrink: true})
	}
	elems = append(elems, render.Element{Type: render.ElText, X: pct(0), Y: pct(91), W: pct(100), H: pct(9),
		Text: fmt.Sprintf("D%d S%d %s %s", s.Density, s.Speed, method, now.Format("2006-01-02")), Size: 24, Shrink: true, VAlign: "middle"})
	return elems, nil
}

// Ramp renders the ramp label for the label type in s.
func Ramp(s p1.Settings, tune *render.ImageTune, now time.Time) (*p1.Bitmap, error) {
	if err := tune.Validate(); err != nil {
		return nil, err
	}
	elems, err := RampElements(s, tune, now)
	if err != nil {
		return nil, err
	}
	area, face, err := render.Layouts(elems, s.CaptionSize)
	if err != nil {
		return nil, err
	}
	return render.RenderWith(s, area, face)
}
