package render

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

// ImageTune tunes the conversion of a gray picture to the 1-bit dots the P1 prints. The
// printer only prints dots (8 per mm) with one job-wide heat setting, so all the tuning
// happens here: adjustments of the gray picture, a tone curve that compensates the dot gain
// of the printer, the dithering method, and a cleanup of the dots a thermal head prints badly.
//
// Every field is optional and the zero value changes nothing: the picture is dithered with
// the method of the element (or drawing) exactly as before. Only pictures are tuned (image
// elements, drawings); text, QR codes and barcodes stay crisp.
//
// The steps run in this order: AutoLevels, Brightness, Contrast, Gamma, Sharpen, Invert,
// RemoveBackground (the adjustments, on 8-bit gray), Curve, the dithering Method, MinDot and
// MaxBlack (on the dots).
type ImageTune struct {
	AutoLevels       bool    `json:"auto_levels,omitempty"`       // stretch the gray range, clipping 0.5% of the dots at each end
	Brightness       int     `json:"brightness,omitempty"`        // -100..100
	Contrast         int     `json:"contrast,omitempty"`          // -100..100
	Gamma            float64 `json:"gamma,omitempty"`             // 0.2..5; above 1 lightens the midtones (0 = 1)
	Sharpen          float64 `json:"sharpen,omitempty"`           // 0..3: amount of unsharp mask, radius about 1 dot
	Invert           bool    `json:"invert,omitempty"`            // negative
	RemoveBackground bool    `json:"remove_background,omitempty"` // grays lighter than BackgroundLevel become white
	BackgroundLevel  int     `json:"background_level,omitempty"`  // 0..255 (0 = 200)

	Curve string `json:"curve,omitempty"` // name of a saved printer tone curve

	Method     string `json:"method,omitempty"`     // overrides the dithering of the element or drawing
	Level      int    `json:"level,omitempty"`      // threshold: black below this gray (1..255, 0 = the element's level)
	Serpentine *bool  `json:"serpentine,omitempty"` // error diffusion: scan back and forth (default: yes, except floyd)
	CellSize   int    `json:"cell_size,omitempty"`  // halftone: 4..12 dots (0 = 8)
	Angle      *int   `json:"angle,omitempty"`      // halftone: 0, 15 or 45 degrees (default 45)

	MinDot   string `json:"min_dot,omitempty"`   // none, remove (isolated dots) or grow (isolated dots to 2 x 2)
	MaxBlack int    `json:"max_black,omitempty"` // 0..100: most black share of any 8 x 8 mm window (0 = no limit)
}

// Names of the MinDot options.
const (
	MinDotNone   = "none"
	MinDotRemove = "remove"
	MinDotGrow   = "grow"
)

// maxBlackWindow is the side of the window of MaxBlack: 8 mm.
const maxBlackWindow = 8 * 8

// IsZero tells whether the tune changes nothing.
func (t *ImageTune) IsZero() bool { return t == nil || *t == (ImageTune{}) }

// Validate checks the ranges of the options and gives a message that names the option.
func (t *ImageTune) Validate() error {
	if t == nil {
		return nil
	}
	rng := func(name string, v, lo, hi int) error {
		if v < lo || v > hi {
			return fmt.Errorf("%s must be between %d and %d.", name, lo, hi)
		}
		return nil
	}
	frng := func(name string, v, lo, hi float64) error {
		if math.IsNaN(v) || v < lo || v > hi {
			return fmt.Errorf("%s must be between %g and %g.", name, lo, hi)
		}
		return nil
	}
	for _, err := range []error{
		rng("Brightness", t.Brightness, -100, 100),
		rng("Contrast", t.Contrast, -100, 100),
		rng("Background level", t.BackgroundLevel, 0, 255),
		rng("Threshold level", t.Level, 0, 255),
		rng("Maximum black", t.MaxBlack, 0, 100),
	} {
		if err != nil {
			return err
		}
	}
	if t.Gamma != 0 {
		if err := frng("Gamma", t.Gamma, 0.2, 5); err != nil {
			return err
		}
	}
	if err := frng("Sharpen", t.Sharpen, 0, 3); err != nil {
		return err
	}
	if !ValidDither(t.Method) {
		return errBadDither(t.Method)
	}
	if t.CellSize != 0 && (t.CellSize < 4 || t.CellSize > 12) {
		return errors.New("The halftone cell size must be between 4 and 12 dots.")
	}
	if t.Angle != nil && *t.Angle != 0 && *t.Angle != 15 && *t.Angle != 45 {
		return errors.New("The halftone angle must be 0, 15 or 45 degrees.")
	}
	switch t.MinDot {
	case "", MinDotNone, MinDotRemove, MinDotGrow:
	default:
		return fmt.Errorf("Unknown min_dot %q (use none, remove or grow).", t.MinDot)
	}
	if len([]rune(t.Curve)) > 60 || strings.ContainsFunc(t.Curve, func(r rune) bool { return r < 32 }) {
		return errors.New("The tone curve name is not valid.")
	}
	return nil
}

