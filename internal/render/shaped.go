package render

import (
	"errors"
	"fmt"
	"math"

	"p1labelstudio/internal/p1"
)

// Shapes understood by RenderShaped (the same strings as p1.Settings.Shape).
const (
	shapeRect       = "rect"
	shapeRounded    = "rounded"
	shapeRound      = "round"
	shapeCableFlag  = "cable_flag"
	shapeContinuous = "continuous"
)

// roundInnerMargin is the free border (dots) inside the square inscribed in a round label.
const roundInnerMargin = 6

// baseMargin is the free border around the content: 2 mm, less on very small labels.
func baseMargin(w, h int) int {
	m := min(w, h)
	if m >= 160 {
		return 2 * p1.DotsPerMM
	}
	return max(4, m/10)
}

// LayoutFunc lays content out on a w x h canvas, keeping margin dots free all around.
// Its content area is the canvas minus the margin. It is the pluggable step of RenderShaped:
// the classic QR + caption layout and every template provide one.
type LayoutFunc func(w, h, margin int) (*p1.Bitmap, error)

// RenderShaped renders the classic QR + caption label (see RenderWith for the shape,
// orientation and offset handling). For a rectangle in portrait with no offset the result
// is identical to RenderLabel.
func RenderShaped(qrText, caption string, s p1.Settings, matrix [][]bool) (*p1.Bitmap, error) {
	if matrix == nil {
		m, err := QRMatrix(qrText)
		if err != nil {
			return nil, err
		}
		matrix = m
	}
	area := func(w, h, margin int) (*p1.Bitmap, error) {
		return layout(qrText, caption, s.CaptionSize, w, h, margin, matrix)
	}
	face := func(w, h, margin int) (*p1.Bitmap, error) {
		return layoutSide(caption, s.CaptionSize, w, h, margin, qrText, matrix)
	}
	return RenderWith(s, area, face)
}

// RenderWith renders a label for the shape, orientation and x offset in s, with the content
// drawn by the layout functions:
//
// A cable label (cable_flag) ignores the orientation: its faces are always laid out
// sideways, see cableFlag. area lays out every other shape, face one face of a cable label
// (a canvas as long as the body and as wide as a face, QR first).
//
//  1. the content is laid out in the safe area of the shape (a logical canvas whose
//     width and height are swapped for landscape),
//  2. a landscape layout is rotated 90 degrees clockwise into the physical bitmap,
//  3. every dot outside the label shape is forced white (nothing prints on the liner),
//  4. the whole label (shape included) is shifted by x_offset.
//
// The physical bitmap is always PrintWDots x PrintHDots, so BuildJob is unaffected.
func RenderWith(s p1.Settings, area, face LayoutFunc) (*p1.Bitmap, error) {
	pw, ph := s.PrintWDots(), s.PrintHDots()
	if pw < 1 || ph < 1 {
		return nil, errors.New("The label size is empty.")
	}
	land := s.Landscape()
	shape := s.Shape
	if shape == "" {
		shape = shapeRect
	}
	out := p1.NewBitmap(pw, ph)
	areaOf := func(w, h, margin int) (*p1.Bitmap, error) {
		img, err := renderArea(area, w, h, margin, land)
		if err != nil {
			return nil, tooLongMessage(err, s, shape, w, h, land)
		}
		return img, nil
	}

	switch shape {
	case shapeRect, shapeContinuous:
		img, err := areaOf(pw, ph, baseMargin(pw, ph))
		if err != nil {
			return nil, err
		}
		out = img
	case shapeRounded:
		r := cornerDots(s, pw, ph)
		img, err := areaOf(pw, ph, max(baseMargin(pw, ph), int(math.Ceil(0.2929*float64(r)))+2))
		if err != nil {
			return nil, err
		}
		out = img
	case shapeRound:
		d := min(pw, ph)
		q := int(float64(d) / math.Sqrt2)
		img, err := areaOf(q, q, roundInnerMargin)
		if err != nil {
			return nil, err
		}
		paste(out, img, (pw-q)/2, (ph-q)/2)
	case shapeCableFlag:
		if err := cableFlag(out, face, s); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("Unknown label shape %q.", shape)
	}
	mask(out, s, shape)
	return shift(out, s.XOffsetDots()), nil
}

// renderArea lays the content out on a w x h area; in landscape the layout is made on a
// h x w canvas and rotated into place.
func renderArea(f LayoutFunc, w, h, margin int, landscape bool) (*p1.Bitmap, error) {
	if !landscape {
		return f(w, h, margin)
	}
	img, err := f(h, w, margin)
	if err != nil {
		return nil, err
	}
	return rotateCW(img), nil
}

