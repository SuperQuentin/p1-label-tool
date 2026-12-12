package templates_test

import (
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/oned"
	zxqr "github.com/makiuchi-d/gozxing/qrcode"

	"p1labelstudio/internal/labeltypes"
	"p1labelstudio/internal/p1"
	"p1labelstudio/internal/render"
	"p1labelstudio/internal/templates"
)

func useTempData(t *testing.T) {
	t.Helper()
	old := p1.DataDir
	p1.DataDir = t.TempDir()
	t.Cleanup(func() { p1.DataDir = old })
}

func img(b *p1.Bitmap) image.Image {
	g := image.NewGray(image.Rect(0, 0, b.W, b.H))
	for y := 0; y < b.H; y++ {
		for x := 0; x < b.W; x++ {
			v := uint8(255)
			if b.Black(x, y) {
				v = 0
			}
			g.SetGray(x, y, color.Gray{Y: v})
		}
	}
	return g
}

func decodeWith(t *testing.T, r gozxing.Reader, b *p1.Bitmap) string {
	t.Helper()
	bin, err := gozxing.NewBinaryBitmap(gozxing.NewHybridBinarizer(gozxing.NewLuminanceSourceFromImage(img(b))))
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.Decode(bin, map[gozxing.DecodeHintType]interface{}{gozxing.DecodeHintType_TRY_HARDER: true})
	if err != nil {
		t.Fatalf("does not decode: %v", err)
	}
	return res.GetText()
}

func one(e render.Element) templates.Template {
	return templates.Template{Name: "t", Elements: []render.Element{e}}
}

func dim(v float64) render.Dim { return render.Dim{V: v} }

func render1(t *testing.T, e render.Element, f map[string]string) (*p1.Bitmap, error) {
	t.Helper()
	return templates.RenderTemplate(one(e), templates.Values{Fields: f, Counter: 1}, p1.DefaultSettings())
}

func ptr(v int) *int { return &v }

// ---- placeholders ----------------------------------------------------------------

func TestPlaceholderSubstitution(t *testing.T) {
	now := time.Date(2026, 12, 12, 9, 5, 0, 0, time.UTC)
	tpl := one(render.Element{Type: "text", Text: "{name}|{date}|{date:2006-01-02}|{time}|{time:15h04}|{counter}|{counter:0001}|{csv:Col A}|{{x}}"})
	elems, err := templates.Resolve(tpl, templates.Values{
		Fields: map[string]string{"name": "Box", "csv:Col A": "7"}, Now: now, Counter: 42})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := elems[0].Text, "Box|12.12.2026|2026-12-12|09:05|09h05|42|0042|7|{x}"; got != want {
		t.Errorf("got %q want %q", got, want)
	}
	keys := []string{}
	for _, f := range templates.Placeholders(tpl) {
		keys = append(keys, f.Kind+":"+f.Key)
	}
	if got := strings.Join(keys, ","); got != "text:name,date:date,date:date,time:time,time:time,counter:counter,counter:counter,csv:csv:Col A" {
		t.Errorf("fields %s", got)
	}
	if ff := templates.FormFields(tpl); len(ff) != 2 || ff[0].Key != "name" || ff[1].Key != "csv:Col A" {
		t.Errorf("form fields %+v", ff)
	}
}

func TestPlaceholderErrors(t *testing.T) {
	v := templates.Values{Fields: map[string]string{"a": "1"}, Counter: 1}
	syntax := map[string]string{
		"{a b}":       "Unknown placeholder {a b}",
		"{a:x}":       "Unknown placeholder {a:x}",
		"{}":          "Unknown placeholder {}",
		"{counter:x}": "counter format",
		"{csv:}":      "name the CSV column",
		"{csv}":       "name the CSV column",
		"{a":          "Unclosed placeholder",
		"a}":          "Stray }",
	}
	for text, want := range syntax {
		_, err := templates.Resolve(one(render.Element{Type: "text", Text: text}), v)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want %q", text, err, want)
		}
		// syntax errors are found when the template is validated, before any value is known
		if err := templates.Validate(one(render.Element{Type: "text", Text: text})); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("validate %q: %v", text, err)
		}
	}
	for text, want := range map[string]string{"{missing}": "field {missing} has no value", "{csv:Nope}": `CSV column "Nope"`} {
		if _, err := templates.Resolve(one(render.Element{Type: "text", Text: text}), v); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want %q", text, err, want)
		}
		if err := templates.Validate(one(render.Element{Type: "text", Text: text})); err != nil {
			t.Errorf("%q: valid template rejected: %v", text, err)
		}
	}
	if _, err := templates.Resolve(one(render.Element{Type: "text", Text: "{counter}"}), templates.Values{}); err == nil {
		t.Error("counter without value accepted")
	}
}

