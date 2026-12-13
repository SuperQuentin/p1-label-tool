package main

import (
	"bytes"
	"encoding/base64"
	"image/png"
	"strings"
	"testing"

	"p1labelstudio/internal/render"
	"p1labelstudio/internal/templates"
)

func ip(v int) *int { return &v }

func ditherOutput(t *testing.T, res DitherResult) []byte {
	t.Helper()
	if res.Error != "" {
		t.Fatal(res.Error)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(res.Image, "data:image/png;base64,"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := png.Decode(bytes.NewReader(raw)); err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestDitherDrawingWithTune(t *testing.T) {
	a, _, _ := newTestApp(t)
	img := grayPNG(t, 384, 480, 200)
	plain := ditherOutput(t, a.DitherDrawing(DitherRequest{Image: img, Method: "bayer", Target: "label"}))
	empty := ditherOutput(t, a.DitherDrawing(DitherRequest{Image: img, Method: "bayer", Target: "label", Tune: &render.ImageTune{}}))
	if !bytes.Equal(plain, empty) {
		t.Error("an empty tune changed the preview")
	}
	inv := ditherOutput(t, a.DitherDrawing(DitherRequest{Image: img, Method: "bayer", Target: "label", Tune: &render.ImageTune{Invert: true}}))
	if bytes.Equal(plain, inv) {
		t.Error("invert did nothing")
	}
	tuned := a.DitherDrawing(DitherRequest{Image: img, Method: "bayer", Target: "label", Tune: &render.ImageTune{Method: "bluenoise"}})
	if bytes.Equal(ditherOutput(t, tuned), plain) {
		t.Error("the tune's method was not used")
	}
	if r := a.DitherDrawing(DitherRequest{Image: img, Target: "label", Tune: &render.ImageTune{Gamma: 9}}); r.Error == "" {
		t.Error("a bad tune must be refused")
	}
	if r := a.DitherDrawing(DitherRequest{Image: img, Target: "label", Tune: &render.ImageTune{Curve: "nothing"}}); r.Error == "" {
		t.Error("an unknown curve must be refused")
	}
}

func TestPrintDrawingTunedKeepsTuneAndHeat(t *testing.T) {
	a, ui, pr := newTestApp(t)
	if r := a.SaveDrawing("tuned", grayPNG(t, 384, 480, 120), false); !r.OK {
		t.Fatal(r.Error)
	}
	tune := &render.ImageTune{Method: "atkinson", Contrast: 20, MinDot: "grow"}
	if err := a.PrintDrawingTuned(DrawingPrint{File: "tuned.png", Method: "bayer", Copies: 1, Tune: tune, Density: ip(13), Speed: ip(9)}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(a.QueueState().Items[0].Label, "density 13, speed 9") {
		t.Errorf("the queue does not show the heat: %q", a.QueueState().Items[0].Label)
	}
	dn := ui.wait(t)
	if !dn.OK || pr.printed() != 1 {
		t.Fatalf("%+v", dn)
	}
	job := string(pr.jobs[0])
	if !strings.Contains(job, "DENSITY 13\r\n") || !strings.Contains(job, "SPEED 9\r\n") {
		t.Errorf("the job has no own heat: %q", job[:80])
	}
	e := dn.History[0]
	if e.Fields["tune"] == "" || e.Fields["density"] != "13" || e.Fields["speed"] != "9" {
		t.Errorf("history fields %+v", e.Fields)
	}
	want, err := renderDrawingFile("tuned.png", e.Fields, a.getSettings())
	if err != nil || !bytes.Contains(pr.jobs[0], want.Pix) {
		t.Errorf("printed bitmap is not the tuned drawing (%v)", err)
	}
	plain, _ := renderDrawingFile("tuned.png", map[string]string{"dither": "bayer"}, a.getSettings())
	if bytes.Equal(plain.Pix, want.Pix) {
		t.Error("the tune had no effect on the print")
	}
	// a reprint keeps both
	if err := a.Reprint([]int{0}); err != nil {
		t.Fatal(err)
	}
	ui.wait(t)
	if j := string(pr.jobs[1]); !strings.Contains(j, "DENSITY 13\r\n") || !bytes.Contains(pr.jobs[1], want.Pix) {
		t.Error("a reprint lost the tune or the heat")
	}
	// the printer's own settings are untouched, and a plain print uses them
	if a.getSettings().Density == 13 {
		t.Error("the settings changed")
	}
	if err := a.PrintDrawing("tuned.png", "bayer", 0, 1); err != nil {
		t.Fatal(err)
	}
	ui.wait(t)
	if j := string(pr.jobs[2]); strings.Contains(j, "DENSITY 13") || !strings.Contains(j, "DENSITY 9\r\n") {
		t.Errorf("plain drawing: %q", j[:60])
	}
	// validation
	for name, p := range map[string]DrawingPrint{
		"density": {File: "tuned.png", Density: ip(16)}, "speed": {File: "tuned.png", Speed: ip(0)},
		"tune": {File: "tuned.png", Tune: &render.ImageTune{Brightness: 200}},
	} {
		if err := a.PrintDrawingTuned(p); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestTemplateHeatOverride(t *testing.T) {
	a, ui, pr := newTestApp(t)
	tpl := templates.Template{Name: "hot", Density: ip(14), Speed: ip(3), Elements: []render.Element{
		{Type: render.ElText, X: render.Dim{}, Y: render.Dim{}, W: render.Dim{V: 100, Pct: true}, H: render.Dim{V: 50, Pct: true}, Text: "{t}", Size: 40}}}
	if r := a.SaveTemplate(tpl, false); !r.OK {
		t.Fatal(r.Error, r.Problems)
	}
	bad := tpl
	bad.Name, bad.Density = "too hot", ip(20)
	if r := a.SaveTemplate(bad, false); r.OK || len(r.Problems) == 0 {
		t.Errorf("a density of 20 was saved: %+v", r)
	}
	if err := a.PrintTemplate("hot", map[string]string{"t": "x"}, 1); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(a.QueueState().Items[0].Label, "[density 14, speed 3]") {
		t.Errorf("label %q", a.QueueState().Items[0].Label)
	}
	ui.wait(t)
	job := string(pr.jobs[0])
	if !strings.Contains(job, "DENSITY 14\r\n") || !strings.Contains(job, "SPEED 3\r\n") {
		t.Errorf("job %q", job[:80])
	}
	// the other templates keep the printer's density
	if err := a.PrintTemplate("QR left + text right", map[string]string{"qr": "x", "text": "y"}, 1); err != nil {
		t.Fatal(err)
	}
	ui.wait(t)
	if strings.Contains(string(pr.jobs[1]), "DENSITY 14") {
		t.Error("the heat leaked to another label")
	}
}

func TestToneRampAndCurves(t *testing.T) {
	a, ui, pr := newTestApp(t)
	if r := a.PreviewToneRamp(&render.ImageTune{Method: "bluenoise"}); r.Error != "" || r.W == 0 {
		t.Fatalf("%+v", r)
	}
	if err := a.PrintToneRamp(&render.ImageTune{Method: "halftone"}); err != nil {
		t.Fatal(err)
	}
	if dn := ui.wait(t); !dn.OK || pr.printed() != 1 {
		t.Fatalf("%+v", dn)
	}
	if err := a.PrintToneRamp(&render.ImageTune{Method: "nope"}); err == nil {
		t.Error("a bad method must be refused")
	}

	ratings := make([]int, 16)
	for i := range ratings {
		ratings[i] = i
	}
	lut, err := a.ToneCurveFromRatings(ratings)
	if err != nil || len(lut) != 256 || lut[100] != 100 {
		t.Fatalf("%v %v", lut[:5], err)
	}
	for i := 1; i < 16; i++ {
		ratings[i] = min(15, i+2) // prints darker
	}
	r := a.SaveToneCurve("my roll", ratings, &render.ImageTune{Method: "atkinson"}, false)
	if !r.OK || r.Curve.Density != 9 || r.Curve.Method != "atkinson" {
		t.Fatalf("%+v", r)
	}
	if r := a.SaveToneCurve("my roll", ratings, nil, false); r.OK || !r.Exists {
		t.Errorf("silent overwrite: %+v", r)
	}
	if r := a.SaveToneCurve("my roll", ratings, nil, true); !r.OK {
		t.Errorf("overwrite: %+v", r)
	}
	if r := a.SaveToneCurve("", ratings, nil, false); r.OK || r.Error == "" {
		t.Errorf("no name: %+v", r)
	}
	l, _ := a.ListToneCurves()
	if len(l) != 1 || l[0].Name != "my roll" || len(l[0].LUT) != 256 {
		t.Fatalf("%+v", l)
	}

	// an image drawing that uses the curve prints lighter than without it
	img := grayPNG(t, 384, 480, 128)
	plain := ditherOutput(t, a.DitherDrawing(DitherRequest{Image: img, Method: "bayer", Target: "label"}))
	curved := ditherOutput(t, a.DitherDrawing(DitherRequest{Image: img, Method: "bayer", Target: "label", Tune: &render.ImageTune{Curve: "my roll"}}))
	if bytes.Equal(plain, curved) {
		t.Error("the curve was not applied")
	}
	if err := a.DeleteToneCurve("my roll"); err != nil {
		t.Fatal(err)
	}
	if r := a.DitherDrawing(DitherRequest{Image: img, Target: "label", Tune: &render.ImageTune{Curve: "my roll"}}); r.Error == "" {
		t.Error("a deleted curve is still used")
	}
}

func TestPreviewImageElement(t *testing.T) {
	a, _, _ := newTestApp(t)
	data := grayPNG(t, 40, 30, 90)
	el := render.Element{Type: render.ElImage, Data: data, Dither: "bayer"}
	p := a.PreviewImageElement(ImagePreviewRequest{Element: el, W: 80, H: 60})
	if p.Error != "" || p.W != 80 || p.Before == "" || p.After == "" {
		t.Fatalf("%+v", p)
	}
	el.Tune = &render.ImageTune{Invert: true}
	q := a.PreviewImageElement(ImagePreviewRequest{Element: el, W: 80, H: 60})
	if q.Error != "" || q.After == p.After || q.Before != p.Before {
		t.Error("invert must change the dots and leave the gray picture alone")
	}
	if r := a.PreviewImageElement(ImagePreviewRequest{Element: el, W: 0, H: 60}); r.Error == "" {
		t.Error("no box")
	}
	el.Tune = &render.ImageTune{Sharpen: 9}
	if r := a.PreviewImageElement(ImagePreviewRequest{Element: el, W: 80, H: 60}); r.Error == "" {
		t.Error("a bad tune")
	}
}
