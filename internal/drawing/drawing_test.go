package drawing

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"p1labelstudio/internal/p1"
)

func useTemp(t *testing.T) {
	t.Helper()
	old := p1.DataDir
	p1.DataDir = t.TempDir()
	t.Cleanup(func() { p1.DataDir = old })
}

func rampPNG(t *testing.T, w, h int) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := uint8(x * 255 / (w - 1))
			img.Set(x, y, color.RGBA{v, v, v, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	g, err := DecodePNG("data:image/png;base64," + b64(buf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	url, _ := DataURL(g)
	return url
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func TestDecodeAndEncodeKeepGray(t *testing.T) {
	url := rampPNG(t, 16, 4)
	g, err := DecodePNG(url)
	if err != nil || g.W != 16 || g.H != 4 || g.Pix[0] != 0 || g.Pix[15] != 255 || g.Pix[8] < 120 || g.Pix[8] > 140 {
		t.Fatalf("%+v %v", g, err)
	}
	raw, _ := EncodePNG(g)
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.ColorModel != color.GrayModel {
		t.Errorf("not an 8-bit grayscale PNG: %v %v", cfg.ColorModel, err)
	}
	for _, bad := range []string{"", "data:image/png;base64,!!!", "data:image/png;base64,AAAA"} {
		if _, err := DecodePNG(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestTransparentCountsAsWhite(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	img.SetNRGBA(1, 0, color.NRGBA{0, 0, 0, 255})
	g, err := FromImage(img)
	if err != nil || g.Pix[0] != 255 || g.Pix[1] != 0 {
		t.Errorf("%v %v", g.Pix, err)
	}
}

func TestSaveLoadListDelete(t *testing.T) {
	useTemp(t)
	g := Gray{W: 3, H: 2, Pix: []uint8{0, 36, 73, 109, 146, 255}}
	info, err := Save("My draw/ing", g, false)
	if err != nil || info.File != "My draw_ing.png" || info.W != 3 {
		t.Fatalf("%+v %v", info, err)
	}
	if _, err := Save("My draw/ing", g, false); !errors.Is(err, ErrExists) {
		t.Errorf("overwrite without confirmation: %v", err)
	}
	g.Pix[0] = 7
	if _, err := Save("My draw/ing", g, true); err != nil {
		t.Fatal(err)
	}
	got, err := Load(info.File)
	if err != nil || got.W != 3 || got.Pix[0] != 7 || got.Pix[5] != 255 {
		t.Fatalf("%+v %v", got, err)
	}
	if l := List(); len(l) != 1 || l[0].Name != "My draw_ing" || l[0].H != 2 {
		t.Errorf("%+v", l)
	}
	if err := Delete(info.File); err != nil || len(List()) != 0 {
		t.Errorf("delete: %v", err)
	}
	if _, err := Load(info.File); err == nil {
		t.Error("loaded a deleted drawing")
	}
}

func TestFileNamesAreChecked(t *testing.T) {
	useTemp(t)
	for _, f := range []string{"", "../x.png", `a\b.png`, "a/b.png", "x.txt", ".hidden.png", "C:x.png"} {
		if _, err := FileOf(f); err == nil {
			t.Errorf("%q accepted", f)
		}
	}
	os.MkdirAll(Dir(), 0o755)
	if p, err := FileOf("ok.png"); err != nil || filepath.Dir(p) != Dir() {
		t.Errorf("%q %v", p, err)
	}
	for _, n := range []string{"", "   ", "...", strings.Repeat("x", 61)} {
		if _, err := SafeName(n); err == nil {
			t.Errorf("name %q accepted", n)
		}
	}
	if n, err := SafeName(" a:b*c "); err != nil || n != "a_b_c" {
		t.Errorf("%q %v", n, err)
	}
}
