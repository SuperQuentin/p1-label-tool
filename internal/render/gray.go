package render

import (
	"errors"
	"fmt"
	"math"

	"p1labelstudio/internal/p1"
)

// This file renders a gray drawing as a whole label (the Draw tab) and maps the content
// area of a template onto the physical bitmap (the template editor).

// maxDrawingDots bounds the side of a drawing.
const maxDrawingDots = 4000

// CanvasSize is the size, in dots, of a drawing that covers the whole label: the physical
// bitmap, turned by 90 degrees for a landscape label (a cable label ignores the orientation).
func CanvasSize(s p1.Settings) (w, h int) {
	w, h = s.PrintWDots(), s.PrintHDots()
	if s.Landscape() && s.Shape != shapeCableFlag {
		w, h = h, w
	}
	return
}

// logicalToPhysical maps a dot of the drawing (logical, as the user sees it) to the dot of
// the physical bitmap: identity, or the clockwise quarter turn of a landscape label.
func logicalToPhysical(s p1.Settings) func(lx, ly int) (int, int) {
	if s.Landscape() && s.Shape != shapeCableFlag {
		pw := s.PrintWDots()
		return func(lx, ly int) (int, int) { return pw - 1 - ly, lx }
	}
	return func(lx, ly int) (int, int) { return lx, ly }
}

// cableRects returns the two face rectangles (x, y, w, h) of a cable label on the bitmap.
func cableRects(s p1.Settings, pw int) (a, b [4]int, err error) {
	fw := int(math.RoundToEven(s.FaceWMM * p1.DotsPerMM))
	body := int(math.RoundToEven(s.BodyMM * p1.DotsPerMM))
	tail := int(math.RoundToEven(s.TailMM * p1.DotsPerMM))
	if fw < 1 || body < 1 || tail < 1 || 2*fw > pw {
		return a, b, errors.New("The cable label has no usable face size.")
	}
	x0 := (pw - 2*fw) / 2
	xA, xB := x0, x0+fw
	if s.TailSide == "right" {
		xA, xB = xB, xA
	}
	y := 0
	if s.TailFirst {
		y = tail
	}
	return [4]int{xA, y, fw, body}, [4]int{xB, y, fw, body}, nil
}

// FullShapeTest tells whether a dot (x, y) of the physical bitmap lies on the label. Unlike
// the mask applied to a template, it also covers a cable label: only its two faces count,
// the tail and the margin around them do not.
func FullShapeTest(s p1.Settings) (func(x, y int) bool, error) {
	pw, ph := s.PrintWDots(), s.PrintHDots()
	if pw < 1 || ph < 1 {
		return nil, errors.New("The label size is empty.")
	}
	shape := s.Shape
	if shape == "" {
		shape = shapeRect
	}
	if shape == shapeCableFlag {
		a, b, err := cableRects(s, pw)
		if err != nil {
			return nil, err
		}
		in := func(r [4]int, x, y int) bool { return x >= r[0] && y >= r[1] && x < r[0]+r[2] && y < r[1]+r[3] }
		return func(x, y int) bool { return in(a, x, y) || in(b, x, y) }, nil
	}
	t := shapeTest(s, shape, pw, ph)
	return func(x, y int) bool { return x >= 0 && y >= 0 && x < pw && y < ph && t(x, y) }, nil
}

// LogicalInside returns, for a drawing as the user sees it (CanvasSize), whether a dot lies
// on the label.
func LogicalInside(s p1.Settings) (func(lx, ly int) bool, error) {
	in, err := FullShapeTest(s)
	if err != nil {
		return nil, err
	}
	to := logicalToPhysical(s)
	return func(lx, ly int) bool { px, py := to(lx, ly); return in(px, py) }, nil
}

// DitherGray converts a w x h gray drawing (0 black .. 255 white) to black dots with the
// given method (see Dither). With mask set, everything outside the label shape is white.
// The result is in the orientation of the drawing, without the x offset.
func DitherGray(s p1.Settings, gray []uint8, w, h int, method string, level int, mask bool) (*p1.Bitmap, error) {
	return DitherGrayTuned(s, gray, w, h, method, level, nil, mask)
}

// DitherGrayTuned is DitherGray with the adjustments, tone curve and dot cleanup of tune
// (nil = none); the tune can also choose the dithering method.
func DitherGrayTuned(s p1.Settings, gray []uint8, w, h int, method string, level int, tune *ImageTune, mask bool) (*p1.Bitmap, error) {
	if w < 1 || h < 1 || w > maxDrawingDots || h > maxDrawingDots {
		return nil, fmt.Errorf("The drawing is %d x %d dots, which is not supported.", w, h)
	}
	black, err := TuneAndDither(gray, w, h, method, level, tune)
	if err != nil {
		return nil, err
	}
	var inside func(x, y int) bool
	if mask {
		if inside, err = LogicalInside(s); err != nil {
			return nil, err
		}
	}
	bm := p1.NewBitmap(w, h)
	for i, b := range black {
		x, y := i%w, i/w
		if b && (inside == nil || inside(x, y)) {
			bm.SetBlack(x, y, true)
		}
	}
	return bm, nil
}