func TestCounterPersistence(t *testing.T) {
	useTempData(t)
	if n, err := templates.NextCounter("a"); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	if err := templates.CommitCounter("a", 3); err != nil {
		t.Fatal(err)
	}
	if err := templates.CommitCounter("b", 9); err != nil {
		t.Fatal(err)
	}
	if err := templates.CommitCounter("a", 2); err != nil { // never goes back
		t.Fatal(err)
	}
	for name, want := range map[string]int{"a": 4, "b": 10, "c": 1} {
		if n, _ := templates.NextCounter(name); n != want {
			t.Errorf("%s: next %d, want %d", name, n, want)
		}
	}
	var m map[string]int
	raw, _ := os.ReadFile(templates.CountersPath())
	if json.Unmarshal(raw, &m) != nil || m["a"] != 3 || m["b"] != 9 {
		t.Errorf("file %s", raw)
	}
	os.WriteFile(templates.CountersPath(), []byte("{nope"), 0o644)
	if _, err := templates.NextCounter("a"); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Errorf("damaged file: %v", err)
	}
}

// ---- payload helpers ---------------------------------------------------------------

func TestWiFiPayload(t *testing.T) {
	got, err := templates.WiFi(`My;Net:"1",\x`, `p;a:s,s"w\o`, "WPA2", true)
	want := `WIFI:T:WPA;S:My\;Net\:\"1\"\,\\x;P:p\;a\:s\,s\"w\\o;H:true;;`
	if err != nil || got != want {
		t.Errorf("got %q (%v)\nwant %q", got, err, want)
	}
	if got, _ := templates.WiFi("Home", "secret", "WPA", false); got != "WIFI:T:WPA;S:Home;P:secret;H:false;;" {
		t.Errorf("plain: %q", got)
	}
	if got, _ := templates.WiFi("Guest", "", "WPA", false); got != "WIFI:T:nopass;S:Guest;H:false;;" {
		t.Errorf("open: %q", got)
	}
	if got, _ := templates.WiFi("Old", "k", "wep", false); got != "WIFI:T:WEP;S:Old;P:k;H:false;;" {
		t.Errorf("wep: %q", got)
	}
	if _, err := templates.WiFi("", "x", "WPA", false); err == nil {
		t.Error("empty ssid accepted")
	}
	if _, err := templates.WiFi("x", "x", "rot13", false); err == nil {
		t.Error("bad security accepted")
	}
}

func TestVCardMailtoSMS(t *testing.T) {
	v, err := templates.VCard("Anna, Maria Muller", "Acme; Inc, Ltd", "+41 79 000 00 00", "a@b.ch", "https://b.ch/a,b")
	want := "BEGIN:VCARD\r\nVERSION:3.0\r\nN:Muller;Anna\\, Maria;;;\r\nFN:Anna\\, Maria Muller\r\nORG:Acme\\; Inc\\, Ltd\r\nTEL:+41 79 000 00 00\r\nEMAIL:a@b.ch\r\nURL:https://b.ch/a,b\r\nEND:VCARD"
	if err != nil || v != want {
		t.Errorf("vcard %q (%v)", v, err)
	}
	if v, _ := templates.VCard("Solo", "", "", "", ""); v != "BEGIN:VCARD\r\nVERSION:3.0\r\nN:Solo;;;;\r\nFN:Solo\r\nEND:VCARD" {
		t.Errorf("minimal vcard %q", v)
	}
	if v, _ := templates.VCard(`a\b`, "x\ny", "", "", ""); !strings.Contains(v, `FN:a\\b`) || !strings.Contains(v, `ORG:x\ny`) {
		t.Errorf("escapes %q", v)
	}
	if _, err := templates.VCard("", "x", "", "", ""); err == nil {
		t.Error("nameless vcard accepted")
	}
	m, err := templates.Mailto("a@b.ch, c@d.ch", "Hi there & more", "Line 1\nLine 2 100%")
	if err != nil || m != "mailto:a@b.ch,c@d.ch?subject=Hi%20there%20%26%20more&body=Line%201%0D%0ALine%202%20100%25" {
		t.Errorf("mailto %q (%v)", m, err)
	}
	if m, _ := templates.Mailto("a@b.ch", "", ""); m != "mailto:a@b.ch" {
		t.Errorf("bare mailto %q", m)
	}
	if s, _ := templates.SMS("+41 79 1", "Hello: you"); s != "SMSTO:+41791:Hello: you" {
		t.Errorf("sms %q", s)
	}
	if _, err := templates.SMS(" ", "x"); err == nil {
		t.Error("numberless sms accepted")
	}
	if _, err := templates.BuildPayload("fax", nil); err == nil {
		t.Error("unknown kind accepted")
	}
}