func tooLongMessage(err error, s p1.Settings, shape string, w, h int, landscape bool) error {
	var fe *fitError
	if !errors.As(err, &fe) {
		return err
	}
	lw, lh := w, h
	if landscape {
		lw, lh = h, w
	}
	what := fmt.Sprintf("%g x %g mm label", s.LabelWMM, s.LabelHMM)
	switch shape {
	case shapeRound:
		what = fmt.Sprintf("%g mm round label", s.LabelWMM)
	case shapeCableFlag:
		what = fmt.Sprintf("%g x %g mm cable label face", s.FaceWMM, s.BodyMM)
	}
	return fmt.Errorf("%w: the QR code needs %d modules of at least 2 dots plus a quiet zone (%.1f mm), but the %s leaves only %.1f mm (%d x %d dots) for it. Shorten the text, drop the caption or pick a bigger label.",
		ErrTooLong, fe.modules, float64(2*(fe.modules+4))/p1.DotsPerMM, what, float64(fe.avail)/p1.DotsPerMM, lw, lh)
}

func cornerDots(s p1.Settings, w, h int) int {
	r := int(math.RoundToEven(s.CornerRadiusMM * p1.DotsPerMM))
	return max(0, min(r, min(w, h)/2))
}

// ---- bitmap helpers ----------------------------------------------------------

// paste copies the black dots of src onto dst at (x0, y0).
func paste(dst, src *p1.Bitmap, x0, y0 int) {
	for y := 0; y < src.H; y++ {
		for x := 0; x < src.W; x++ {
			if src.Black(x, y) {
				dst.SetBlack(x0+x, y0+y, true)
			}
		}
	}
}

// rotateCW turns the image 90 degrees clockwise (its top becomes the right side).
func rotateCW(b *p1.Bitmap) *p1.Bitmap {
	out := p1.NewBitmap(b.H, b.W)
	for y := 0; y < b.H; y++ {
		for x := 0; x < b.W; x++ {
			if b.Black(x, y) {
				out.SetBlack(b.H-1-y, x, true)
			}
		}
	}
	return out
}

func rotate180(b *p1.Bitmap) *p1.Bitmap {
	out := p1.NewBitmap(b.W, b.H)
	for y := 0; y < b.H; y++ {
		for x := 0; x < b.W; x++ {
			if b.Black(x, y) {
				out.SetBlack(b.W-1-x, b.H-1-y, true)
			}
		}
	}
	return out
}

// shift moves the image dx dots right (left if negative); what leaves the bitmap is lost.
func shift(b *p1.Bitmap, dx int) *p1.Bitmap {
	if dx == 0 {
		return b
	}
	out := p1.NewBitmap(b.W, b.H)
	paste(out, b, dx, 0)
	return out
}

// shapeTest returns a function telling whether dot (x, y) of a w x h bitmap lies on the label.
func shapeTest(s p1.Settings, shape string, w, h int) func(x, y int) bool {
	switch shape {
	case shapeRound:
		cx, cy, r := float64(w)/2, float64(h)/2, float64(min(w, h))/2
		return func(x, y int) bool {
			dx, dy := float64(x)+0.5-cx, float64(y)+0.5-cy
			return dx*dx+dy*dy <= r*r
		}
	case shapeRounded:
		r := float64(cornerDots(s, w, h))
		return func(x, y int) bool {
			px, py := float64(x)+0.5, float64(y)+0.5
			var cx, cy float64
			switch {
			case px < r && py < r:
				cx, cy = r, r
			case px > float64(w)-r && py < r:
				cx, cy = float64(w)-r, r
			case px < r && py > float64(h)-r:
				cx, cy = r, float64(h)-r
			case px > float64(w)-r && py > float64(h)-r:
				cx, cy = float64(w)-r, float64(h)-r
			default:
				return true
			}
			return (px-cx)*(px-cx)+(py-cy)*(py-cy) <= r*r
		}
	}
	return func(int, int) bool { return true }
}

// mask forces every dot outside the label shape to white.
func mask(b *p1.Bitmap, s p1.Settings, shape string) {
	if shape != shapeRound && shape != shapeRounded {
		return
	}
	in := shapeTest(s, shape, b.W, b.H)
	for y := 0; y < b.H; y++ {
		for x := 0; x < b.W; x++ {
			if !in(x, y) {
				b.SetBlack(x, y, false)
			}
		}
	}
}

// ---- calibration label -------------------------------------------------------

