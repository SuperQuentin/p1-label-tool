package render_test

import (
	"image"
	"image/color"
	"strings"
	"testing"

	"github.com/makiuchi-d/gozxing"
	zxqr "github.com/makiuchi-d/gozxing/qrcode"

	"p1labelstudio/internal/p1"
	"p1labelstudio/internal/render"
)

// toImage draws the 1-bit label on a white canvas, 1 px per dot, black = ink.
func toImage(b *p1.Bitmap) image.Image {
	img := image.NewGray(image.Rect(0, 0, b.W, b.H))
	for y := 0; y < b.H; y++ {
		for x := 0; x < b.W; x++ {
			v := uint8(255)
			if b.Black(x, y) {
				v = 0
			}
			img.SetGray(x, y, color.Gray{Y: v})
		}
	}
	return img
}

// skip2/go-qrcode chooses its masks differently from Python's qrcode; this checks that
// the matrices still scan as the original text once drawn on the label.
func TestQRRoundTripDecodes(t *testing.T) {
	s := p1.DefaultSettings() // 50 x 60 mm
	cases := map[string]string{
		"url":       "https://example.com/path?a=1&b=two#frag",
		"short":     "hello",
		"digits":    "0123456789012345678901234567890123456789",
		"unicode":   "Étiquette n°1 – café, 日本語, ключ 🔑",
		"multiline": "line one\nline two\n\ttabbed",
		"long300":   strings.Repeat("abcdefghij0123456789ABCDEFGHIJ", 10),
		"url-long":  "https://example.com/very/long/path/" + strings.Repeat("segment-", 12) + "?token=" + strings.Repeat("Zz9", 20),
	}
	for name, text := range cases {
		bm, err := render.RenderLabel(text, "", s, nil)
		if err != nil {
			t.Errorf("%s: render: %v", name, err)
			continue
		}
		src := gozxing.NewLuminanceSourceFromImage(toImage(bm))
		bin, err := gozxing.NewBinaryBitmap(gozxing.NewHybridBinarizer(src))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		res, err := zxqr.NewQRCodeReader().Decode(bin, map[gozxing.DecodeHintType]interface{}{gozxing.DecodeHintType_TRY_HARDER: true})
		if err != nil {
			t.Errorf("%s: decode failed: %v", name, err)
			continue
		}
		if res.GetText() != text {
			t.Errorf("%s: decoded %q, want %q", name, res.GetText(), text)
		}
	}
}