// ---- elements ------------------------------------------------------------------------

func TestQRElementDecodes(t *testing.T) {
	e := render.Element{Type: "qr", Data: "https://example.com/{x}", X: dim(2), W: dim(30), H: dim(30)}
	if _, err := render1(t, e, nil); err == nil || !strings.Contains(err.Error(), "no value") {
		t.Fatalf("placeholder without value: %v", err)
	}
	for _, ecc := range []string{"", "L", "M", "Q", "H"} {
		e.ECC = ecc
		b, err := render1(t, e, map[string]string{"x": "abc"})
		if err != nil {
			t.Fatal(err)
		}
		if got := decodeWith(t, zxqr.NewQRCodeReader(), b); got != "https://example.com/abc" {
			t.Errorf("ecc %s: decoded %q", ecc, got)
		}
	}
	if _, err := render1(t, render.Element{Type: "qr", Data: "x", ECC: "Z"}, nil); err == nil {
		t.Error("bad ecc accepted")
	}
	// too long for a small box
	_, err := render1(t, render.Element{Type: "qr", Data: strings.Repeat("0123456789", 20), W: dim(10), H: dim(10)}, nil)
	if !errors.Is(err, render.ErrTooLong) {
		t.Errorf("small box: %v", err)
	}
}

// runs returns the lengths of the alternating black/white runs of row y between x0 and x1.
func runs(b *p1.Bitmap, y, x0, x1 int) []int {
	var out []int
	cur, n := b.Black(x0, y), 0
	for x := x0; x < x1; x++ {
		if b.Black(x, y) == cur {
			n++
			continue
		}
		out = append(out, n)
		cur, n = b.Black(x, y), 1
	}
	return append(out, n)
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

func TestBarcodeWholeDotModulesAndDecode(t *testing.T) {
	cases := []struct {
		kind, data, want string
		reader           gozxing.Reader
		box              float64 // mm
	}{
		{"code128", "ABC-123", "ABC-123", oned.NewCode128Reader(), 40},
		{"code128", "Hello 42", "Hello 42", oned.NewCode128Reader(), 44},
		{"ean13", "5901234123457", "5901234123457", oned.NewEAN13Reader(), 40},
		{"ean13", "590123412345", "5901234123457", oned.NewEAN13Reader(), 44}, // check digit added
	}
	for _, c := range cases {
		e := render.Element{Type: "barcode", Kind: c.kind, Data: c.data, W: dim(c.box), H: dim(20), HideText: true}
		b, err := render1(t, e, nil)
		if err != nil {
			t.Fatalf("%s: %v", c.data, err)
		}
		if got := decodeWith(t, c.reader, b); got != c.want {
			t.Errorf("%s: decoded %q", c.data, got)
		}
		mods, _, _ := render.BarcodeModules(c.kind, c.data)
		// the bars start at the top of the content area (margin 16 dots); every run of the
		// symbol is a whole number of dots and the narrow module is at least 2 dots
		r := runs(b, 16+4, 16, 16+int(c.box*8))
		g := 0
		for _, n := range r[1 : len(r)-1] { // without the white quiet zones around the symbol
			g = gcd(g, n)
		}
		wantScale := int(c.box*8) / (len(mods) + 20)
		if wantScale < 2 {
			wantScale = int(c.box*8) / (len(mods) + 10)
		}
		if g < 2 || g != wantScale {
			t.Errorf("%s: narrow module is %d dots, want %d (at least 2)", c.data, g, wantScale)
		}
		sum := 0
		for _, n := range r[1 : len(r)-1] {
			sum += n
		}
		if sum != len(mods)*g {
			t.Errorf("%s: symbol is %d dots wide, want %d modules x %d", c.data, sum, len(mods), g)
		}
		if r[0] < 5*g || r[len(r)-1] < 5*g {
			t.Errorf("%s: quiet zones %d and %d dots for %d dot modules", c.data, r[0], r[len(r)-1], g)
		}
	}
	// the human-readable text under the bars does not disturb decoding
	b, err := render1(t, render.Element{Type: "barcode", Data: "ABC-123", W: dim(40), H: dim(20)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeWith(t, oned.NewCode128Reader(), b); got != "ABC-123" {
		t.Errorf("with text: %q", got)
	}
	_, _, _, yTop := bbox(b)
	bNo, _ := render1(t, render.Element{Type: "barcode", Data: "ABC-123", W: dim(40), H: dim(20), HideText: true}, nil)
	if _, _, _, yNo := bbox(bNo); yTop <= yNo-1 && yTop == yNo {
		t.Error("the text added no ink")
	}
}

func TestBarcodeErrors(t *testing.T) {
	long := render.Element{Type: "barcode", Data: strings.Repeat("A", 40), W: dim(30), H: dim(20)}
	if _, err := render1(t, long, nil); !errors.Is(err, render.ErrBarcodeTooLong) || !strings.Contains(err.Error(), "barcode too long for its box") {
		t.Errorf("long: %v", err)
	}
	for _, d := range []string{"12345", "12345678901234", "59012341234ab"} {
		if _, err := render1(t, render.Element{Type: "barcode", Kind: "ean13", Data: d}, nil); err == nil {
			t.Errorf("ean13 %q accepted", d)
		}
	}
	if _, err := render1(t, render.Element{Type: "barcode", Kind: "ean13", Data: "5901234123450"}, nil); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Errorf("bad check digit: %v", err)
	}
	if _, err := render1(t, render.Element{Type: "barcode", Data: "é"}, nil); err == nil {
		t.Error("non-ASCII code 128 accepted")
	}
	if _, err := render1(t, render.Element{Type: "barcode", Data: "AB", W: dim(40), H: dim(1)}, nil); err == nil {
		t.Error("tiny box accepted")
	}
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

func blackRatio(b *p1.Bitmap, x0, y0, x1, y1 int) float64 {
	n := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if b.Black(x, y) {
				n++
			}
		}
	}
	return float64(n) / float64((x1-x0)*(y1-y0))
}

func TestTextElement(t *testing.T) {
	b, err := render1(t, render.Element{Type: "text", Text: "Hello {n}", Size: 40, Bold: true, Align: "right", W: dim(30), H: dim(8)},
		map[string]string{"n": "world"})
	if err != nil {
		t.Fatal(err)
	}
	x0, y0, x1, y1 := bbox(b)
	if x1 < 0 || x1 > 16+30*8 || y1 > 16+8*8 || x0 < 16 || y0 < 16 {
		t.Errorf("text escapes its box: %d,%d-%d,%d", x0, y0, x1, y1)
	}
	if 16+30*8-x1 > 12 {
		t.Errorf("right aligned text ends %d dots from the right edge", 16+30*8-x1)
	}
	// without shrink a long text is clipped to its box; with shrink it fits or is an error
	long := render.Element{Type: "text", Text: strings.Repeat("W", 30), Size: 60, W: dim(30), H: dim(10)}
	b, _ = render1(t, long, nil)
	if _, _, x1, _ := bbox(b); x1 >= 16+30*8 {
		t.Error("unshrunk text leaves its box")
	}
	long.Shrink = true
	if _, err := render1(t, long, nil); err == nil || !strings.Contains(err.Error(), "does not fit") {
		t.Errorf("hopeless text: %v", err)
	}
	long.Text = "Wide text here"
	if _, err := render1(t, long, nil); err != nil {
		t.Errorf("shrinkable text: %v", err)
	}
	// wrap and max lines
	w := render.Element{Type: "text", Text: "one two three four five six seven eight nine ten", Size: 24, Wrap: true, W: dim(20), H: dim(40)}
	b, _ = render1(t, w, nil)
	_, _, _, yAll := bbox(b)
	w.MaxLines = 2
	b, _ = render1(t, w, nil)
	_, _, _, y2 := bbox(b)
	if y2 >= yAll || y2 > 16+2*29+6 {
		t.Errorf("max_lines 2: ink down to %d, unlimited %d", y2, yAll)
	}
}

func TestLineAndRect(t *testing.T) {
	b, err := render1(t, render.Element{Type: "line", X: dim(1), Y: dim(1), W: dim(10), Stroke: 3}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if x0, y0, x1, y1 := bbox(b); x0 != 16+8 || x1 != 16+8+80+2 || y0 != 16+8 || y1 != 16+8+2 {
		t.Errorf("line %d,%d-%d,%d", x0, y0, x1, y1)
	}
	b, _ = render1(t, render.Element{Type: "rect", W: dim(10), H: dim(10), Stroke: 4}, nil)
	if !b.Black(16, 16) || !b.Black(16+79, 16+79) || b.Black(16+10, 16+10) {
		t.Error("rect outline wrong")
	}
	b, _ = render1(t, render.Element{Type: "rect", W: dim(10), H: dim(10), Filled: true}, nil)
	if r := blackRatio(b, 16, 16, 96, 96); r != 1 {
		t.Errorf("filled rect ratio %v", r)
	}
	b, _ = render1(t, render.Element{Type: "rect", W: dim(10), H: dim(10), Gray: ptr(128)}, nil)
	if r := blackRatio(b, 16, 16, 96, 96); math.Abs(r-0.5) > 0.02 {
		t.Errorf("gray 128 rect ratio %v", r)
	}
	b, _ = render1(t, render.Element{Type: "rect", W: dim(10), H: dim(10), Gray: ptr(255)}, nil)
	if x0, _, _, _ := bbox(b); x0 != b.W {
		t.Error("white rect has ink")
	}
}

func TestDithering(t *testing.T) {
	for _, method := range []string{"bayer", "floyd"} {
		for _, v := range []uint8{64, 128, 200} {
			gray := make([]uint8, 100*100)
			for i := range gray {
				gray[i] = v
			}
			out, err := render.Dither(gray, 100, 100, method, 0)
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			for _, b := range out {
				if b {
					n++
				}
			}
			want := 1 - float64(v)/255
			if got := float64(n) / float64(len(out)); math.Abs(got-want) > 0.02 {
				t.Errorf("%s gray %d: black ratio %.3f, want %.3f", method, v, got, want)
			}
		}
		for _, v := range []uint8{0, 255} {
			gray := make([]uint8, 64*64)
			for i := range gray {
				gray[i] = v
			}
			out, _ := render.Dither(gray, 64, 64, method, 0)
			for _, b := range out {
				if b != (v == 0) {
					t.Fatalf("%s: uniform %d gave a %v dot", method, v, b)
				}
			}
		}
	}
	out, _ := render.Dither([]uint8{10, 127, 128, 250}, 4, 1, "threshold", 128)
	if !out[0] || !out[1] || out[2] || out[3] {
		t.Errorf("threshold %v", out)
	}
	if _, err := render.Dither(nil, 0, 0, "magic", 0); err == nil {
		t.Error("unknown method accepted")
	}
}

func pngData(t *testing.T, c color.NRGBA, w, h int) string {
	t.Helper()
	m := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			m.SetNRGBA(x, y, c)
		}
	}
	return encodePNG(t, m)
}

