package calib

import (
	"math/rand"
	"testing"
	"time"

	"p1labelstudio/internal/p1"
	"p1labelstudio/internal/render"
)

func identityRatings() []int {
	r := make([]int, Patches)
	for i := range r {
		r[i] = i
	}
	return r
}

func TestIdentityRatingsGiveIdentityLUT(t *testing.T) {
	lut, err := LUTFromRatings(identityRatings())
	if err != nil {
		t.Fatal(err)
	}
	if lut != IdentityLUT() {
		t.Errorf("not the identity: %v", lut)
	}
}

func TestDarkPrinterLightensMidGrays(t *testing.T) {
	// every patch prints two steps darker than it should (white stays white)
	r := identityRatings()
	for i := 1; i < Patches; i++ {
		r[i] = min(Patches-1, i+2)
	}
	lut, err := LUTFromRatings(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []int{60, 100, 128, 170, 200} {
		if int(lut[v]) <= v {
			t.Errorf("lut[%d] = %d: a dark printer needs lighter input", v, lut[v])
		}
	}
	// and the other way round: a light printer darkens
	r = identityRatings()
	for i := 1; i < Patches-1; i++ {
		r[i] = max(0, i-2)
	}
	lut, _ = LUTFromRatings(r)
	if lut[128] >= 128 {
		t.Errorf("a light printer: lut[128] = %d", lut[128])
	}
}

func TestLUTMonotonicForAnyAnswers(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	for n := 0; n < 300; n++ {
		r := make([]int, Patches)
		for i := range r {
			r[i] = rng.Intn(Patches)
		}
		lut, err := LUTFromRatings(r)
		if err != nil {
			continue // all the same
		}
		for v := 1; v < 256; v++ {
			if lut[v] < lut[v-1] {
				t.Fatalf("answers %v: lut[%d]=%d < lut[%d]=%d", r, v, lut[v], v-1, lut[v-1])
			}
		}
	}
}

func TestLUTPoolsContradictingAnswers(t *testing.T) {
	// patches 7 and 8 are swapped: the pair is treated as one plateau, not as a jump
	r := identityRatings()
	r[7], r[8] = r[8], r[7]
	lut, err := LUTFromRatings(r)
	if err != nil {
		t.Fatal(err)
	}
	for v := 1; v < 256; v++ {
		if lut[v] < lut[v-1] {
			t.Fatalf("not monotonic at %d", v)
		}
	}
	if d := int(lut[128]) - 128; d < -20 || d > 20 {
		t.Errorf("a swapped pair moved the middle by %d", d)
	}
}

func TestLUTErrors(t *testing.T) {
	if _, err := LUTFromRatings([]int{1, 2, 3}); err == nil {
		t.Error("wrong count")
	}
	bad := identityRatings()
	bad[3] = 16
	if _, err := LUTFromRatings(bad); err == nil {
		t.Error("rating out of range")
	}
	same := make([]int, Patches)
	for i := range same {
		same[i] = 5
	}
	if _, err := LUTFromRatings(same); err == nil {
		t.Error("all patches alike must be refused")
	}
}

func withDataDir(t *testing.T) {
	t.Helper()
	old := p1.DataDir
	p1.DataDir = t.TempDir()
	oldLookup := render.CurveLookup
	t.Cleanup(func() { p1.DataDir = old; render.CurveLookup = oldLookup })
}

func TestCurvePersistence(t *testing.T) {
	withDataDir(t)
	s := p1.DefaultSettings()
	s.Density, s.Speed, s.Paper = 11, 4, "gap"
	r := identityRatings()
	r[8] = 10
	c, err := New("garage roll", r, s, render.DitherAtkinson, time.Date(2026, 12, 13, 9, 30, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if err := Save(c, false); err != nil {
		t.Fatal(err)
	}
	if err := Save(c, false); err != ErrExists {
		t.Errorf("a second save without overwrite: %v", err)
	}
	c2, _ := New("another", identityRatings(), s, "", time.Now())
	if err := Save(c2, false); err != nil {
		t.Fatal(err)
	}
	got, err := Get("garage roll")
	if err != nil {
		t.Fatal(err)
	}
	if got.Density != 11 || got.Speed != 4 || got.Method != render.DitherAtkinson || got.Paper != "gap" || got.Created != "2026-12-13 09:30" ||
		len(got.LUT) != 256 || len(got.Ratings) != 16 || got.Ratings[8] != 10 {
		t.Errorf("curve not kept as saved: %+v", got)
	}
	if list, _ := List(); len(list) != 2 || list[0].Name != "another" {
		t.Errorf("list: %+v", list)
	}
	// overwrite replaces
	c.Density = 3
	if err := Save(c, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := Get("garage roll"); got.Density != 3 {
		t.Error("overwrite did not replace")
	}
	// render uses it by name
	Install()
	out, err := (&render.ImageTune{Curve: "garage roll"}).Adjust([]uint8{0, 128, 255}, 3, 1)
	if err != nil || out[0] != uint8(got.LUT[0]) || out[1] != uint8(got.LUT[128]) || out[2] != uint8(got.LUT[255]) {
		t.Errorf("render did not apply the curve: %v (%v)", out, err)
	}
	if _, err := (&render.ImageTune{Curve: "gone"}).Adjust([]uint8{1}, 1, 1); err == nil {
		t.Error("an unknown curve must be an error")
	}
	if err := Delete("garage roll"); err != nil {
		t.Fatal(err)
	}
	if _, err := Get("garage roll"); err == nil {
		t.Error("deleted curve still there")
	}
	if err := Delete("garage roll"); err == nil {
		t.Error("deleting twice")
	}
	if list, _ := List(); len(list) != 1 {
		t.Errorf("list after delete: %+v", list)
	}
	for _, bad := range []string{"", " x", "x ", "a\nb"} {
		if err := Save(Curve{Name: bad, LUT: make([]int, 256)}, true); err == nil {
			t.Errorf("name %q accepted", bad)
		}
	}
}

func TestRampRenders(t *testing.T) {
	s := p1.DefaultSettings()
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
	var counts []int
	for _, m := range []string{"", render.DitherAtkinson, render.DitherHalftone, render.DitherBlueNoise} {
		bm, err := Ramp(s, &render.ImageTune{Method: m, Brightness: 50, Curve: "ignored"}, time.Now()) // the adjustments and the curve are dropped
		if err != nil {
			t.Fatalf("%q: %v", m, err)
		}
		if bm.W != s.PrintWDots() || bm.H != s.PrintHDots() {
			t.Errorf("size %d x %d", bm.W, bm.H)
		}
		counts = append(counts, count(bm))
	}
	if counts[0] == 0 || counts[0] == counts[1] && counts[1] == counts[2] {
		t.Errorf("counts %v", counts)
	}
	// landscape and other label types render too
	s.Orientation = "landscape"
	if _, err := Ramp(s, nil, time.Now()); err != nil {
		t.Error(err)
	}
	if _, err := Ramp(s, &render.ImageTune{Method: "nope"}, time.Now()); err == nil {
		t.Error("a bad method must be refused")
	}
}
