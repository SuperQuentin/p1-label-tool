package main

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"p1labelstudio/internal/drawing"
	"p1labelstudio/internal/queue"
	"p1labelstudio/internal/render"
	"p1labelstudio/internal/templates"
)

// ---- template editor ----------------------------------------------------------

func TestEditorOpenPreviewSaveDelete(t *testing.T) {
	a, _, _ := newTestApp(t)
	doc, err := a.OpenTemplateForEdit("asset tag")
	if err != nil || !doc.Builtin || doc.Template.Name != "asset tag copy" || len(doc.Template.Elements) != 3 {
		t.Fatalf("%+v %v", doc, err)
	}
	if blank, _ := a.OpenTemplateForEdit(""); blank.Builtin || len(blank.Template.Elements) != 1 {
		t.Errorf("blank %+v", blank)
	}
	if _, err := a.OpenTemplateForEdit("nope"); err == nil {
		t.Error("unknown template opened")
	}

	// the preview is what RenderTemplate draws, with boxes in the content area
	pv := a.EditorPreview(doc.Template, map[string]string{"id": "PC"})
	if pv.Error != "" || pv.Image == "" || len(pv.Boxes) != 3 || len(pv.Problems) != 0 || len(pv.Fields) != 1 {
		t.Fatalf("%+v", pv)
	}
	want, err := templates.RenderTemplate(doc.Template, templates.Values{Fields: map[string]string{"id": "PC"}, Counter: 1}, a.getSettings())
	if err != nil {
		t.Fatal(err)
	}
	wantURL, _ := drawing.BitmapURL(want)
	if pv.Image != wantURL {
		t.Error("the editor preview is not the rendered template")
	}
	if b := pv.Boxes[0]; b.W != pv.Frame.CW || b.H != 269 {
		t.Errorf("box %+v frame %+v", b, pv.Frame)
	}
	if pv.Frame.PW != 384 || pv.Frame.PH != 480 {
		t.Errorf("frame %+v", pv.Frame)
	}

	// errors from Go come back per element and nothing is rendered
	bad := doc.Template
	bad.Elements = append([]render.Element(nil), bad.Elements...)
	bad.Elements[1].Text = "{broken"
	pv = a.EditorPreview(bad, nil)
	if pv.Image != "" || len(pv.Problems) != 1 || pv.Problems[0].Element != 1 || pv.Error == "" {
		t.Errorf("%+v", pv)
	}
	// a render problem is an error of the preview, not a problem of the template
	qr := templates.Template{Name: "q", Elements: []render.Element{{Type: render.ElQR, Data: strings.Repeat("x", 3000)}}}
	if pv := a.EditorPreview(qr, nil); pv.Error == "" || len(pv.Problems) != 0 {
		t.Errorf("%+v", pv)
	}

	// save: validation, built-ins, confirmation before replacing
	if r := a.SaveTemplate(bad, false); r.OK || len(r.Problems) != 1 {
		t.Errorf("invalid saved: %+v", r)
	}
	builtin := doc.Template
	builtin.Name = "classic"
	if r := a.SaveTemplate(builtin, true); r.OK || !strings.Contains(r.Error, "built-in") {
		t.Errorf("built-in replaced: %+v", r)
	}
	if r := a.SaveTemplate(doc.Template, false); !r.OK || r.File != "asset tag copy.json" {
		t.Fatalf("%+v", r)
	}
	if r := a.SaveTemplate(doc.Template, false); r.OK || !r.Exists {
		t.Errorf("silent overwrite: %+v", r)
	}
	if r := a.SaveTemplate(doc.Template, true); !r.OK {
		t.Errorf("confirmed overwrite: %+v", r)
	}
	if l := a.ListTemplates(); len(l.Templates) != 9 || len(l.Errors) != 0 || l.Templates[8].Name != "asset tag copy" {
		t.Errorf("%+v", l)
	}
	// opening a user template is not a copy
	if d, _ := a.OpenTemplateForEdit("asset tag copy"); d.Builtin || d.Template.Name != "asset tag copy" || d.File != "asset tag copy.json" {
		t.Errorf("%+v", d)
	}
	// the copy gets a free name
	if d, _ := a.OpenTemplateForEdit("asset tag"); d.Template.Name != "asset tag copy 2" {
		t.Errorf("name %q", d.Template.Name)
	}
	if err := a.DeleteTemplate("classic"); err == nil {
		t.Error("built-in deleted")
	}
	if err := a.DeleteTemplate("asset tag copy"); err != nil {
		t.Fatal(err)
	}
	if len(a.ListTemplates().Templates) != 8 {
		t.Error("template not deleted")
	}
}

