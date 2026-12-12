package templates_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"p1labelstudio/internal/p1"
	"p1labelstudio/internal/render"
	"p1labelstudio/internal/templates"
)

func sampleTemplate(name string) templates.Template {
	return templates.Template{Name: name, Description: "d", Elements: []render.Element{
		{Type: render.ElText, X: render.Dim{V: 10, Pct: true}, W: render.Dim{V: 80, Pct: true}, H: render.Dim{V: 12}, Text: "{who}", Size: 40},
		{Type: render.ElRect, Y: render.Dim{V: 20}, W: render.Dim{V: 15}, H: render.Dim{V: 5}, Filled: true},
	}}
}

// The content area of a template lies where Frame.Rect says, on every shape and orientation.
func TestFrameMatchesTheRenderedLabel(t *testing.T) {
	for _, id := range []string{"rect-50x60", "rect-50x30", "rrect-50x30", "round-50", "round-40", "cable-25x38+40", "cable-40x60+60", "continuous-50"} {
		for _, o := range []string{"portrait", "landscape"} {
			s := typeSettings(t, id, o)
			s.XOffsetMM = 1
			fr, err := render.FrameOf(s)
			if err != nil {
				t.Fatalf("%s: %v", id, err)
			}
			// a filled box in the middle of the content area
			bx, by, bw, bh := fr.CW/4/8*8, fr.CH/4/8*8, fr.CW/4/8*8, fr.CH/6/8*8 // whole mm
			e := render.Element{Type: render.ElRect, Filled: true,
				X: render.Dim{V: float64(bx) / 8}, Y: render.Dim{V: float64(by) / 8}, W: render.Dim{V: float64(bw) / 8}, H: render.Dim{V: float64(bh) / 8}}
			if bw == 0 || bh == 0 {
				t.Fatalf("%s: box too small", id)
			}
			bm, err := templates.RenderTemplate(templates.Template{Name: "t", Elements: []render.Element{e}}, templates.Values{}, s)
			if err != nil {
				t.Fatalf("%s %s: %v", id, o, err)
			}
			px, py, pw, ph := fr.Rect(bx, by, bw, bh)
			if s.Shape == "cable_flag" { // face B repeats face A turned by 180 degrees: twice the ink, face A where Rect says
				n := 0
				for y := 0; y < bm.H; y++ {
					for x := 0; x < bm.W; x++ {
						if bm.Black(x, y) {
							n++
						}
						if in := x >= px && y >= py && x < px+pw && y < py+ph; in && !bm.Black(x, y) {
							t.Fatalf("%s %s: dot (%d,%d) of the frame rect is white", id, o, x, y)
						}
					}
				}
				if n != 2*pw*ph {
					t.Fatalf("%s %s: %d black dots, want %d", id, o, n, 2*pw*ph)
				}
				continue
			}
			for y := 0; y < bm.H; y++ {
				for x := 0; x < bm.W; x++ {
					want := x >= px && y >= py && x < px+pw && y < py+ph
					if bm.Black(x, y) != want {
						t.Fatalf("%s %s: dot (%d,%d) black=%v, frame rect (%d,%d %dx%d)", id, o, x, y, bm.Black(x, y), px, py, pw, ph)
					}
				}
			}
		}
	}
}

func TestProblemsNameTheElement(t *testing.T) {
	tpl := sampleTemplate("ok")
	if p := templates.Problems(tpl); len(p) != 0 {
		t.Fatalf("valid template: %+v", p)
	}
	tpl.Name = " bad "
	tpl.Elements = append(tpl.Elements,
		render.Element{Type: render.ElText, Text: "{"},
		render.Element{Type: render.ElQR, Data: "x", ECC: "Z"},
		render.Element{Type: "triangle"})
	p := templates.Problems(tpl)
	got := map[int]bool{}
	for _, x := range p {
		got[x.Element] = true
		if x.Message == "" {
			t.Errorf("empty message %+v", x)
		}
	}
	for _, want := range []int{-1, 2, 3, 4} {
		if !got[want] {
			t.Errorf("no problem for element %d: %+v", want, p)
		}
	}
	if got[0] || got[1] {
		t.Errorf("valid elements flagged: %+v", p)
	}
	if p := templates.Problems(templates.Template{Name: "drawing:x.png", Elements: sampleTemplate("a").Elements}); len(p) != 1 || p[0].Element != -1 {
		t.Errorf("reserved name: %+v", p)
	}
	if p := templates.Problems(templates.Template{Name: "none"}); len(p) != 1 {
		t.Errorf("no elements: %+v", p)
	}
}

func TestSaveUserRules(t *testing.T) {
	useTempData(t)
	tpl := sampleTemplate("my label/1")
	file, err := templates.SaveUser(tpl, false)
	if err != nil || file != "my label_1.json" {
		t.Fatalf("%q %v", file, err)
	}
	raw, err := os.ReadFile(filepath.Join(templates.UserDir(), file))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := templates.Parse(raw); err != nil {
		t.Fatalf("saved file does not load: %v\n%s", err, raw)
	}
	cat := templates.Load()
	got, ok := cat.Find("my label/1")
	if !ok || len(got.Elements) != 2 || got.Elements[0].X != (render.Dim{V: 10, Pct: true}) || got.Elements[1].H.V != 5 {
		t.Fatalf("round trip: %+v %v", got, cat.Errors)
	}
	// replacing needs a confirmation
	tpl.Description = "changed"
	if f, err := templates.SaveUser(tpl, false); err == nil || err != templates.ErrExists || f != file {
		t.Errorf("overwrite without confirmation: %q %v", f, err)
	}
	if _, err := templates.SaveUser(tpl, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := templates.Load().Find("my label/1"); got.Description != "changed" {
		t.Error("not replaced")
	}
	// built-ins cannot be replaced
	for _, n := range []string{"classic", "asset tag", "gray calibration"} {
		if _, err := templates.SaveUser(sampleTemplate(n), true); err != templates.ErrBuiltin {
			t.Errorf("%s: %v", n, err)
		}
	}
	// invalid templates are not written
	bad := sampleTemplate("bad one")
	bad.Elements[0].Text = "{oops"
	if _, err := templates.SaveUser(bad, false); err == nil {
		t.Error("invalid template saved")
	}
	if _, err := templates.SaveUser(sampleTemplate("drawing:x.png"), false); err == nil {
		t.Error("reserved name saved")
	}
	if _, err := os.Stat(filepath.Join(templates.UserDir(), "bad one.json")); err == nil {
		t.Error("a file was written for the invalid template")
	}
	// a file name already used by another template is not taken over
	os.WriteFile(filepath.Join(templates.UserDir(), "other_name.json"), []byte(`{"name":"x","elements":[{"type":"text","text":"a"}]}`), 0o644)
	if _, err := templates.SaveUser(sampleTemplate("other:name"), false); err == nil || !strings.Contains(err.Error(), "already holds") {
		t.Errorf("name clash: %v", err)
	}
}

func TestDeleteUser(t *testing.T) {
	useTempData(t)
	if err := templates.DeleteUser("classic"); err != templates.ErrBuiltin {
		t.Errorf("built-in: %v", err)
	}
	if err := templates.DeleteUser("nope"); err == nil {
		t.Error("unknown template deleted")
	}
	file, _ := templates.SaveUser(sampleTemplate("gone"), false)
	if err := templates.DeleteUser("gone"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(templates.UserDir(), file)); err == nil {
		t.Error("file still there")
	}
	if len(templates.Load().Entries) != 8 {
		t.Errorf("%d entries", len(templates.Load().Entries))
	}
	_ = p1.DataDir
}
