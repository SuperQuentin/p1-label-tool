// Package render draws the label bitmap: a QR code and an optional caption.
// Port of render_label / qr_matrix / _wrap from the original Python app
// (desktop/label_studio.py, removed after commit 3ca8fe5).
package render

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"sync"

	"github.com/skip2/go-qrcode"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"

	"p1labelstudio/internal/p1"
	"p1labelstudio/internal/pystr"
)

// ErrTooLong is returned when the QR does not fit the label with at least 2 dots per module.
var ErrTooLong = errors.New("QR content too long for this label size")

// fitError is ErrTooLong with the numbers behind it; RenderShaped uses them for a clearer message.
type fitError struct{ modules, avail int }

func (e *fitError) Error() string        { return ErrTooLong.Error() }
func (e *fitError) Is(target error) bool { return target == ErrTooLong }

// QRMatrix returns the QR modules without quiet zone (true = black), error correction M.
func QRMatrix(text string) ([][]bool, error) { return QRMatrixLevel(text, "M") }

// QRMatrixLevel is QRMatrix with the error correction level L, M, Q or H ("" is M).
func QRMatrixLevel(text, ecc string) ([][]bool, error) {
	level := qrcode.Medium
	switch ecc {
	case "L":
		level = qrcode.Low
	case "", "M":
	case "Q":
		level = qrcode.High
	case "H":
		level = qrcode.Highest
	default:
		return nil, fmt.Errorf("Unknown QR error correction level %q (use L, M, Q or H).", ecc)
	}
	q, err := qrcode.New(text, level)
	if err != nil {
		return nil, err
	}
	q.DisableBorder = true
	return q.Bitmap(), nil
}

var (
	fontOnce              sync.Once
	boldFont, regularFont *opentype.Font
	fontErr               error
)

func loadFonts() {
	if boldFont, fontErr = opentype.Parse(gobold.TTF); fontErr != nil {
		return
	}
	regularFont, fontErr = opentype.Parse(goregular.TTF)
}

// face is the bold font of the classic layout at size dots.
func face(size int) (font.Face, error) { return faceOf(size, true) }

// faceOf returns the Go font (bold or regular) at size dots (72 dpi, so 1 pt = 1 dot).
func faceOf(size int, bold bool) (font.Face, error) {
	fontOnce.Do(loadFonts)
	if fontErr != nil {
		return nil, fontErr
	}
	f := regularFont
	if bold {
		f = boldFont
	}
	return opentype.NewFace(f, &opentype.FaceOptions{Size: float64(size), DPI: 72, Hinting: font.HintingNone})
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
	return layout(qrText, caption, s.CaptionSize, s.PrintWDots(), s.PrintHDots(), 2*p1.DotsPerMM, matrix)
}

// layout draws the QR (centred) and the caption (bottom) on a w x h canvas, keeping
// margin dots free all around. It is the one layout used by every label shape.
func layout(qrText, caption string, captionSize, w, h, margin int, matrix [][]bool) (*p1.Bitmap, error) {
	img := p1.NewBitmap(w, h)

	// caption block (bottom)
	var capLines []string
	capH := 0
	var fnt font.Face
	if pystr.Strip(caption) != "" {
		size := captionSize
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
		return nil, &fitError{modules: n, avail: min(areaW, areaH)}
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

// layoutSide draws the content on a w x h canvas that is wider than high: the QR on the
// left (whole dots per module, at least 2 modules of quiet zone) and the caption to its
// right, shrunk to fit; without a caption the QR is centred. It is used for the faces of
// cable labels.
func layoutSide(caption string, captionSize, w, h, margin int, qrText string, matrix [][]bool) (*p1.Bitmap, error) {
	if matrix == nil {
		m, err := QRMatrix(qrText)
		if err != nil {
			return nil, err
		}
		matrix = m
	}
	n := len(matrix)
	img := p1.NewBitmap(w, h)
	avail := min(w, h) - 2*margin
	scale := floorDiv(avail, n+4)
	if scale < 2 {
		return nil, &fitError{modules: n, avail: avail}
	}
	qrPx := n * scale
	caption = pystr.Strip(caption)
	ox := floorDiv(w-qrPx, 2)
	if caption != "" {
		ox = margin + 2*scale
	}
	oy := floorDiv(h-qrPx, 2)
	for y, row := range matrix {
		for x, black := range row {
			if black {
				img.FillRect(ox+x*scale, oy+y*scale, ox+(x+1)*scale-1, oy+(y+1)*scale-1, true)
			}
		}
	}
	if caption == "" {
		return img, nil
	}
	capX := ox + qrPx + 2*scale
	capW, capHmax := w-margin-capX, h-2*margin
	for size := captionSize; size >= 10; size -= 2 {
		f, err := face(size)
		if err != nil {
			return nil, err
		}
		lines := wrap(f, caption, capW)
		lineH := int(float64(size) * 1.2)
		widest := 0.0
		for _, l := range lines {
			widest = max(widest, textLength(f, l))
		}
		if widest > float64(capW) || lineH*len(lines) > capHmax {
			continue
		}
		y := margin + (capHmax-lineH*len(lines))/2
		for _, l := range lines {
			drawText(img, f, l, capX, y)
			y += lineH
		}
		return img, nil
	}
	return nil, fmt.Errorf("The caption does not fit next to the QR on a %.1f x %.1f mm face; shorten it.",
		float64(h)/p1.DotsPerMM, float64(w)/p1.DotsPerMM)
}