func TestEditorImageElementEmbedsADrawing(t *testing.T) {
	a, _, _ := newTestApp(t)
	img := image.NewGray(image.Rect(0, 0, 32, 16))
	for i := range img.Pix {
		img.Pix[i] = 0
	}
	var buf bytes.Buffer
	png.Encode(&buf, img)
	data := "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
	tpl := templates.Template{Name: "with image", Elements: []render.Element{{Type: render.ElImage, X: render.Dim{V: 4}, Y: render.Dim{V: 4},
		W: render.Dim{V: 4}, H: render.Dim{V: 2}, Data: data, Dither: "threshold"}}}
	if r := a.SaveTemplate(tpl, false); !r.OK {
		t.Fatalf("%+v", r)
	}
	pv := a.EditorPreview(tpl, nil)
	if pv.Error != "" || pv.Boxes[0].W != 32 || pv.Boxes[0].H != 16 {
		t.Fatalf("%+v", pv)
	}
	got, _ := templates.Load().Find("with image")
	if len(got.Elements) != 1 || got.Elements[0].Data != data {
		t.Error("the embedded image did not survive saving")
	}
}

// ---- drawings -------------------------------------------------------------------

func grayPNG(t *testing.T, w, h int, v uint8) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{v, v, v, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestDitherDrawingIsRenderDither(t *testing.T) {
	a, _, _ := newTestApp(t)
	tg := a.GetDrawingTarget()
	if tg.Error != "" || tg.W != 384 || tg.H != 480 || tg.Shape != "rect" {
		t.Fatalf("%+v", tg)
	}
	if w, h := decodePNGURL(t, tg.Guide); w != 384 || h != 480 {
		t.Errorf("guide %d x %d", w, h)
	}
	// a ramp
	img := image.NewGray(image.Rect(0, 0, 384, 480))
	for y := 0; y < 480; y++ {
		for x := 0; x < 384; x++ {
			img.SetGray(x, y, color.Gray{Y: uint8(x * 255 / 383)})
		}
	}
	var buf bytes.Buffer
	png.Encode(&buf, img)
	url := "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
	for _, m := range []string{"bayer", "floyd", "threshold"} {
		res := a.DitherDrawing(DitherRequest{Image: url, Method: m, Level: 100, Target: "label"})
		if res.Error != "" || res.W != 384 || res.H != 480 {
			t.Fatalf("%s: %+v", m, res)
		}
		raw, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(res.Image, "data:image/png;base64,"))
		out, err := png.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		want, _ := render.Dither(img.Pix, 384, 480, m, 100)
		for i, black := range want {
			isBlack := color.GrayModel.Convert(out.At(i%384, i/384)).(color.Gray).Y == 0
			if isBlack != black {
				t.Fatalf("%s: dot %d differs from render.Dither", m, i)
			}
		}
	}
	if res := a.DitherDrawing(DitherRequest{Image: url, Method: "nope"}); res.Error == "" {
		t.Error("bad method accepted")
	}
	if res := a.DitherDrawing(DitherRequest{Image: grayPNG(t, 10, 10, 0), Method: "bayer", Target: "label"}); res.Error == "" {
		t.Error("a canvas of the wrong size was accepted for the label")
	}
	if res := a.DitherDrawing(DitherRequest{Image: grayPNG(t, 10, 10, 0), Method: "threshold", Target: "box"}); res.Error != "" || res.W != 10 {
		t.Errorf("box target: %+v", res)
	}
	if res := a.DitherDrawing(DitherRequest{Image: "junk"}); res.Error == "" {
		t.Error("junk accepted")
	}
}

