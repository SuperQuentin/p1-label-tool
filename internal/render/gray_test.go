package render_test

import (
	"testing"

	"p1labelstudio/internal/p1"
	"p1labelstudio/internal/render"
)

func allBlack(w, h int) []uint8 { return make([]uint8, w*h) }

func TestDitherGrayIsDither(t *testing.T) {
	s := typeSettings(t, "rect-50x60", "portrait")
	w, h := render.CanvasSize(s)
	if w != 384 || h != 480 {
		t.Fatalf("canvas %d x %d", w, h)
	}
	gray := make([]uint8, w*h)
	for i := range gray {
		gray[i] = uint8((i % w) * 255 / (w - 1)) // a ramp
	}
	for _, m := range []string{"bayer", "floyd", "threshold"} {
		bm, err := render.DitherGray(s, gray, w, h, m, 100, false)
		if err != nil {
			t.Fatal(err)
		}
		want, _ := render.Dither(gray, w, h, m, 100)
		for i, b := range want {
			if bm.Black(i%w, i/w) != b {
				t.Fatalf("%s: dot %d differs from render.Dither", m, i)
			}
		}
	}
	if _, err := render.DitherGray(s, gray, w, h, "nope", 0, false); err == nil {
		t.Error("unknown method accepted")
	}
}

func TestRenderGrayStaysInsideTheShape(t *testing.T) {
	for _, id := range []string{"round-30", "round-50", "rrect-40x30", "cable-25x38+40", "cable-40x60+60", "rect-50x30", "continuous-50"} {
		for _, o := range []string{"portrait", "landscape"} {
			s := typeSettings(t, id, o)
			w, h := render.CanvasSize(s)
			bm, err := render.RenderGray(s, allBlack(w, h), w, h, "bayer", 0)
			if err != nil {
				t.Fatalf("%s %s: %v", id, o, err)
			}
			if bm.W != s.PrintWDots() || bm.H != s.PrintHDots() {
				t.Fatalf("%s %s: bitmap %d x %d", id, o, bm.W, bm.H)
			}
			in, err := render.FullShapeTest(s)
			if err != nil {
				t.Fatal(err)
			}
			black, outside := 0, 0
			for y := 0; y < bm.H; y++ {
				for x := 0; x < bm.W; x++ {
					if bm.Black(x, y) {
						black++
						if !in(x, y) {
							outside++
						}
					}
				}
			}
			if outside != 0 || black == 0 {
				t.Errorf("%s %s: %d black dots, %d outside the label", id, o, black, outside)
			}
		}
	}
}

func TestCableDrawingLeavesTheTailWhite(t *testing.T) {
	s := typeSettings(t, "cable-25x38+40", "portrait") // body first: the tail is the bottom part
	w, h := render.CanvasSize(s)
	bm, err := render.RenderGray(s, allBlack(w, h), w, h, "threshold", 128)
	if err != nil {
		t.Fatal(err)
	}
	body := int(s.BodyMM * p1.DotsPerMM)
	if ink(bm, 0, body, bm.W, bm.H) != 0 {
		t.Error("the tail has ink")
	}
	if ink(bm, 0, 0, bm.W, body) == 0 {
		t.Error("the faces are empty")
	}
}

func TestRenderGrayNeedsTheLabelSize(t *testing.T) {
	s := typeSettings(t, "rect-50x60", "portrait")
	if _, err := render.RenderGray(s, allBlack(10, 10), 10, 10, "bayer", 0); err == nil {
		t.Error("a drawing of another size was accepted")
	}
	land := typeSettings(t, "rect-50x60", "landscape")
	if w, h := render.CanvasSize(land); w != 480 || h != 384 {
		t.Errorf("landscape canvas %d x %d", w, h)
	}
}

func TestLandscapeDrawingIsTurnedClockwise(t *testing.T) {
	s := typeSettings(t, "rect-50x60", "landscape")
	w, h := render.CanvasSize(s) // 480 x 384
	gray := make([]uint8, w*h)
	for i := range gray {
		gray[i] = 255
	}
	for x := 0; x < 20; x++ { // black bar along the top of the drawing
		for y := 0; y < 10; y++ {
			gray[y*w+x] = 0
		}
	}
	bm, err := render.RenderGray(s, gray, w, h, "threshold", 128)
	if err != nil {
		t.Fatal(err)
	}
	// the top of the drawing becomes the right side of the bitmap
	if ink(bm, bm.W-10, 0, bm.W, 20) != 200 || ink(bm, 0, 0, bm.W-10, bm.H) != 0 {
		t.Errorf("ink right %d, elsewhere %d", ink(bm, bm.W-10, 0, bm.W, 20), ink(bm, 0, 0, bm.W-10, bm.H))
	}
}
