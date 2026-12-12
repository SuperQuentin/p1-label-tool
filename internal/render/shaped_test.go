package render_test

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/makiuchi-d/gozxing"
	zxqr "github.com/makiuchi-d/gozxing/qrcode"

	"p1labelstudio/internal/labeltypes"
	"p1labelstudio/internal/p1"
	"p1labelstudio/internal/render"
)

func typeSettings(t *testing.T, id, orientation string) p1.Settings {
	t.Helper()
	ty, ok := labeltypes.ByID(id)
	if !ok {
		t.Fatalf("no label type %s", id)
	}
	return labeltypes.Apply(ty, orientation, p1.DefaultSettings())
}

func decode(t *testing.T, b *p1.Bitmap) string {
	t.Helper()
	bin, err := gozxing.NewBinaryBitmap(gozxing.NewHybridBinarizer(gozxing.NewLuminanceSourceFromImage(toImage(b))))
	if err != nil {
		t.Fatal(err)
	}
	res, err := zxqr.NewQRCodeReader().Decode(bin, map[gozxing.DecodeHintType]interface{}{gozxing.DecodeHintType_TRY_HARDER: true})
	if err != nil {
		t.Fatalf("QR does not decode: %v", err)
	}
	return res.GetText()
}

func same(a, b *p1.Bitmap) bool {
	if a.W != b.W || a.H != b.H {
		return false
	}
	for y := 0; y < a.H; y++ {
		for x := 0; x < a.W; x++ {
			if a.Black(x, y) != b.Black(x, y) {
				return false
			}
		}
	}
	return true
}

func ink(b *p1.Bitmap, x0, y0, x1, y1 int) int { // [x0,x1) x [y0,y1)
	n := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if b.Black(x, y) {
				n++
			}
		}
	}
	return n
}

func bbox(b *p1.Bitmap) (x0, y0, x1, y1 int) {
	x0, y0, x1, y1 = b.W, b.H, -1, -1
	for y := 0; y < b.H; y++ {
		for x := 0; x < b.W; x++ {
			if b.Black(x, y) {
				x0, y0, x1, y1 = min(x0, x), min(y0, y), max(x1, x), max(y1, y)
			}
		}
	}
	return
}