func TestDitherPreviewIsMaskedToTheShape(t *testing.T) {
	a, _, _ := newTestApp(t)
	if _, err := a.SelectLabelType("round-30", ""); err != nil {
		t.Fatal(err)
	}
	tg := a.GetDrawingTarget()
	if tg.W != 240 || tg.H != 240 || tg.Shape != "round" {
		t.Fatalf("%+v", tg)
	}
	res := a.DitherDrawing(DitherRequest{Image: grayPNG(t, 240, 240, 0), Method: "threshold", Target: "label"})
	if res.Error != "" {
		t.Fatal(res.Error)
	}
	raw, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(res.Image, "data:image/png;base64,"))
	out, _ := png.Decode(bytes.NewReader(raw))
	if c := color.GrayModel.Convert(out.At(2, 2)).(color.Gray).Y; c != 255 {
		t.Error("the corner of a round label has ink")
	}
	if c := color.GrayModel.Convert(out.At(120, 120)).(color.Gray).Y; c != 0 {
		t.Error("the centre of the label is white")
	}
}

func TestSaveAndPrintDrawing(t *testing.T) {
	a, ui, pr := newTestApp(t)
	url := grayPNG(t, 384, 480, 0)
	r := a.SaveDrawing("sketch", url, false)
	if !r.OK || r.Info.File != "sketch.png" || r.Info.W != 384 {
		t.Fatalf("%+v", r)
	}
	if r := a.SaveDrawing("sketch", url, false); r.OK || !r.Exists {
		t.Errorf("silent overwrite %+v", r)
	}
	if r := a.SaveDrawing("sketch", url, true); !r.OK {
		t.Errorf("%+v", r)
	}
	if r := a.SaveDrawing("", url, false); r.OK || r.Error == "" {
		t.Errorf("no name: %+v", r)
	}
	if l := a.ListDrawings(); len(l) != 1 || l[0].File != "sketch.png" {
		t.Errorf("%+v", l)
	}
	d, err := a.LoadDrawing("sketch.png")
	if err != nil || d.W != 384 {
		t.Fatalf("%+v %v", d, err)
	}
	// the saved file is an 8-bit grayscale PNG
	f, _ := os.Open(filepath.Join(drawing.Dir(), "sketch.png"))
	cfg, err := png.DecodeConfig(f)
	f.Close()
	if err != nil || cfg.ColorModel != color.GrayModel {
		t.Errorf("saved as %v", cfg.ColorModel)
	}

	if err := a.PrintDrawing("sketch.png", "threshold", 128, 2); err != nil {
		t.Fatal(err)
	}
	dn := ui.wait(t)
	if !dn.OK || pr.printed() != 1 || dn.Count != 1 {
		t.Fatalf("%+v", dn)
	}
	e := dn.History[0]
	if e.Template != templates.DrawingPrefix+"sketch.png" || e.Copies != 2 || e.Fields["dither"] != "threshold" || !e.OK {
		t.Errorf("history entry %+v", e)
	}
	s := a.getSettings()
	want, err := renderDrawingFile("sketch.png", e.Fields, s)
	if err != nil || !bytes.Contains(pr.jobs[0], append(want.Pix, "\r\n\r\nPRINT 1,2\r\n"...)) {
		t.Errorf("printed job is not the drawing (%v)", err)
	}
	// a reprint from the history prints the same drawing
	if err := a.Reprint([]int{0}); err != nil {
		t.Fatal(err)
	}
	ui.wait(t)
	if pr.printed() != 2 || !bytes.Equal(pr.jobs[0], pr.jobs[1]) {
		t.Error("the reprint differs")
	}
	// the drawing was made for another label size: refused with a message, nothing queued
	a.SelectLabelType("rect-50x30", "")
	if err := a.Reprint([]int{0}); err == nil || !strings.Contains(err.Error(), "label needs") {
		t.Errorf("%v", err)
	}
	// a deleted drawing cannot be reprinted
	if err := a.DeleteDrawing("sketch.png"); err != nil {
		t.Fatal(err)
	}
	a.SelectLabelType("rect-50x60", "")
	if err := a.Reprint([]int{0}); err == nil || !strings.Contains(err.Error(), "not available") {
		t.Errorf("%v", err)
	}
	if err := a.PrintDrawing("../x.png", "", 0, 1); err == nil {
		t.Error("path outside the drawings folder accepted")
	}
	if len(a.ListDrawings()) != 0 {
		t.Error("not deleted")
	}
}