// RenderGray renders a drawing that covers the whole label (its size must be CanvasSize)
// into the bitmap to print: dithered, masked to the label shape, turned for a landscape
// label and shifted by the x offset, like every template label.
func RenderGray(s p1.Settings, gray []uint8, w, h int, method string, level int) (*p1.Bitmap, error) {
	return RenderGrayTuned(s, gray, w, h, method, level, nil)
}

// RenderGrayTuned is RenderGray with a tune (see ImageTune).
func RenderGrayTuned(s p1.Settings, gray []uint8, w, h int, method string, level int, tune *ImageTune) (*p1.Bitmap, error) {
	cw, ch := CanvasSize(s)
	if w != cw || h != ch {
		return nil, fmt.Errorf("The drawing is %d x %d dots but this label needs %d x %d dots. Draw it again on the current label.", w, h, cw, ch)
	}
	bm, err := DitherGrayTuned(s, gray, w, h, method, level, tune, true)
	if err != nil {
		return nil, err
	}
	if s.Landscape() && s.Shape != shapeCableFlag {
		bm = rotateCW(bm)
	}
	return shift(bm, s.XOffsetDots()), nil
}

// ---- template content area on the label ---------------------------------------

// Frame tells where the content area of a template lies on the physical bitmap: the
// elements are laid out on a logical canvas (LW x LH) inside Margin, which is placed at
// (OX, OY) and, if Rot is set, turned clockwise by a quarter first. Shift is the x offset.
type Frame struct {
	PW     int  `json:"pw"` // physical bitmap
	PH     int  `json:"ph"`
	LW     int  `json:"lw"` // logical canvas
	LH     int  `json:"lh"`
	Margin int  `json:"margin"`
	CW     int  `json:"cw"` // content area
	CH     int  `json:"ch"`
	Rot    bool `json:"rot"`
	OX     int  `json:"ox"`
	OY     int  `json:"oy"`
	Shift  int  `json:"shift"`
}

// FrameOf mirrors the geometry of RenderWith. For a cable label it is the geometry of face
// A (face B is face A turned by 180 degrees).
func FrameOf(s p1.Settings) (Frame, error) {
	pw, ph := s.PrintWDots(), s.PrintHDots()
	if pw < 1 || ph < 1 {
		return Frame{}, errors.New("The label size is empty.")
	}
	f := Frame{PW: pw, PH: ph, Shift: s.XOffsetDots()}
	shape := s.Shape
	if shape == "" {
		shape = shapeRect
	}
	land := s.Landscape()
	switch shape {
	case shapeRect, shapeContinuous:
		f.LW, f.LH, f.Margin = pw, ph, baseMargin(pw, ph)
	case shapeRounded:
		r := cornerDots(s, pw, ph)
		f.LW, f.LH, f.Margin = pw, ph, max(baseMargin(pw, ph), int(math.Ceil(0.2929*float64(r)))+2)
	case shapeRound:
		q := int(float64(min(pw, ph)) / math.Sqrt2)
		f.LW, f.LH, f.Margin = q, q, roundInnerMargin
		f.OX, f.OY = (pw-q)/2, (ph-q)/2
	case shapeCableFlag:
		a, _, err := cableRects(s, pw)
		if err != nil {
			return Frame{}, err
		}
		body, fw := a[3], a[2]
		f.LW, f.LH, f.Margin = body, fw, max(4, fw/16)
		f.OX, f.OY, f.Rot = a[0], a[1], true
		land = false
	default:
		return Frame{}, fmt.Errorf("Unknown label shape %q.", shape)
	}
	if land && shape != shapeCableFlag {
		f.Rot = true
		if shape == shapeRect || shape == shapeContinuous || shape == shapeRounded {
			f.LW, f.LH = ph, pw
		}
	}
	f.CW, f.CH = f.LW-2*f.Margin, f.LH-2*f.Margin
	return f, nil
}

// Rect maps a box of the content area (x, y, w, h in dots) to the physical bitmap.
func (f Frame) Rect(x, y, w, h int) (px, py, pw, ph int) {
	lx, ly := f.Margin+x, f.Margin+y
	if !f.Rot {
		return f.OX + lx + f.Shift, f.OY + ly, w, h
	}
	return f.OX + f.LH - (ly + h) + f.Shift, f.OY + lx, h, w
}

// Box is the box of an element in dots, relative to the content area.
type Box struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

// BoxOf resolves the box of an element inside a cw x ch content area, clipped to it (for a
// line, the extent of the segment).
func BoxOf(e Element, cw, ch int) Box {
	x, y, w, h := boxOf(e, cw, ch)
	return Box{x, y, max(0, w), max(0, h)}
}
