package render

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"testing"

	"p1labelstudio/internal/p1"
)

const blueNoiseSum = "e52fbe88f5612f1f"

func base64Of(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func uniform(w, h int, v uint8) []uint8 {
	g := make([]uint8, w*h)
	for i := range g {
		g[i] = v
	}
	return g
}

func blackShare(b []bool) float64 {
	n := 0
	for _, x := range b {
		if x {
			n++
		}
	}
	return float64(n) / float64(len(b))
}

// the original Floyd-Steinberg of Dither, kept to prove the engine did not change it
func legacyFloyd(gray []uint8, w, h int) []bool {
	out := make([]bool, w*h)
	cur, next := make([]int, w+2), make([]int, w+2)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := int(gray[y*w+x]) + cur[x+1]
			q := 255
			if v < 128 {
				q = 0
				out[y*w+x] = true
			}
			e := v - q
			cur[x+2] += e * 7 / 16
			next[x] += e * 3 / 16
			next[x+1] += e * 5 / 16
			next[x+2] += e / 16
		}
		cur, next = next, cur
		clear(next)
	}
	return out
}

func legacyDither(gray []uint8, w, h int, method string, level int) []bool {
	out := make([]bool, w*h)
	switch method {
	case "", DitherBayer:
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				out[y*w+x] = bayerBlack(gray[y*w+x], x, y)
			}
		}
	case DitherThreshold:
		if level <= 0 {
			level = 128
		}
		for i, v := range gray {
			out[i] = int(v) < level
		}
	case DitherFloyd:
		return legacyFloyd(gray, w, h)
	}
	return out
}

// pictures with gradients, noise and edges
func testPictures() map[string][2]any {
	pics := map[string][2]any{}
	add := func(name string, w, h int, f func(x, y int) uint8) {
		g := make([]uint8, w*h)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				g[y*w+x] = f(x, y)
			}
		}
		pics[name] = [2]any{g, [2]int{w, h}}
	}
	add("ramp", 97, 41, func(x, y int) uint8 { return uint8(x * 255 / 96) })
	add("diag", 60, 60, func(x, y int) uint8 { return uint8((x + y) * 255 / 118) })
	add("noise", 53, 47, func(x, y int) uint8 { return uint8((x*131 + y*71 + x*y*13) % 256) })
	add("edges", 64, 64, func(x, y int) uint8 {
		if (x/8+y/8)%2 == 0 {
			return 20
		}
		return 230
	})
	return pics
}

func TestZeroTuneIsToday(t *testing.T) {
	for name, p := range testPictures() {
		g, size := p[0].([]uint8), p[1].([2]int)
		w, h := size[0], size[1]
		for _, m := range []string{"", DitherBayer, DitherFloyd, DitherThreshold} {
			want := legacyDither(g, w, h, m, 0)
			got, err := Dither(g, w, h, m, 0)
			if err != nil || !equalBools(got, want) {
				t.Errorf("%s/%q: Dither differs from the original implementation (err %v)", name, m, err)
			}
			for _, tune := range []*ImageTune{nil, {}} {
				got, err := TuneAndDither(g, w, h, m, 0, tune)
				if err != nil || !equalBools(got, want) {
					t.Errorf("%s/%q: tuned with %+v differs from the original (err %v)", name, m, tune, err)
				}
			}
		}
		// threshold with a level
		want := legacyDither(g, w, h, DitherThreshold, 90)
		got, _ := TuneAndDither(g, w, h, DitherThreshold, 90, &ImageTune{})
		if !equalBools(got, want) {
			t.Errorf("%s: threshold level 90 differs", name)
		}
	}
}