func TestDrawingPrintsInsideARoundLabel(t *testing.T) {
	a, ui, pr := newTestApp(t)
	a.SelectLabelType("round-30", "")
	a.SaveDrawing("black", grayPNG(t, 240, 240, 0), false)
	if err := a.PrintDrawing("black.png", "threshold", 128, 1); err != nil {
		t.Fatal(err)
	}
	ui.wait(t)
	if pr.printed() != 1 {
		t.Fatal("not printed")
	}
	s := a.getSettings()
	bm, err := renderDrawingFile("black.png", drawingFields("threshold", 128), s)
	if err != nil {
		t.Fatal(err)
	}
	in, _ := render.FullShapeTest(s)
	n := 0
	for y := 0; y < bm.H; y++ {
		for x := 0; x < bm.W; x++ {
			if bm.Black(x, y) {
				n++
				if !in(x, y) {
					t.Fatalf("ink outside the label at (%d,%d)", x, y)
				}
			}
		}
	}
	if n < 40000 { // a 30 mm circle holds about 45000 dots
		t.Errorf("only %d black dots", n)
	}
}

// ---- batch with a template -------------------------------------------------------

func writeCSV(t *testing.T, ui *fakeUI, content string) {
	t.Helper()
	ui.csvIn = filepath.Join(t.TempDir(), "b.csv")
	if err := os.WriteFile(ui.csvIn, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func userTemplate(t *testing.T, a *App, tpl templates.Template) {
	t.Helper()
	if r := a.SaveTemplate(tpl, true); !r.OK {
		t.Fatalf("%+v", r)
	}
}

func csvTemplate() templates.Template {
	return templates.Template{Name: "people", Elements: []render.Element{
		{Type: render.ElText, W: render.Dim{V: 100, Pct: true}, H: render.Dim{V: 30, Pct: true}, Text: "{csv:Name}", Size: 48, Shrink: true},
		{Type: render.ElQR, Y: render.Dim{V: 40, Pct: true}, W: render.Dim{V: 100, Pct: true}, H: render.Dim{V: 50, Pct: true}, Data: "{csv:Link}"},
	}}
}

func TestBatchTemplateMapping(t *testing.T) {
	a, ui, pr := newTestApp(t)
	userTemplate(t, a, csvTemplate())
	if info, err := a.LoadBatchTable(); err != nil || info.Loaded {
		t.Errorf("cancelled: %+v %v", info, err)
	}
	writeCSV(t, ui, "name,LINK,qty\nAnna,https://a.example,2\nBob,https://b.example,\n,,\nCy,https://c.example,3\n")
	info, err := a.LoadBatchTable()
	if err != nil || !info.Loaded || info.Rows != 3 || len(info.Header) != 3 || len(info.Sample) != 3 {
		t.Fatalf("%+v %v", info, err)
	}
	plan, err := a.BatchPlanFor("people")
	if err != nil || len(plan.Fields) != 2 || plan.Auto["csv:Name"] != "name" || plan.Auto["csv:Link"] != "LINK" {
		t.Fatalf("%+v %v", plan, err)
	}
	mapping := plan.Auto

	pv := a.PreviewBatchRow("people", mapping, "qty", 0)
	if pv.Error != "" || pv.Image == "" || pv.Values["csv:Name"] != "Anna" || pv.Copies != 2 || pv.Rows != 3 {
		t.Fatalf("%+v", pv)
	}
	if pv := a.PreviewBatchRow("people", mapping, "", 1); pv.Copies != 1 || pv.Error != "" {
		t.Errorf("%+v", pv)
	}
	// a missing column is an error naming the column
	if pv := a.PreviewBatchRow("people", map[string]string{"csv:Name": "name", "csv:Link": "nope"}, "", 0); !strings.Contains(pv.Error, `no column "nope"`) {
		t.Errorf("%+v", pv)
	}
	if pv := a.PreviewBatchRow("people", map[string]string{"csv:Name": "name"}, "", 0); !strings.Contains(pv.Error, "csv:Link") {
		t.Errorf("unmapped: %+v", pv)
	}
	if _, err := a.PrintBatchTable("people", map[string]string{"csv:Name": "name", "csv:Link": "nope"}, ""); err == nil || pr.printed() != 0 {
		t.Errorf("print with a missing column: %v", err)
	}

	n, err := a.PrintBatchTable("people", mapping, "qty")
	if err != nil || n != 3 {
		t.Fatalf("%d %v", n, err)
	}
	d := ui.wait(t)
	if !d.OK || pr.printed() != 3 || len(d.History) != 3 {
		t.Fatalf("%+v jobs %d", d, pr.printed())
	}
	if e := d.History[2]; e.Template != "people" || e.Fields["csv:Name"] != "Anna" || e.Copies != 2 || !e.OK {
		t.Errorf("%+v", e)
	}
	if e := d.History[0]; e.Fields["csv:Name"] != "Cy" || e.Copies != 3 {
		t.Errorf("%+v", e)
	}
	// the history entry reprints (the labels are the same)
	a.Reprint([]int{2})
	ui.wait(t)
	if !bytes.Equal(pr.jobs[len(pr.jobs)-1], pr.jobs[0]) {
		t.Error("reprint differs from the print")
	}
}

func TestBatchTemplateRowError(t *testing.T) {
	a, ui, pr := newTestApp(t)
	userTemplate(t, a, csvTemplate())
	writeCSV(t, ui, "Name,Link\nAnna,https://a\nBob,"+strings.Repeat("x", 4000)+"\n")
	a.LoadBatchTable()
	plan, _ := a.BatchPlanFor("people")
	if _, err := a.PrintBatchTable("people", plan.Auto, ""); err == nil || !strings.Contains(err.Error(), "Row 2") {
		t.Errorf("%v", err)
	}
	if st := a.QueueState(); len(st.Items) != 0 || pr.printed() != 0 {
		t.Error("a bad row must queue nothing")
	}
	if _, err := a.PrintBatchTable("nope", nil, ""); err == nil {
		t.Error("unknown template")
	}
}

func TestBatchClassicTemplateKeepsTheOldFormat(t *testing.T) {
	a, ui, pr := newTestApp(t)
	// the old text/CSV path is unchanged
	writeCSV(t, ui, "qr,caption,copies\nA,x,2\nB,,\n")
	text, err := a.LoadCSV()
	if err != nil || text != "A ; x ; 2\nB ;  ; 1" {
		t.Fatalf("%q %v", text, err)
	}
	if err := a.PrintBatch(text); err != nil {
		t.Fatal(err)
	}
	d := ui.wait(t)
	if len(d.History) != 2 || d.History[1].Template != "" || d.History[1].Copies != 2 {
		t.Errorf("%+v", d.History)
	}
	// and the classic template can also be mapped from a header CSV
	writeCSV(t, ui, "QR,Caption,Copies\nhttps://a,one,2\nhttps://b,two,1\n")
	a.LoadBatchTable()
	plan, _ := a.BatchPlanFor("classic")
	if plan.Auto["qr"] != "QR" || plan.Auto["caption"] != "Caption" {
		t.Fatalf("%+v", plan)
	}
	if n, err := a.PrintBatchTable("classic", plan.Auto, "Copies"); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	d = ui.wait(t)
	if len(d.History) != 4 || d.History[1].QR != "https://a" || d.History[1].Copies != 2 || d.History[1].Template != "" || pr.printed() != 4 {
		t.Errorf("%+v", d.History[:2])
	}
}

func TestQueueHistoryAndEvents(t *testing.T) {
	a, ui, _ := newTestApp(t)
	a.PrintBatch("a\nb")
	ui.wait(t)
	ui.mu.Lock()
	defer ui.mu.Unlock()
	var hist, snaps, last int
	for _, e := range ui.events {
		switch ev := e.(type) {
		case HistoryEvent:
			hist++
			if ev.Added != 1 {
				t.Errorf("%+v", ev)
			}
		case queue.Snapshot:
			snaps++
			if ev.Seq <= last {
				t.Errorf("snapshot %d after %d", ev.Seq, last)
			}
			last = ev.Seq
		}
	}
	if hist != 2 || snaps < 4 {
		t.Errorf("%d history events, %d queue events", hist, snaps)
	}
}