func TestImageElement(t *testing.T) {
	// a uniform 50% gray picture covers the box and dithers to half black
	gray := pngData(t, color.NRGBA{128, 128, 128, 255}, 40, 40)
	for _, d := range []string{"", "bayer", "floyd"} {
		b, err := render1(t, render.Element{Type: "image", Data: gray, Dither: d, Fit: "cover", W: dim(10), H: dim(10)}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if r := blackRatio(b, 16, 16, 96, 96); math.Abs(r-0.5) > 0.02 {
			t.Errorf("dither %q: ratio %.3f", d, r)
		}
	}
	// contain keeps the aspect ratio and leaves the rest white
	black := pngData(t, color.NRGBA{0, 0, 0, 255}, 40, 20)
	b, err := render1(t, render.Element{Type: "image", Data: "data:image/png;base64," + black, Dither: "threshold", W: dim(10), H: dim(10)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if x0, y0, x1, y1 := bbox(b); x1-x0 != 79 || y1-y0 != 39 || x0 != 16 || y0 != 16+20 {
		t.Errorf("contain: %d,%d-%d,%d", x0, y0, x1, y1)
	}
	// cover fills the whole box
	b, _ = render1(t, render.Element{Type: "image", Data: black, Fit: "cover", Dither: "threshold", W: dim(10), H: dim(10)}, nil)
	if r := blackRatio(b, 16, 16, 96, 96); r != 1 {
		t.Errorf("cover ratio %v", r)
	}
	// transparency prints white; luminance weighs green more than blue
	clear := pngData(t, color.NRGBA{0, 0, 0, 0}, 8, 8)
	b, _ = render1(t, render.Element{Type: "image", Data: clear, Dither: "threshold", W: dim(5), H: dim(5)}, nil)
	if x0, _, _, _ := bbox(b); x0 != b.W {
		t.Error("transparent image printed ink")
	}
	blue := pngData(t, color.NRGBA{0, 0, 255, 255}, 8, 8)
	green := pngData(t, color.NRGBA{0, 255, 0, 255}, 8, 8)
	bb, _ := render1(t, render.Element{Type: "image", Data: blue, Dither: "threshold", W: dim(5), H: dim(5)}, nil)
	bg, _ := render1(t, render.Element{Type: "image", Data: green, Dither: "threshold", W: dim(5), H: dim(5)}, nil)
	if blackRatio(bb, 16, 16, 56, 56) != 1 || blackRatio(bg, 16, 16, 56, 56) != 0 {
		t.Error("blue should print black and green white at threshold 128")
	}
	// a file path works too; bad data is an error
	path := filepath.Join(t.TempDir(), "p.png")
	os.WriteFile(path, mustDecode(t, black), 0o644)
	if _, err := render1(t, render.Element{Type: "image", Path: path, W: dim(5), H: dim(5)}, nil); err != nil {
		t.Error(err)
	}
	if _, err := render1(t, render.Element{Type: "image", Data: "!!!"}, nil); err == nil {
		t.Error("bad base64 accepted")
	}
	if _, err := render1(t, render.Element{Type: "image", Path: filepath.Join(t.TempDir(), "none.png")}, nil); err == nil {
		t.Error("missing file accepted")
	}
	if err := templates.Validate(one(render.Element{Type: "image"})); err == nil {
		t.Error("image without source accepted")
	}
}

// ---- validation and the catalog -----------------------------------------------------

func TestValidation(t *testing.T) {
	good := render.Element{Type: "text", Text: "x"}
	for name, tpl := range map[string]templates.Template{
		"no name":      {Elements: []render.Element{good}},
		"no elements":  {Name: "x"},
		"unknown type": one(render.Element{Type: "star"}),
		"classic+more": {Name: "x", Elements: []render.Element{{Type: "classic", Data: "{qr}"}, good}},
		"qr no data":   one(render.Element{Type: "qr"}),
		"bad align":    one(render.Element{Type: "text", Align: "diagonal"}),
		"neg size":     one(render.Element{Type: "text", X: dim(-1)}),
		"bad kind":     one(render.Element{Type: "barcode", Kind: "qr", Data: "x"}),
		"bad payload":  one(render.Element{Type: "qr", Payload: &render.Payload{Kind: "fax"}}),
		"bad param":    one(render.Element{Type: "qr", Payload: &render.Payload{Kind: "wifi", Params: map[string]string{"color": "x"}}}),
		"bad dither":   one(render.Element{Type: "image", Path: "x", Dither: "magic"}),
		"bad gray":     one(render.Element{Type: "rect", Gray: ptr(300)}),
	} {
		if err := templates.Validate(tpl); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := templates.Validate(one(good)); err != nil {
		t.Error(err)
	}
	// Parse rejects unknown keys and trailing data
	for _, raw := range []string{`{"name":"x","elements":[{"type":"text","txt":"a"}]}`, `{"name":"x","elements":[]} {}`, `[]`, `{`} {
		if _, err := templates.Parse([]byte(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	tpl, err := templates.Parse([]byte(`{"name":"x","elements":[{"type":"text","text":"a","x":"10%","y":"2.5mm","w":12,"h":"50%"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	e := tpl.Elements[0]
	if !e.X.Pct || e.X.V != 10 || e.Y.Pct || e.Y.V != 2.5 || e.W.V != 12 || !e.H.Pct {
		t.Errorf("dims %+v", e)
	}
	raw, _ := json.Marshal(tpl)
	if !strings.Contains(string(raw), `"x":"10%"`) || strings.Contains(string(raw), `"data"`) {
		t.Errorf("marshal %s", raw)
	}
}

func TestBuiltinsAndUserTemplates(t *testing.T) {
	useTempData(t)
	c := templates.Load()
	if len(c.Errors) != 0 {
		t.Fatalf("built-in errors %+v", c.Errors)
	}
	var names []string
	for _, e := range c.Entries {
		if !e.Builtin {
			t.Errorf("%s not builtin", e.Name)
		}
		names = append(names, e.Name)
	}
	if got := strings.Join(names, "|"); got != "classic|QR left + text right|asset tag|barcode product (Code 128)|barcode product (EAN-13)|box contents|Wi-Fi|gray calibration" {
		t.Errorf("names %s", got)
	}
	dir := templates.UserDir()
	os.MkdirAll(dir, 0o755)
	write := func(name, body string) { os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644) }
	write("a-good.json", `{"name":"mine","elements":[{"type":"text","text":"{who}","size":30}]}`)
	write("b-bad.json", `{"name":"broken","elements":[{"type":"text","text":"{who"}]}`)
	write("c-dup.json", `{"name":"classic","elements":[{"type":"text","text":"x"}]}`)
	write("d-junk.json", `not json`)
	write("e-bom.json", "\xef\xbb\xbf"+`{"name":"bom","elements":[{"type":"line","w":10}]}`)
	write("ignored.txt", `x`)
	c = templates.Load()
	if _, ok := c.Find("mine"); !ok {
		t.Error("user template missing")
	}
	if _, ok := c.Find("bom"); !ok {
		t.Error("BOM template missing")
	}
	if _, ok := c.Find("broken"); ok {
		t.Error("broken template listed")
	}
	if len(c.Errors) != 3 {
		t.Fatalf("errors %+v", c.Errors)
	}
	for i, want := range []string{"b-bad.json", "c-dup.json", "d-junk.json"} {
		if c.Errors[i].File != want || c.Errors[i].Error == "" {
			t.Errorf("error %d: %+v", i, c.Errors[i])
		}
	}
	if !strings.Contains(c.Errors[0].Error, "Unclosed placeholder") || !strings.Contains(c.Errors[1].Error, "already exists") {
		t.Errorf("messages %+v", c.Errors)
	}
	if f := templates.FormFields(templates.Classic()); len(f) != 2 || f[0].Key != "qr" || !f[0].Multiline || !f[0].QR || f[1].Key != "caption" || f[1].Multiline || f[0].Label == "qr" {
		t.Errorf("classic fields %+v", f)
	}
}

// sampleValues fills every form field of the template with its sample.
func sampleValues(tpl templates.Template) templates.Values {
	v := templates.Values{Fields: map[string]string{}, Counter: 7}
	for _, f := range templates.FormFields(tpl) {
		v.Fields[f.Key] = f.Sample
	}
	return v
}

func typeSettings(t *testing.T, id, orientation string) p1.Settings {
	t.Helper()
	ty, ok := labeltypes.ByID(id)
	if !ok {
		t.Fatalf("no type %s", id)
	}
	return labeltypes.Apply(ty, orientation, p1.DefaultSettings())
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

func TestClassicEqualsRenderShapedOnEveryType(t *testing.T) {
	all, err := labeltypes.All()
	if err != nil {
		t.Fatal(err)
	}
	classic := templates.Classic()
	cases := []struct{ qr, caption string }{{"P1", ""}, {"https://example.com/abc", "Shelf 12"}, {"  padded  ", "A rather long caption that must wrap onto lines"}}
	n := 0
	for _, ty := range all {
		for _, orient := range []string{"portrait", "landscape"} {
			for _, off := range []float64{0, 1.5} {
				s := labeltypes.Apply(ty, orient, p1.DefaultSettings())
				s.XOffsetMM = off
				for _, c := range cases {
					want, werr := render.RenderShaped(strings.TrimSpace(c.qr), c.caption, s, nil)
					got, gerr := templates.RenderTemplate(classic, templates.Values{Fields: map[string]string{"qr": c.qr, "caption": c.caption}}, s)
					if (werr == nil) != (gerr == nil) || (werr != nil && werr.Error() != gerr.Error()) {
						t.Fatalf("%s %s %q: error %v vs %v", ty.ID, orient, c.qr, werr, gerr)
					}
					if werr == nil && !same(want, got) {
						t.Fatalf("%s %s off %g %q: bitmaps differ", ty.ID, orient, off, c.qr)
					}
					n++
				}
			}
		}
	}
	if n < 150 {
		t.Errorf("only %d comparisons", n)
	}
}

// outside reports a black dot of the bitmap that lies off the label (the shape, or for
// cable labels the two faces).
func outside(s p1.Settings, b *p1.Bitmap) (int, int, bool) {
	for y := 0; y < b.H; y++ {
		for x := 0; x < b.W; x++ {
			if !b.Black(x, y) {
				continue
			}
			switch s.Shape {
			case "round":
				r := float64(min(b.W, b.H)) / 2
				dx, dy := float64(x)+.5-float64(b.W)/2, float64(y)+.5-float64(b.H)/2
				if dx*dx+dy*dy > r*r {
					return x, y, true
				}
			case "cable_flag":
				fw, body := int(s.FaceWMM*8), int(s.BodyMM*8)
				x0 := (b.W - 2*fw) / 2
				if x < x0 || x >= x0+2*fw || y >= body {
					return x, y, true
				}
			}
		}
	}
	return 0, 0, false
}

func TestBuiltinTemplatesOnRoundAndCableLabels(t *testing.T) {
	c := templates.Load()
	for _, id := range []string{"round-40", "round-50", "cable-30x45+50", "cable-40x60+60", "rect-50x60", "rrect-50x30", "round-20", "cable-20x30+35", "rect-20x10"} {
		strict := id != "round-20" && id != "cable-20x30+35" && id != "rect-20x10" // small labels may not fit every template
		for _, orient := range []string{"portrait", "landscape"} {
			s := typeSettings(t, id, orient)
			for _, e := range c.Entries {
				bm, err := templates.RenderTemplate(e.Template, sampleValues(e.Template), s)
				if err != nil {
					// a barcode or QR that needs more room than the label has is an honest error
					fits := errors.Is(err, render.ErrBarcodeTooLong) || errors.Is(err, render.ErrTooLong)
					if strict && !(fits && e.Name == "barcode product (EAN-13)") {
						t.Errorf("%s %s / %s: %v", id, orient, e.Name, err)
					}
					continue
				}
				if bm.W != s.PrintWDots() || bm.H != s.PrintHDots() {
					t.Errorf("%s / %s: bitmap %dx%d", id, e.Name, bm.W, bm.H)
				}
				if x, y, bad := outside(s, bm); bad {
					t.Errorf("%s %s / %s: ink outside the label at %d,%d", id, orient, e.Name, x, y)
				}
				if x0, _, _, _ := bbox(bm); x0 == bm.W {
					t.Errorf("%s %s / %s: blank label", id, orient, e.Name)
				}
			}
		}
	}
}

func TestCableBackFaceIsTurnedCopy(t *testing.T) {
	s := typeSettings(t, "cable-30x45+50", "portrait")
	tpl, _ := templates.Load().Find("barcode product (Code 128)")
	v := templates.Values{Fields: map[string]string{"name": "Cable 7", "code": "CAB-007", "price": "1.20"}}
	bm, err := templates.RenderTemplate(tpl, v, s)
	if err != nil {
		t.Fatal(err)
	}
	fw, body := int(s.FaceWMM*8), int(s.BodyMM*8)
	x0 := (bm.W - 2*fw) / 2
	for y := 0; y < body; y++ {
		for x := 0; x < fw; x++ {
			if bm.Black(x0+x, y) != bm.Black(x0+2*fw-1-x, body-1-y) {
				t.Fatalf("face B differs from face A turned 180 degrees at %d,%d", x, y)
			}
		}
	}
}

func TestBuiltinTemplatesDecode(t *testing.T) {
	c := templates.Load()
	s := typeSettings(t, "rect-50x60", "portrait")
	get := func(name string) templates.Template {
		tpl, ok := c.Find(name)
		if !ok {
			t.Fatal(name)
		}
		return tpl
	}
	b, err := templates.RenderTemplate(get("Wi-Fi"), templates.Values{Fields: map[string]string{"ssid": "Home;Net", "password": "pa:ss"}}, s)
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeWith(t, zxqr.NewQRCodeReader(), b); got != `WIFI:T:WPA;S:Home\;Net;P:pa\:ss;H:false;;` {
		t.Errorf("wifi %q", got)
	}
	b, err = templates.RenderTemplate(get("asset tag"), templates.Values{Fields: map[string]string{"id": "PC"}, Counter: 12}, s)
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeWith(t, zxqr.NewQRCodeReader(), b); got != "PC-0012" {
		t.Errorf("asset %q", got)
	}
	b, err = templates.RenderTemplate(get("barcode product (EAN-13)"), templates.Values{Fields: map[string]string{"name": "Tea", "code": "5901234123457", "price": "CHF 4.50"}}, s)
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeWith(t, oned.NewEAN13Reader(), b); got != "5901234123457" {
		t.Errorf("ean %q", got)
	}
	b, err = templates.RenderTemplate(get("barcode product (Code 128)"), templates.Values{Fields: map[string]string{"name": "Tea", "code": "TEA-0042", "price": "CHF 4.50"}}, s)
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeWith(t, oned.NewCode128Reader(), b); got != "TEA-0042" {
		t.Errorf("code128 %q", got)
	}
	b, err = templates.RenderTemplate(get("QR left + text right"), templates.Values{Fields: map[string]string{"qr": "hello", "text": "Server room"}}, typeSettings(t, "rect-50x30", "portrait"))
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeWith(t, zxqr.NewQRCodeReader(), b); got != "hello" {
		t.Errorf("qr-text %q", got)
	}
	// gray calibration: swatch i has black share i/7 (within dither granularity)
	b, err = templates.RenderTemplate(get("gray calibration"), templates.Values{}, s)
	if err != nil {
		t.Fatal(err)
	}
	cw, ch := b.W-32, b.H-32
	for i := 0; i < 8; i++ {
		y0 := 16 + int(float64(i)*12.5/100*float64(ch)+.5)
		sh := int(.11*float64(ch) + .5)
		w := int(.62*float64(cw) + .5)
		got := blackRatio(b, 16+4, y0+4, 16+w-4, y0+sh-4)
		if want := float64(i) / 7; math.Abs(got-want) > 0.05 {
			t.Errorf("swatch %d: black ratio %.2f, want %.2f", i, got, want)
		}
	}
}