// Calibration returns a test label for the shape in s: an outline of the label, a centre
// line, and millimetre ticks counted from the centre along the top and bottom edges, to
// check where the print lands on the paper (and so what x offset to use). The x offset
// in s is applied, so the effect of a change shows on the next print.
func Calibration(s p1.Settings) (*p1.Bitmap, error) {
	pw, ph := s.PrintWDots(), s.PrintHDots()
	if pw < 1 || ph < 1 {
		return nil, errors.New("The label size is empty.")
	}
	shape := s.Shape
	if shape == "" {
		shape = shapeRect
	}
	in := shapeTest(s, shape, pw, ph)
	out := p1.NewBitmap(pw, ph)
	// outline: dots of the shape that have a dot of the outside (or the bitmap edge) within 2 dots
	inside := func(x, y int) bool { return x >= 0 && y >= 0 && x < pw && y < ph && in(x, y) }
	for y := 0; y < ph; y++ {
		for x := 0; x < pw; x++ {
			if inside(x, y) && !(inside(x-2, y) && inside(x+2, y) && inside(x, y-2) && inside(x, y+2)) {
				out.SetBlack(x, y, true)
			}
		}
	}
	cx := pw / 2
	out.FillRect(cx-1, 0, cx, ph-1, true) // centre line, 2 dots wide
	// ticks sit on the top and bottom edges; a circle has no flat edge, so it gets a
	// horizontal centre line carrying the ticks instead
	top, bottom := 4, ph-5
	if shape == shapeRound {
		out.FillRect(0, ph/2-1, pw-1, ph/2, true)
		top, bottom = ph/2-2, ph/2+1
	}
	f, err := face(16)
	if err != nil {
		return nil, err
	}
	for mm := 1; 8*mm <= pw/2; mm++ {
		l := 6
		switch {
		case mm%10 == 0:
			l = 20
		case mm%5 == 0:
			l = 12
		}
		for _, x := range []int{cx + 8*mm - 1, cx - 8*mm} {
			if shape == shapeRound {
				out.FillRect(x, top-l, x, top, true)
				out.FillRect(x, bottom, x, bottom+l, true)
			} else {
				out.FillRect(x, top, x, top+l, true)
				out.FillRect(x, bottom-l, x, bottom, true)
			}
		}
		if mm%10 == 0 && ph > 90 {
			label := fmt.Sprint(mm)
			tw := int(textLength(f, label))
			ty := 28
			if shape == shapeRound {
				ty = ph/2 - 48
			}
			drawText(out, f, label, cx+8*mm-tw/2, ty)
			drawText(out, f, label, cx-8*mm-tw/2, ty)
		}
	}
	if ph > 90 {
		title := fmt.Sprintf("X %+g mm", s.XOffsetMM)
		drawText(out, f, title, cx+8, ph/2+12)
	}
	mask(out, s, shape)
	return shift(out, s.XOffsetDots()), nil
}

// cableFlag draws a cable label: a body of body_mm along the feed, split lengthwise into
// face A and face B (face_w_mm each, side by side across the head), plus an unprinted
// tail of tail_mm that continues from face A's half only. The body comes first on the
// roll unless tail_first is set; face A is the left half of the head unless tail_side
// says right. Each face holds the content laid out along its length (QR first, caption
// after it); face B is face A turned 180 degrees, so that it reads upright on the back
// of the folded label. The tail and everything outside the faces stay white.
func cableFlag(out *p1.Bitmap, face LayoutFunc, s p1.Settings) error {
	pw, ph := out.W, out.H
	fw := int(math.RoundToEven(s.FaceWMM * p1.DotsPerMM))
	body := int(math.RoundToEven(s.BodyMM * p1.DotsPerMM))
	tail := int(math.RoundToEven(s.TailMM * p1.DotsPerMM))
	if fw < 1 || body < 1 || tail < 1 {
		return errors.New("The cable label needs a face width, body length and tail length.")
	}
	if 2*fw > pw {
		return fmt.Errorf("The two faces (%g mm each) are wider than the printable width (%g mm).", s.FaceWMM, float64(pw)/p1.DotsPerMM)
	}
	if body+tail > ph {
		return fmt.Errorf("The body (%g mm) and tail (%g mm) do not fit the label length (%g mm).", s.BodyMM, s.TailMM, s.LabelHMM)
	}
	margin := max(4, fw/16)
	logical, err := face(body, fw, margin)
	if err != nil {
		return tooLongMessage(err, s, shapeCableFlag, fw, body, false)
	}
	faceA := rotateCW(logical) // logical left (the QR) becomes the top of the face
	x0 := (pw - 2*fw) / 2
	xA, xB := x0, x0+fw
	if s.TailSide == "right" {
		xA, xB = xB, xA
	}
	y := 0
	if s.TailFirst {
		y = tail
	}
	paste(out, faceA, xA, y)
	paste(out, rotate180(faceA), xB, y)
	if s.FoldLine {
		for yy := 0; yy < body; yy++ {
			if (yy/3)%2 == 0 {
				out.SetBlack(x0+fw, y+yy, true)
			}
		}
	}
	return nil
}
