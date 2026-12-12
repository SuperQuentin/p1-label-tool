// Package render draws the label bitmap: a QR code and an optional caption.
// Port of render_label / qr_matrix / _wrap from desktop/label_studio.py.
package render

import (
	"errors"
	"image"
	"image/color"

	"github.com/skip2/go-qrcode"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"

	"p1labelstudio/internal/p1"
	"p1labelstudio/internal/pystr"
)

// ErrTooLong is returned when the QR does not fit the label with at least 2 dots per module.
var ErrTooLong = errors.New("QR content too long for this label size")

// QRMatrix returns the QR modules without quiet zone (true = black), error correction M.
func QRMatrix(text string) ([][]bool, error) {
	q, err := qrcode.New(text, qrcode.Medium)
	if err != nil {
		return nil, err
	}
	q.DisableBorder = true
	return q.Bitmap(), nil
}

var boldFont *opentype.Font

func face(size int) (font.Face, error) {
	if boldFont == nil {
		f, err := opentype.Parse(gobold.TTF)
		if err != nil {
			return nil, err
		}
		boldFont = f
	}
	return opentype.NewFace(boldFont, &opentype.FaceOptions{Size: float64(size), DPI: 72, Hinting: font.HintingNone})
}

func textLength(f font.Face, s string) float64 {
	return float64(font.MeasureString(f, s)) / 64
}

func wrap(f font.Face, text string, maxW int) []string {
	var lines []string
	paras := pystr.SplitLines(text)
	if len(paras) == 0 {
		paras = []string{""}
	}
	for _, para := range paras {
		line := ""
		for _, word := range pystr.Fields(para) {
			trial := pystr.Strip(line + " " + word)
			if textLength(f, trial) <= float64(maxW) {
				line = trial
			} else {
				if line != "" {
					lines = append(lines, line)
				}
				line = word
			}
		}
		lines = append(lines, line)
	}
	return lines
}

func floorDiv(a, b int) int {
	q := a / b
	if (a%b != 0) && ((a < 0) != (b < 0)) {
		q--
	}
	return q
}

// RenderLabel returns a 1-bit bitmap (black = ink) of exactly the printable label size.
// matrix may be nil, in which case the QR is encoded from qrText.
func RenderLabel(qrText, caption string, s p1.Settings, matrix [][]bool) (*p1.Bitmap, error) {
	w, h := s.PrintWDots(), s.PrintHDots()
	img := p1.NewBitmap(w, h)
	margin := 2 * p1.DotsPerMM

	// caption block (bottom)
	var capLines []string
	capH := 0
	var fnt font.Face
	if pystr.Strip(caption) != "" {
		size := s.CaptionSize
		for size >= 14 {
			f, err := face(size)
			if err != nil {
				return nil, err
			}
			fnt = f
			capLines = wrap(fnt, pystr.Strip(caption), w-2*margin)
			capH = int(float64(size)*1.2) * len(capLines)
			if float64(capH) <= float64(h)*0.35 {
				break
			}
			size -= 2
		}
		if len(capLines) > 4 {
			capLines = capLines[:4]
		}
		capH = int(float64(size)*1.2) * len(capLines)
	}

	// QR: whole dots per module for crisp edges, centred in remaining space
	modules := matrix
	if modules == nil {
		var err error
		if modules, err = QRMatrix(qrText); err != nil {
			return nil, err
		}
	}
	n := len(modules)
	areaH := h - capH - 2*margin
	if capH != 0 {
		areaH -= margin
	}
	areaW := w - 2*margin
	scale := max(1, floorDiv(min(areaW, areaH), n+4)) // keep >= 2 modules of white border
	if scale < 2 {
		return nil, ErrTooLong
	}
	qrPx := n * scale
	ox := floorDiv(w-qrPx, 2)
	oy := margin + floorDiv(areaH-qrPx, 2)
	for y, row := range modules {
		for x, black := range row {
			if black {
				img.FillRect(ox+x*scale, oy+y*scale, ox+(x+1)*scale-1, oy+(y+1)*scale-1, true)
			}
		}
	}

	if len(capLines) > 0 && fnt != nil {
		lineH := capH / len(capLines)
		y := h - margin - capH
		for _, line := range capLines {
			tw := textLength(fnt, line)
			drawText(img, fnt, line, int((float64(w)-tw)/2), y)
			y += lineH
		}
	}
	return img, nil
}

// drawText draws black text with its top (ascender line) at y, thresholding the
// antialiased glyph coverage at 50% like Pillow's 1-bit mode.
func drawText(img *p1.Bitmap, f font.Face, text string, x, y int) {
	mask := image.NewAlpha(image.Rect(0, 0, img.W, img.H))
	d := &font.Drawer{
		Dst: mask, Src: image.NewUniform(color.Alpha{A: 255}), Face: f,
		Dot: fixed.Point26_6{X: fixed.I(x), Y: fixed.I(y) + f.Metrics().Ascent},
	}
	d.DrawString(text)
	for py := 0; py < img.H; py++ {
		for px := 0; px < img.W; px++ {
			if mask.AlphaAt(px, py).A >= 128 {
				img.SetBlack(px, py, true)
			}
		}
	}
}
