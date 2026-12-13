package render

import (
	"fmt"
	"strings"
)

// Dithering methods of an image element.
const (
	DitherBayer     = "bayer"
	DitherFloyd     = "floyd"
	DitherThreshold = "threshold"

	DitherBayer4     = "bayer4"      // ordered, 4 x 4 matrix (16 levels)
	DitherAtkinson   = "atkinson"    // error diffusion that keeps highlights clean
	DitherStucki     = "stucki"      // error diffusion, 12 neighbours
	DitherJarvis     = "jarvis"      // error diffusion, 12 neighbours (Jarvis-Judice-Ninke)
	DitherSierra     = "sierra"      // error diffusion, 10 neighbours
	DitherSierraLite = "sierra_lite" // error diffusion, 3 neighbours
	DitherHalftone   = "halftone"    // clustered dots, like a newspaper
	DitherBlueNoise  = "bluenoise"   // threshold against a tileable blue-noise matrix
)

// DitherMethods lists every method, in the order the UI shows them.
var DitherMethods = []string{DitherBayer, DitherBayer4, DitherFloyd, DitherAtkinson, DitherStucki, DitherJarvis,
	DitherSierra, DitherSierraLite, DitherHalftone, DitherBlueNoise, DitherThreshold}

// ValidDither tells whether method is a dithering method ("" is the default, bayer).
func ValidDither(method string) bool {
	if method == "" {
		return true
	}
	for _, m := range DitherMethods {
		if m == method {
			return true
		}
	}
	return false
}

// errBadDither is the message for an unknown method.
func errBadDither(method string) error {
	return fmt.Errorf("Unknown dithering %q (use %s).", method, strings.Join(DitherMethods, ", "))
}

// bayer8 is the 8 x 8 ordered-dither matrix (values 0..63).
var bayer8 = func() (m [8][8]int) {
	m[0][0] = 0
	for n := 1; n < 8; n *= 2 { // grow the matrix 1x1 -> 2x2 -> 4x4 -> 8x8
		for y := 0; y < n; y++ {
			for x := 0; x < n; x++ {
				v := 4 * m[y][x]
				m[y][x], m[y][x+n], m[y+n][x], m[y+n][x+n] = v, v+2, v+3, v+1
			}
		}
	}
	return
}()

// bayerBlack tells whether the dot (x, y) of an area of uniform gray v (0 black .. 255
// white) is black: the share of black dots is 1 - v/255.
func bayerBlack(v uint8, x, y int) bool {
	// threshold of cell i of 64: (i + 0.5) / 64 of full scale, compared in integers
	return int(v)*64*2 < (2*bayer8[y&7][x&7]+1)*255
}

// ditherParams are the options of the methods that have some. The zero value is today's
// behaviour: Floyd-Steinberg scans left to right, the newer diffusions scan in serpentine.
type ditherParams struct {
	serpentine *bool
	cell       int  // halftone: cell size in dots (0 = 8)
	angle      *int // halftone: screen angle in degrees (nil = 45)
}

func (p ditherParams) serp(def bool) bool {
	if p.serpentine != nil {
		return *p.serpentine
	}
	return def
}

// Dither converts a w x h grayscale image (0 black .. 255 white, row by row) into black
// dots with the named method (see DitherMethods); level is the threshold of "threshold".
func Dither(gray []uint8, w, h int, method string, level int) ([]bool, error) {
	return ditherWith(gray, w, h, method, level, ditherParams{})
}

func ditherWith(gray []uint8, w, h int, method string, level int, p ditherParams) ([]bool, error) {
	if len(gray) != w*h {
		return nil, fmt.Errorf("dither: %d values for a %d x %d image", len(gray), w, h)
	}
	out := make([]bool, w*h)
	switch method {
	case "", DitherBayer:
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				out[y*w+x] = bayerBlack(gray[y*w+x], x, y)
			}
		}
	case DitherBayer4:
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				out[y*w+x] = int(gray[y*w+x])*16*2 < (2*bayer4[y&3][x&3]+1)*255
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
		diffuse(out, gray, w, h, kernelFloyd, p.serp(false))
	case DitherAtkinson:
		diffuse(out, gray, w, h, kernelAtkinson, p.serp(true))
	case DitherStucki:
		diffuse(out, gray, w, h, kernelStucki, p.serp(true))
	case DitherJarvis:
		diffuse(out, gray, w, h, kernelJarvis, p.serp(true))
	case DitherSierra:
		diffuse(out, gray, w, h, kernelSierra, p.serp(true))
	case DitherSierraLite:
		diffuse(out, gray, w, h, kernelSierraLite, p.serp(true))
	case DitherHalftone:
		cell, angle := p.cell, 45
		if cell == 0 {
			cell = 8
		}
		if p.angle != nil {
			angle = *p.angle
		}
		halftone(out, gray, w, h, cell, angle)
	case DitherBlueNoise:
		m := blueNoiseMatrix()
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				out[y*w+x] = int(gray[y*w+x])*blueN*blueN*2 < (2*int(m[(y%blueN)*blueN+x%blueN])+1)*255
			}
		}
	default:
		return nil, errBadDither(method)
	}
	return out, nil
}

// bayer4 is the 4 x 4 ordered-dither matrix (values 0..15), grown like bayer8.
var bayer4 = func() (m [4][4]int) {
	for n := 1; n < 4; n *= 2 {
		for y := 0; y < n; y++ {
			for x := 0; x < n; x++ {
				v := 4 * m[y][x]
				m[y][x], m[y][x+n], m[y+n][x], m[y+n][x+n] = v, v+2, v+3, v+1
			}
		}
	}
	return
}()