// CurveLookup resolves the name of a saved tone curve to its table (input gray -> gray to
// dither). The desktop app installs it from the curves file (package calib); without it
// every curve is unknown.
var CurveLookup func(name string) (*[256]uint8, error)

func lutOf(f func(v int) int) *[256]uint8 {
	var l [256]uint8
	for v := range l {
		l[v] = uint8(min(255, max(0, f(v))))
	}
	return &l
}

// Adjust applies the adjustments and the tone curve to a w x h gray picture. The input is
// never modified: it is returned as it is when there is nothing to do.
func (t *ImageTune) Adjust(gray []uint8, w, h int) ([]uint8, error) {
	if t.IsZero() {
		return gray, nil
	}
	if err := t.Validate(); err != nil {
		return nil, err
	}
	if len(gray) != w*h {
		return nil, fmt.Errorf("tune: %d values for a %d x %d picture", len(gray), w, h)
	}
	out := gray
	apply := func(l *[256]uint8) {
		next := make([]uint8, len(out))
		for i, v := range out {
			next[i] = l[v]
		}
		out = next
	}
	if t.AutoLevels {
		if l := autoLevelsLUT(gray); l != nil {
			apply(l)
		}
	}
	if t.Brightness != 0 {
		d := int(math.Round(float64(t.Brightness) * 2.55))
		apply(lutOf(func(v int) int { return v + d }))
	}
	if t.Contrast != 0 {
		c := float64(t.Contrast) * 2.55
		f := 259 * (c + 255) / (255 * (259 - c))
		apply(lutOf(func(v int) int { return int(math.Round(f*(float64(v)-128) + 128)) }))
	}
	if t.Gamma != 0 && t.Gamma != 1 {
		inv := 1 / t.Gamma
		apply(lutOf(func(v int) int { return int(math.Round(255 * math.Pow(float64(v)/255, inv))) }))
	}
	if t.Sharpen > 0 {
		out = unsharp(out, w, h, t.Sharpen)
	}
	if t.Invert {
		apply(lutOf(func(v int) int { return 255 - v }))
	}
	if t.RemoveBackground {
		lvl := t.BackgroundLevel
		if lvl == 0 {
			lvl = 200
		}
		apply(lutOf(func(v int) int {
			if v > lvl {
				return 255
			}
			return v
		}))
	}
	if t.Curve != "" {
		if CurveLookup == nil {
			return nil, fmt.Errorf("The tone curve %q is not available.", t.Curve)
		}
		l, err := CurveLookup(t.Curve)
		if err != nil {
			return nil, err
		}
		apply(l)
	}
	return out, nil
}

// autoLevelsLUT stretches the gray range so that 0.5% of the dots are at or beyond each end
// (nil when the picture is flat).
func autoLevelsLUT(gray []uint8) *[256]uint8 {
	var hist [256]int
	for _, v := range gray {
		hist[v]++
	}
	clip := len(gray) * 5 / 1000
	lo, hi, cum := 0, 255, 0
	for v := 0; v < 256; v++ {
		if cum += hist[v]; cum > clip {
			lo = v
			break
		}
	}
	cum = 0
	for v := 255; v >= 0; v-- {
		if cum += hist[v]; cum > clip {
			hi = v
			break
		}
	}
	if hi-lo < 2 {
		return nil
	}
	return lutOf(func(v int) int { return ((v-lo)*255 + (hi-lo)/2) / (hi - lo) })
}

// unsharp is an unsharp mask: v + amount * (v - blur), with a 3 x 3 Gaussian blur.
func unsharp(gray []uint8, w, h int, amount float64) []uint8 {
	out := make([]uint8, len(gray))
	at := func(x, y int) int { return int(gray[min(h-1, max(0, y))*w+min(w-1, max(0, x))]) }
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			blur := at(x-1, y-1) + 2*at(x, y-1) + at(x+1, y-1) +
				2*at(x-1, y) + 4*at(x, y) + 2*at(x+1, y) +
				at(x-1, y+1) + 2*at(x, y+1) + at(x+1, y+1)
			b := float64(blur) / 16
			v := float64(gray[y*w+x])
			out[y*w+x] = uint8(min(255, max(0, math.Round(v+amount*(v-b)))))
		}
	}
	return out
}