func equalBools(a, b []bool) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestZeroTuneImageElementUnchanged(t *testing.T) {
	// an image element with an empty tune renders the same bitmap as one without
	img := image.NewGray(image.Rect(0, 0, 40, 30))
	for y := 0; y < 30; y++ {
		for x := 0; x < 40; x++ {
			img.SetGray(x, y, color.Gray{uint8((x*6 + y*3) % 256)})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"bayer", "floyd", "threshold"} {
		e := Element{Type: ElImage, Data: base64Of(buf.Bytes()), Dither: m}
		a, err := drawImage(e, 90, 70)
		if err != nil {
			t.Fatal(err)
		}
		e.Tune = &ImageTune{}
		b, err := drawImage(e, 90, 70)
		if err != nil || !bytes.Equal(a.Pix, b.Pix) {
			t.Errorf("%s: an empty tune changed the bitmap (%v)", m, err)
		}
	}
}

func TestMethodsGrayRatio(t *testing.T) {
	const w, h = 128, 128
	for _, m := range DitherMethods {
		if m == DitherThreshold {
			continue
		}
		tol := 0.03
		switch m {
		case DitherHalftone:
			tol = 0.05
		case DitherAtkinson: // passes on 6/8 of the error on purpose: it clips the shadows and the highlights
			tol = 0.14
		}
		for _, v := range []uint8{32, 64, 96, 128, 160, 192, 224} {
			got, err := Dither(uniform(w, h, v), w, h, m, 0)
			if err != nil {
				t.Fatal(err)
			}
			want := 1 - float64(v)/255
			if r := blackShare(got); math.Abs(r-want) > tol {
				t.Errorf("%s: gray %d prints %.3f black, want %.3f +- %.2f", m, v, r, want, tol)
			}
		}
		if r := blackShare(mustDither(t, uniform(w, h, 255), w, h, m)); r != 0 {
			t.Errorf("%s: pure white has %.3f black", m, r)
		}
		if r := blackShare(mustDither(t, uniform(w, h, 0), w, h, m)); r != 1 {
			t.Errorf("%s: pure black has %.3f black", m, r)
		}
	}
}

func mustDither(t *testing.T, g []uint8, w, h int, m string) []bool {
	t.Helper()
	out, err := Dither(g, w, h, m, 0)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestMethodsDeterministic(t *testing.T) {
	g := testPictures()["noise"]
	pix, size := g[0].([]uint8), g[1].([2]int)
	for _, m := range DitherMethods {
		a := mustDither(t, pix, size[0], size[1], m)
		b := mustDither(t, pix, size[0], size[1], m)
		if !equalBools(a, b) {
			t.Errorf("%s is not deterministic", m)
		}
	}
	if _, err := Dither(pix, size[0], size[1], "nope", 0); err == nil {
		t.Error("an unknown method must be refused")
	}
}

func TestSerpentine(t *testing.T) {
	g := testPictures()["ramp"]
	pix, size := g[0].([]uint8), g[1].([2]int)
	w, h := size[0], size[1]
	yes, no := true, false
	for _, m := range []string{DitherFloyd, DitherAtkinson, DitherStucki, DitherJarvis, DitherSierra, DitherSierraLite} {
		a, err := TuneAndDither(pix, w, h, m, 0, &ImageTune{Serpentine: &yes})
		if err != nil {
			t.Fatal(err)
		}
		b, _ := TuneAndDither(pix, w, h, m, 0, &ImageTune{Serpentine: &no})
		if equalBools(a, b) {
			t.Errorf("%s: serpentine gives the raster result on a gradient", m)
		}
	}
	// the default: raster for floyd (as always), serpentine for the new methods
	def, _ := Dither(pix, w, h, DitherFloyd, 0)
	raster, _ := TuneAndDither(pix, w, h, DitherFloyd, 0, &ImageTune{Serpentine: &no})
	if !equalBools(def, raster) {
		t.Error("floyd is not raster by default")
	}
	def, _ = Dither(pix, w, h, DitherAtkinson, 0)
	serp, _ := TuneAndDither(pix, w, h, DitherAtkinson, 0, &ImageTune{Serpentine: &yes})
	if !equalBools(def, serp) {
		t.Error("atkinson is not serpentine by default")
	}
}

func TestAtkinsonKeepsHighlightsClean(t *testing.T) {
	const w, h = 128, 128
	for _, v := range []uint8{230, 240, 248} {
		f := blackShare(mustDither(t, uniform(w, h, v), w, h, DitherFloyd))
		a := blackShare(mustDither(t, uniform(w, h, v), w, h, DitherAtkinson))
		if a >= f*0.9 {
			t.Errorf("gray %d: atkinson %.4f black vs floyd %.4f: not cleaner", v, a, f)
		}
	}
}

func TestBlueNoiseMatrix(t *testing.T) {
	m := blueNoiseMatrix()
	seen := make([]bool, blueN*blueN)
	for _, r := range m {
		if int(r) >= len(seen) || seen[r] {
			t.Fatalf("rank %d is out of range or repeated", r)
		}
		seen[r] = true
	}
	// the ranks below half the range are spread evenly: every 8 x 8 block holds some
	for by := 0; by < blueN; by += 8 {
		for bx := 0; bx < blueN; bx += 8 {
			n := 0
			for y := by; y < by+8; y++ {
				for x := bx; x < bx+8; x++ {
					if m[y*blueN+x] < blueN*blueN/8 {
						n++
					}
				}
			}
			if n < 2 || n > 14 { // 8 expected in a 64-cell block
				t.Errorf("block %d,%d holds %d of the lowest ranks: not blue", bx, by, n)
			}
		}
	}
	// a fixed checksum: the matrix is the same on every platform
	h := sha256.New()
	for _, r := range m {
		binary.Write(h, binary.LittleEndian, r)
	}
	t.Logf("blue noise sha256 %s", hex.EncodeToString(h.Sum(nil)))
	if got := hex.EncodeToString(h.Sum(nil))[:16]; got != blueNoiseSum {
		t.Errorf("the blue noise matrix changed: sha256 starts %s, want %s", got, blueNoiseSum)
	}
}

func TestHalftoneParams(t *testing.T) {
	const w, h = 96, 96
	a0, a45 := 0, 45
	g := uniform(w, h, 128)
	b0, err := TuneAndDither(g, w, h, DitherHalftone, 0, &ImageTune{Angle: &a0, CellSize: 6})
	if err != nil {
		t.Fatal(err)
	}
	b45, _ := TuneAndDither(g, w, h, DitherHalftone, 0, &ImageTune{Angle: &a45, CellSize: 6})
	if equalBools(b0, b45) {
		t.Error("the angle has no effect")
	}
	for _, b := range [][]bool{b0, b45} {
		if r := blackShare(b); math.Abs(r-0.5) > 0.05 {
			t.Errorf("halftone mid-gray share %.3f", r)
		}
	}
	// the dots are clustered: far fewer black/white transitions than a checker
	trans := 0
	for y := 0; y < h; y++ {
		for x := 1; x < w; x++ {
			if b0[y*w+x] != b0[y*w+x-1] {
				trans++
			}
		}
	}
	if trans > w*h/3 {
		t.Errorf("halftone is not clustered: %d transitions", trans)
	}
	bad := 3
	for _, tn := range []ImageTune{{CellSize: 3}, {CellSize: 13}, {Angle: &bad}} {
		if tn.Validate() == nil {
			t.Errorf("%+v should be refused", tn)
		}
	}
}

func TestAdjustments(t *testing.T) {
	ramp := make([]uint8, 256)
	for i := range ramp {
		ramp[i] = uint8(i)
	}
	adj := func(tn ImageTune) []uint8 {
		t.Helper()
		out, err := tn.Adjust(ramp, 256, 1)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if b := adj(ImageTune{Brightness: 20}); b[100] != 151 || b[250] != 255 || b[0] != 51 {
		t.Errorf("brightness: %d %d %d", b[100], b[250], b[0])
	}
	if b := adj(ImageTune{Brightness: -20}); b[100] != 49 || b[10] != 0 {
		t.Errorf("brightness -20: %d %d", b[100], b[10])
	}
	c := adj(ImageTune{Contrast: 50})
	if c[128] != 128 || c[100] >= 100 || c[160] <= 160 {
		t.Errorf("contrast: 100->%d 128->%d 160->%d", c[100], c[128], c[160])
	}
	if c := adj(ImageTune{Contrast: -100}); c[0] != 128 || c[255] != 128 {
		t.Errorf("contrast -100 is not flat: %d %d", c[0], c[255])
	}
	gm := adj(ImageTune{Gamma: 2})
	if gm[128] != 181 || gm[0] != 0 || gm[255] != 255 {
		t.Errorf("gamma 2: 128 -> %d", gm[128])
	}
	if g := adj(ImageTune{Gamma: 0.5}); g[128] >= 128 {
		t.Errorf("gamma 0.5 should darken: %d", g[128])
	}
	if inv := adj(ImageTune{Invert: true}); inv[0] != 255 || inv[255] != 0 || inv[100] != 155 {
		t.Errorf("invert: %d %d %d", inv[0], inv[255], inv[100])
	}
	rb := adj(ImageTune{RemoveBackground: true, BackgroundLevel: 180})
	if rb[180] != 180 || rb[181] != 255 || rb[100] != 100 {
		t.Errorf("remove background: 180->%d 181->%d 100->%d", rb[180], rb[181], rb[100])
	}
	if rb := adj(ImageTune{RemoveBackground: true}); rb[200] != 200 || rb[201] != 255 {
		t.Errorf("default background level is not 200: 200->%d 201->%d", rb[200], rb[201])
	}
	// auto levels stretch a low-contrast picture to the full range
	low := make([]uint8, 1000)
	for i := range low {
		low[i] = uint8(100 + i%101) // 100..200
	}
	out, _ := (&ImageTune{AutoLevels: true}).Adjust(low, 1000, 1)
	lo, hi := uint8(255), uint8(0)
	for _, v := range out {
		lo, hi = min(lo, v), max(hi, v)
	}
	if lo > 5 || hi < 250 {
		t.Errorf("auto levels: range %d..%d", lo, hi)
	}
	// the input is never modified, and a flat picture is left alone
	if ramp[10] != 10 || ramp[200] != 200 {
		t.Error("Adjust modified its input")
	}
	flat := uniform(10, 10, 77)
	if out, _ := (&ImageTune{AutoLevels: true}).Adjust(flat, 10, 10); out[0] != 77 {
		t.Errorf("flat picture changed to %d", out[0])
	}
	// order: invert comes after brightness, background removal after invert
	both, _ := (&ImageTune{Brightness: 20, Invert: true}).Adjust([]uint8{100}, 1, 1)
	if both[0] != 255-151 {
		t.Errorf("brightness then invert: %d", both[0])
	}
}

func TestSharpenIncreasesEdgeContrast(t *testing.T) {
	const w, h = 20, 8
	g := make([]uint8, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			g[y*w+x] = 100
			if x >= w/2 {
				g[y*w+x] = 160
			}
		}
	}
	out, err := (&ImageTune{Sharpen: 1.5}).Adjust(g, w, h)
	if err != nil {
		t.Fatal(err)
	}
	dark, light := out[3*w+w/2-1], out[3*w+w/2]
	if int(light)-int(dark) <= 60 {
		t.Errorf("edge contrast %d -> %d did not grow past 60", dark, light)
	}
	if out[3*w+2] != 100 || out[3*w+w-3] != 160 {
		t.Error("flat areas changed")
	}
}

func TestCurveApplied(t *testing.T) {
	old := CurveLookup
	defer func() { CurveLookup = old }()
	CurveLookup = func(name string) (*[256]uint8, error) {
		if name != "dark" {
			return nil, fmt.Errorf("The tone curve %q is not available.", name)
		}
		return lutOf(func(v int) int { return v / 2 }), nil
	}
	out, err := (&ImageTune{Curve: "dark"}).Adjust([]uint8{200, 100}, 2, 1)
	if err != nil || out[0] != 100 || out[1] != 50 {
		t.Errorf("curve: %v %v", out, err)
	}
	if _, err := (&ImageTune{Curve: "other"}).Adjust([]uint8{1}, 1, 1); err == nil {
		t.Error("an unknown curve must be an error")
	}
	CurveLookup = nil
	if _, err := (&ImageTune{Curve: "dark"}).Adjust([]uint8{1}, 1, 1); err == nil {
		t.Error("a curve without lookup must be an error")
	}
}

func bitsOf(rows ...string) ([]bool, int, int) {
	h, w := len(rows), len(rows[0])
	b := make([]bool, w*h)
	for y, r := range rows {
		for x, c := range r {
			b[y*w+x] = c == '#'
		}
	}
	return b, w, h
}

func rowsOf(b []bool, w, h int) []string {
	var out []string
	for y := 0; y < h; y++ {
		s := ""
		for x := 0; x < w; x++ {
			if b[y*w+x] {
				s += "#"
			} else {
				s += "."
			}
		}
		out = append(out, s)
	}
	return out
}

func TestMinDot(t *testing.T) {
	in, w, h := bitsOf(
		"#.......",
		"........",
		"...##...",
		"...#....",
		"........",
		".......#",
	)
	rm := rowsOf(isolatedDots(in, w, h, false), w, h)
	wantRm := []string{"........", "........", "...##...", "...#....", "........", "........"}
	grow := rowsOf(isolatedDots(in, w, h, true), w, h)
	wantGrow := []string{"##......", "##......", "...##...", "...#....", "........", ".......#"}
	for y := range wantRm {
		if rm[y] != wantRm[y] {
			t.Errorf("remove row %d: %s, want %s", y, rm[y], wantRm[y])
		}
		if grow[y] != wantGrow[y] {
			t.Errorf("grow row %d: %s, want %s", y, grow[y], wantGrow[y])
		}
	}
	// through the tune: a very light gray gives isolated dots, "remove" clears them
	g := uniform(64, 64, 250)
	plain := mustDither(t, g, 64, 64, DitherBayer)
	cleaned, err := TuneAndDither(g, 64, 64, DitherBayer, 0, &ImageTune{MinDot: MinDotRemove})
	if err != nil || blackShare(plain) == 0 || blackShare(cleaned) != 0 {
		t.Errorf("remove: %v -> %v (%v)", blackShare(plain), blackShare(cleaned), err)
	}
	grown, _ := TuneAndDither(g, 64, 64, DitherBayer, 0, &ImageTune{MinDot: MinDotGrow})
	if blackShare(grown) < 3.5*blackShare(plain) {
		t.Errorf("grow: %v -> %v", blackShare(plain), blackShare(grown))
	}
}

func maxWindowShare(b []bool, w, h int) float64 {
	best := 0.0
	for y := 0; y+maxBlackWindow <= h; y++ {
		for x := 0; x+maxBlackWindow <= w; x++ {
			n := 0
			for yy := y; yy < y+maxBlackWindow; yy++ {
				for xx := x; xx < x+maxBlackWindow; xx++ {
					if b[yy*w+xx] {
						n++
					}
				}
			}
			best = max(best, float64(n)/float64(maxBlackWindow*maxBlackWindow))
		}
	}
	return best
}

func TestMaxBlackCapsCoverage(t *testing.T) {
	const w, h = 160, 160
	solid := uniform(w, h, 0)
	for _, limit := range []int{60, 40, 25} {
		out, err := TuneAndDither(solid, w, h, DitherBayer, 0, &ImageTune{MaxBlack: limit})
		if err != nil {
			t.Fatal(err)
		}
		if m := maxWindowShare(out, w, h); m > float64(limit)/100 {
			t.Errorf("max_black %d: a window holds %.3f", limit, m)
		}
		if blackShare(out) == 0 {
			t.Errorf("max_black %d removed everything", limit)
		}
	}
	// below the limit nothing changes; and thin lines are left alone
	line := uniform(w, h, 255)
	for x := 0; x < w; x++ {
		line[80*w+x] = 0
	}
	a := mustDither(t, line, w, h, DitherBayer)
	b, _ := TuneAndDither(line, w, h, DitherBayer, 0, &ImageTune{MaxBlack: 20})
	if !equalBools(a, b) {
		t.Error("a thin line was thinned")
	}
}

func TestTuneValidation(t *testing.T) {
	bad := map[string]ImageTune{
		"brightness": {Brightness: 101}, "contrast": {Contrast: -101}, "gamma low": {Gamma: 0.1}, "gamma high": {Gamma: 6},
		"gamma nan": {Gamma: math.NaN()}, "sharpen": {Sharpen: 3.5}, "sharpen negative": {Sharpen: -1},
		"background": {BackgroundLevel: 256}, "method": {Method: "nope"}, "min_dot": {MinDot: "bigger"},
		"max_black": {MaxBlack: 101}, "level": {Level: 300}, "curve": {Curve: "a\x01b"},
	}
	for name, tn := range bad {
		if err := tn.Validate(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	ok := ImageTune{AutoLevels: true, Brightness: 100, Contrast: -100, Gamma: 5, Sharpen: 3, Method: DitherBlueNoise, MinDot: "grow", MaxBlack: 100, CellSize: 12}
	if err := ok.Validate(); err != nil {
		t.Error(err)
	}
	var nilTune *ImageTune
	if nilTune.Validate() != nil || !nilTune.IsZero() {
		t.Error("nil tune")
	}
	// elements
	el := Element{Type: ElImage, Data: "x", Tune: &ImageTune{Brightness: 500}}
	if err := ValidateElement(el); err == nil {
		t.Error("an element with a bad tune must be refused")
	}
	if err := ValidateElement(Element{Type: ElText, Text: "x", Tune: &ImageTune{}}); err == nil {
		t.Error("a tune on a text element must be refused")
	}
	if err := ValidateElement(Element{Type: ElImage, Data: "x", Dither: DitherAtkinson, Tune: &ImageTune{Gamma: 1.2}}); err != nil {
		t.Error(err)
	}
}

func TestTunedImageElement(t *testing.T) {
	// a light picture on a white background: remove_background + invert make it print
	img := image.NewGray(image.Rect(0, 0, 40, 40))
	for i := range img.Pix {
		img.Pix[i] = 235
	}
	for y := 10; y < 30; y++ {
		for x := 10; x < 30; x++ {
			img.SetGray(x, y, color.Gray{40})
		}
	}
	var buf bytes.Buffer
	png.Encode(&buf, img)
	e := Element{Type: ElImage, Data: base64Of(buf.Bytes()), Dither: DitherBayer, Fit: "cover"}
	before, plain, err := PreviewImage(e, 80, 80)
	if err != nil || len(before) != 80*80 {
		t.Fatal(err)
	}
	e.Tune = &ImageTune{RemoveBackground: true, BackgroundLevel: 200}
	_, cleaned, err := PreviewImage(e, 80, 80)
	if err != nil {
		t.Fatal(err)
	}
	count := func(b *p1.Bitmap) int {
		n := 0
		for y := 0; y < b.H; y++ {
			for x := 0; x < b.W; x++ {
				if b.Black(x, y) {
					n++
				}
			}
		}
		return n
	}
	if count(plain) <= count(cleaned) || count(cleaned) == 0 {
		t.Errorf("remove background: %d dots without, %d with", count(plain), count(cleaned))
	}
	// the corner (background) is white after the cleanup
	if cleaned.Black(1, 1) || cleaned.Black(78, 78) {
		t.Error("the background is not white")
	}
	// a curve that is not installed is reported
	e.Tune = &ImageTune{Curve: "missing"}
	if _, _, err := PreviewImage(e, 80, 80); err == nil {
		t.Error("an unknown curve must be an error")
	}
}