func TestShapedDefaultEqualsRenderLabel(t *testing.T) {
	for _, tc := range []struct{ qr, cap string }{
		{"https://example.com", ""},
		{"https://example.com", "Shelf A-12 with a rather long caption that must wrap"},
		{"x", "Hi"},
	} {
		s := p1.DefaultSettings()
		want, err := render.RenderLabel(tc.qr, tc.cap, s, nil)
		if err != nil {
			t.Fatal(err)
		}
		got, err := render.RenderShaped(tc.qr, tc.cap, s, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !same(got, want) {
			t.Errorf("%q/%q: default path differs from RenderLabel", tc.qr, tc.cap)
		}
		// settings files from before the label types: all new fields empty
		old := s
		old.LabelType, old.Shape, old.Orientation = "", "", ""
		if got, _ := render.RenderShaped(tc.qr, tc.cap, old, nil); !same(got, want) {
			t.Errorf("%q/%q: old settings differ", tc.qr, tc.cap)
		}
	}
	// every plain rectangle roll that RenderLabel handles gives the same bitmap
	for _, id := range []string{"rect-50x30", "rect-40x60", "rect-30x20", "continuous-50", "blackmark-50x30"} {
		s := typeSettings(t, id, "portrait")
		want, err1 := render.RenderLabel("https://a.ch", "cap", s, nil)
		got, err2 := render.RenderShaped("https://a.ch", "cap", s, nil)
		if err1 != nil || err2 != nil || !same(got, want) {
			t.Errorf("%s: %v %v", id, err1, err2)
		}
	}
}

func TestRoundMaskAndContent(t *testing.T) {
	s := typeSettings(t, "round-30", "portrait") // 240 x 240 dots
	bm, err := render.RenderShaped("https://a.ch/r", "Round", s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if bm.W != 240 || bm.H != 240 {
		t.Fatalf("size %dx%d", bm.W, bm.H)
	}
	for _, p := range [][2]int{{0, 0}, {239, 0}, {0, 239}, {239, 239}, {5, 5}, {234, 5}} {
		if bm.Black(p[0], p[1]) {
			t.Errorf("corner %v printed on the liner", p)
		}
	}
	for y := 0; y < bm.H; y++ {
		for x := 0; x < bm.W; x++ {
			dx, dy := float64(x)+0.5-120, float64(y)+0.5-120
			if bm.Black(x, y) && math.Hypot(dx, dy) > 120 {
				t.Fatalf("dot (%d,%d) outside the circle", x, y)
			}
		}
	}
	if ink(bm, 60, 60, 180, 180) == 0 {
		t.Error("no content in the centre")
	}
	if got := decode(t, bm); got != "https://a.ch/r" {
		t.Errorf("decoded %q", got)
	}
	// QR + caption stay inside the inscribed square
	x0, y0, x1, y1 := bbox(bm)
	if x0 < 35 || y0 < 35 || x1 > 205 || y1 > 205 {
		t.Errorf("content spills past the inscribed square: %d,%d - %d,%d", x0, y0, x1, y1)
	}
}

func TestRoundDecodesOnAllDiameters(t *testing.T) {
	for _, id := range []string{"round-20", "round-25", "round-30", "round-40", "round-50"} {
		bm, err := render.RenderShaped("hello", "", typeSettings(t, id, "portrait"), nil)
		if err != nil {
			t.Errorf("%s: %v", id, err)
			continue
		}
		if got := decode(t, bm); got != "hello" {
			t.Errorf("%s: decoded %q", id, got)
		}
	}
}

func TestTooDenseForSmallRound(t *testing.T) {
	_, err := render.RenderShaped(strings.Repeat("https://example.com/long/", 12), "", typeSettings(t, "round-20", "portrait"), nil)
	if !errors.Is(err, render.ErrTooLong) {
		t.Fatalf("got %v", err)
	}
	if msg := err.Error(); !strings.Contains(msg, "round label") || !strings.Contains(msg, "Shorten") {
		t.Errorf("unclear message: %s", msg)
	}
	// the plain rectangle keeps the exact legacy message
	_, err = render.RenderShaped(strings.Repeat("x", 3000), "", p1.DefaultSettings(), nil)
	if err == nil {
		t.Fatal("no error")
	}
}

func TestLandscape(t *testing.T) {
	s := typeSettings(t, "rect-50x60", "landscape")
	bm, err := render.RenderShaped("https://a.ch/land", "", s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if bm.W != 384 || bm.H != 480 {
		t.Fatalf("physical size %dx%d", bm.W, bm.H)
	}
	if got := decode(t, bm); got != "https://a.ch/land" {
		t.Errorf("decoded %q", got)
	}
	m, _ := render.QRMatrix("https://a.ch/land")
	x0, y0, x1, y1 := bbox(bm)
	w, h := x1-x0+1, y1-y0+1
	if w != h || w%len(m) != 0 || w/len(m) < 2 {
		t.Errorf("QR box %dx%d for %d modules: not whole dots", w, h, len(m))
	}
	// the layout is made on a 480 x 384 canvas: the QR is limited by the 384 side, so it
	// differs from the portrait one, and rotating the portrait caption band moves it left
	port, _ := render.RenderShaped("https://a.ch/land", "Caption", typeSettings(t, "rect-50x60", "portrait"), nil)
	land, err := render.RenderShaped("https://a.ch/land", "Caption", s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ink(port, 0, 400, 384, 480) == 0 {
		t.Error("portrait caption missing at the bottom")
	}
	if ink(land, 0, 0, 90, 480) == 0 || ink(land, 0, 400, 384, 480) > ink(port, 0, 400, 384, 480)/2 {
		t.Error("landscape caption should run along the left edge")
	}
	if got := decode(t, land); got != "https://a.ch/land" {
		t.Errorf("landscape with caption decoded %q", got)
	}
}

func TestLandscapeSquareIsRotatedPortrait(t *testing.T) {
	// on a square label with no caption, landscape is the portrait render turned 90 degrees clockwise
	p := typeSettings(t, "rect-40x40", "portrait")
	l := typeSettings(t, "rect-40x40", "landscape")
	a, _ := render.RenderShaped("rot", "", p, nil)
	b, _ := render.RenderShaped("rot", "", l, nil)
	for y := 0; y < a.H; y++ {
		for x := 0; x < a.W; x++ {
			if a.Black(x, y) != b.Black(a.H-1-y, x) {
				t.Fatalf("dot (%d,%d) not rotated", x, y)
			}
		}
	}
}

func TestRoundedCorners(t *testing.T) {
	s := typeSettings(t, "rrect-50x30", "portrait") // r = 3 mm = 24 dots
	bm, err := render.RenderShaped("https://a.ch", "cap", s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if bm.W != 384 || bm.H != 240 {
		t.Fatalf("size %dx%d", bm.W, bm.H)
	}
	if ink(bm, 0, 0, 24, 24)+ink(bm, 360, 0, 384, 24)+ink(bm, 0, 216, 24, 240)+ink(bm, 360, 216, 384, 240) != 0 {
		t.Error("ink in a corner square")
	}
	if got := decode(t, bm); got != "https://a.ch" {
		t.Errorf("decoded %q", got)
	}
	// the calibration outline touches the rounded edge but never the cut-away corner
	cal, err := render.Calibration(s)
	if err != nil {
		t.Fatal(err)
	}
	if cal.Black(0, 0) || cal.Black(1, 1) || !cal.Black(100, 0) || !cal.Black(0, 100) {
		t.Error("rounded calibration outline wrong")
	}
	if !cal.Black(24, 0) && !cal.Black(24, 1) {
		t.Error("outline should reach the straight part of the top edge")
	}
}

func crop(b *p1.Bitmap, x0, y0, w, h int) *p1.Bitmap {
	out := p1.NewBitmap(w, h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if b.Black(x0+x, y0+y) {
				out.SetBlack(x, y, true)
			}
		}
	}
	return out
}

func TestCableLabel(t *testing.T) {
	s := typeSettings(t, "cable-25x38+40", "portrait") // 25 x 78 mm: 200 x 624 dots, body 304 dots
	bm, err := render.RenderShaped("https://a.ch/f", "Pump 3", s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if bm.W != min(384, 25*8) || bm.W != 200 || bm.H != 624 {
		t.Fatalf("size %dx%d", bm.W, bm.H)
	}
	const body, fw = 304, 100
	if ink(bm, 0, 0, fw, body) == 0 || ink(bm, fw, 0, 2*fw, body) == 0 {
		t.Fatal("a face is empty")
	}
	// face B is face A turned 180 degrees
	for y := 0; y < body; y++ {
		for x := 0; x < fw; x++ {
			if bm.Black(x, y) != bm.Black(2*fw-1-x, body-1-y) {
				t.Fatalf("faces differ at (%d,%d)", x, y)
			}
		}
	}
	if ink(bm, 0, body, 200, 624) != 0 {
		t.Error("the tail area must stay blank")
	}
	// QR on face A (left, laid out sideways with the QR first) decodes, and so does face B
	if got := decode(t, crop(bm, 0, 0, fw, body)); got != "https://a.ch/f" {
		t.Errorf("face A decoded %q", got)
	}
	if got := decode(t, crop(bm, fw, 0, fw, body)); got != "https://a.ch/f" {
		t.Errorf("face B decoded %q", got)
	}
	// the QR is whole dots with a quiet zone: on face A it sits in the upper part, the caption below it
	m, _ := render.QRMatrix("https://a.ch/f")
	qr := crop(bm, 0, 0, fw, 150)
	x0, y0, x1, y1 := bbox(qr)
	if (x1-x0+1)%len(m) != 0 || (x1-x0+1)/len(m) < 2 || y0 < 2*((x1-x0+1)/len(m)) {
		t.Errorf("QR box %d..%d x %d..%d for %d modules", x0, x1, y0, y1, len(m))
	}
	if ink(bm, 0, 200, fw, body) == 0 {
		t.Error("caption missing after the QR")
	}
	// orientation does not turn a cable label
	land := typeSettings(t, "cable-25x38+40", "landscape")
	if l, err := render.RenderShaped("https://a.ch/f", "Pump 3", land, nil); err != nil || !same(l, bm) {
		t.Errorf("landscape changed the cable label: %v", err)
	}
}

func TestCableLabelNoCaptionCentresQR(t *testing.T) {
	s := typeSettings(t, "cable-25x38+40", "portrait")
	bm, err := render.RenderShaped("hi", "", s, nil)
	if err != nil {
		t.Fatal(err)
	}
	x0, y0, x1, y1 := bbox(crop(bm, 0, 0, 100, 304))
	if math.Abs(float64(x0+x1-99)) > 1 || math.Abs(float64(y0+y1-303)) > 1 {
		t.Errorf("QR not centred on the face: %d..%d x %d..%d", x0, x1, y0, y1)
	}
}

func TestCableLabelTailSideAndOrder(t *testing.T) {
	s := typeSettings(t, "cable-25x38+40", "portrait")
	base, _ := render.RenderShaped("https://a.ch/f", "Pump", s, nil)
	// tail_side only says which half is face A: the two faces swap, the picture is the same
	s.TailSide = "right"
	right, err := render.RenderShaped("https://a.ch/f", "Pump", s, nil)
	if err != nil {
		t.Fatal(err)
	}
	for y := 0; y < base.H; y++ {
		for x := 0; x < 100; x++ {
			if right.Black(100+x, y) != base.Black(x, y) || right.Black(x, y) != base.Black(100+x, y) {
				t.Fatalf("right tail side: face A not on the right at (%d,%d)", x, y)
			}
		}
	}
	// tail first: the body starts after the 320 dots of tail
	s.TailSide, s.TailFirst = "left", true
	tf, err := render.RenderShaped("https://a.ch/f", "Pump", s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ink(tf, 0, 0, 200, 320) != 0 {
		t.Error("tail first: the tail rows must be blank")
	}
	if !same(crop(tf, 0, 320, 200, 304), crop(base, 0, 0, 200, 304)) {
		t.Error("tail first: the body differs")
	}
	if got := decode(t, crop(tf, 0, 320, 100, 304)); got != "https://a.ch/f" {
		t.Errorf("decoded %q", got)
	}
}

func TestCableLabelFoldLine(t *testing.T) {
	s := typeSettings(t, "cable-25x38+40", "portrait")
	off, _ := render.RenderShaped("https://a.ch/f", "Pump", s, nil)
	if ink(off, 100, 0, 101, 624) != 0 {
		t.Error("fold line drawn although off")
	}
	s.FoldLine = true
	on, err := render.RenderShaped("https://a.ch/f", "Pump", s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if n := ink(on, 100, 0, 101, 304); n < 100 || n > 160 {
		t.Errorf("dotted fold line has %d dots", n)
	}
	if ink(on, 100, 304, 101, 624) != 0 || ink(on, 0, 0, 100, 624) != ink(off, 0, 0, 100, 624) {
		t.Error("fold line leaks into the tail or face A")
	}
}

func TestCableLabelErrors(t *testing.T) {
	s := typeSettings(t, "cable-25x38+40", "portrait")
	if _, err := render.RenderShaped("x", strings.Repeat("W", 40), s, nil); err == nil || !strings.Contains(err.Error(), "caption") {
		t.Errorf("long caption: %v", err)
	}
	if _, err := render.RenderShaped(strings.Repeat("https://example.com/", 8), "", s, nil); !errors.Is(err, render.ErrTooLong) || !strings.Contains(err.Error(), "cable label face") {
		t.Errorf("dense QR: %v", err)
	}
	s.BodyMM = 90 // body and tail longer than the label
	if _, err := render.RenderShaped("x", "", s, nil); err == nil {
		t.Error("body that does not fit accepted")
	}
}

func TestXOffset(t *testing.T) {
	s := typeSettings(t, "rect-50x30", "portrait")
	base, _ := render.RenderShaped("https://a.ch", "cap", s, nil)
	for _, mm := range []float64{1, -2.5} {
		s.XOffsetMM = mm
		got, err := render.RenderShaped("https://a.ch", "cap", s, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got.W != base.W || got.H != base.H {
			t.Fatalf("size changed: %dx%d", got.W, got.H)
		}
		dx := int(mm * 8)
		for y := 0; y < base.H; y++ {
			for x := 0; x < base.W; x++ {
				sx := x - dx
				want := sx >= 0 && sx < base.W && base.Black(sx, y)
				if got.Black(x, y) != want {
					t.Fatalf("offset %g: dot (%d,%d)", mm, x, y)
				}
			}
		}
	}
}

func TestShapedUnknownShape(t *testing.T) {
	s := p1.DefaultSettings()
	s.Shape = "star"
	if _, err := render.RenderShaped("x", "", s, nil); err == nil {
		t.Error("unknown shape accepted")
	}
}

func TestCalibration(t *testing.T) {
	s := typeSettings(t, "rect-50x30", "portrait")
	bm, err := render.Calibration(s)
	if err != nil {
		t.Fatal(err)
	}
	if bm.W != 384 || bm.H != 240 {
		t.Fatalf("size %dx%d", bm.W, bm.H)
	}
	if !bm.Black(191, 120) || !bm.Black(192, 120) || !bm.Black(0, 100) || !bm.Black(383, 100) || !bm.Black(100, 0) || !bm.Black(100, 239) {
		t.Error("centre line or outline missing")
	}
	// ticks every mm from the centre: 1 mm to the right of the centre line is dot 192+7
	if !bm.Black(192+7, 6) || bm.Black(192+4, 10) {
		t.Error("tick marks wrong")
	}
	s.XOffsetMM = 1
	sh, _ := render.Calibration(s)
	if !sh.Black(191+8, 120) || sh.Black(191, 120) && sh.Black(190, 120) {
		t.Error("offset not applied to the calibration label")
	}
	r, err := render.Calibration(typeSettings(t, "round-30", "portrait"))
	if err != nil {
		t.Fatal(err)
	}
	if r.Black(0, 0) || !r.Black(120, 0) || !r.Black(0, 119) {
		t.Error("round calibration outline wrong")
	}
}