// DitherTuned converts the (already adjusted) gray picture to black dots with the method
// (overridden by t.Method), then cleans the dots up as t asks. A nil t is Dither.
func DitherTuned(gray []uint8, w, h int, method string, level int, t *ImageTune) ([]bool, error) {
	var p ditherParams
	if t != nil {
		if err := t.Validate(); err != nil {
			return nil, err
		}
		if t.Method != "" {
			method = t.Method
		}
		if t.Level > 0 {
			level = t.Level
		}
		p = ditherParams{serpentine: t.Serpentine, cell: t.CellSize, angle: t.Angle}
	}
	out, err := ditherWith(gray, w, h, method, level, p)
	if err != nil || t == nil {
		return out, err
	}
	switch t.MinDot {
	case MinDotRemove:
		out = isolatedDots(out, w, h, false)
	case MinDotGrow:
		out = isolatedDots(out, w, h, true)
	}
	if t.MaxBlack > 0 {
		capBlack(out, w, h, t.MaxBlack)
	}
	return out, nil
}

// TuneAndDither is Adjust followed by DitherTuned: the whole conversion of a gray picture.
func TuneAndDither(gray []uint8, w, h int, method string, level int, t *ImageTune) ([]bool, error) {
	adj, err := t.Adjust(gray, w, h)
	if err != nil {
		return nil, err
	}
	return DitherTuned(adj, w, h, method, level, t)
}

// isolatedDots removes the black dots that have no black neighbour (8-connected), or with
// grow turns each of them into a 2 x 2 square (the dot, and its right, lower and lower-right
// neighbours, which are white since the dot is isolated).
func isolatedDots(in []bool, w, h int, grow bool) []bool {
	out := append([]bool(nil), in...)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if !in[y*w+x] {
				continue
			}
			alone := true
			for dy := -1; dy <= 1 && alone; dy++ {
				for dx := -1; dx <= 1; dx++ {
					nx, ny := x+dx, y+dy
					if (dx != 0 || dy != 0) && nx >= 0 && ny >= 0 && nx < w && ny < h && in[ny*w+nx] {
						alone = false
						break
					}
				}
			}
			if !alone {
				continue
			}
			if !grow {
				out[y*w+x] = false
				continue
			}
			for _, d := range [][2]int{{1, 0}, {0, 1}, {1, 1}} {
				if nx, ny := x+d[0], y+d[1]; nx < w && ny < h {
					out[ny*w+nx] = true
				}
			}
		}
	}
	return out
}

// capBlack thins the black areas until no 8 x 8 mm window (a centred 64 x 64 dot window, cut
// at the edges of the picture) holds more than limit percent black dots: in an area over the
// limit, an ordered pattern of black dots is turned white, as many as the excess needs (a
// solid block becomes a checker at 50%). It protects the head and the battery from a big
// solid block. Pass by pass, because thinning one area lowers the share of its neighbours.
func capBlack(black []bool, w, h, limit int) {
	const half = maxBlackWindow / 2
	sat := make([]int, (w+1)*(h+1)) // summed-area table of the black dots
	for pass := 0; pass < 8; pass++ {
		for y := 0; y < h; y++ {
			row := 0
			for x := 0; x < w; x++ {
				if black[y*w+x] {
					row++
				}
				sat[(y+1)*(w+1)+x+1] = sat[y*(w+1)+x+1] + row
			}
		}
		var remove []int
		for y := 0; y < h; y++ {
			y0, y1 := max(0, y-half), min(h, y+half)
			for x := 0; x < w; x++ {
				if !black[y*w+x] {
					continue
				}
				x0, x1 := max(0, x-half), min(w, x+half)
				n := sat[y1*(w+1)+x1] - sat[y0*(w+1)+x1] - sat[y1*(w+1)+x0] + sat[y0*(w+1)+x0]
				area := (x1 - x0) * (y1 - y0)
				if n*100 <= limit*area {
					continue
				}
				frac := 1 - float64(limit*area)/float64(n*100) // share of the black dots to remove
				if bayer8[y&7][x&7] < int(math.Ceil(frac*64)) {
					remove = append(remove, y*w+x)
				}
			}
		}
		if len(remove) == 0 {
			return
		}
		for _, i := range remove {
			black[i] = false
		}
	}
}
