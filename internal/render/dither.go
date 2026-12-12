package render

import "fmt"

// Dithering methods of an image element.
const (
	DitherBayer     = "bayer"
	DitherFloyd     = "floyd"
	DitherThreshold = "threshold"
)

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

// Dither converts a w x h grayscale image (0 black .. 255 white, row by row) into black
// dots: "bayer" (ordered, the default), "floyd" (Floyd-Steinberg error diffusion) or
// "threshold" (black below level).
func Dither(gray []uint8, w, h int, method string, level int) ([]bool, error) {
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
	case DitherThreshold:
		if level <= 0 {
			level = 128
		}
		for i, v := range gray {
			out[i] = int(v) < level
		}
	case DitherFloyd:
		cur, next := make([]int, w+2), make([]int, w+2) // error rows, padded by one on each side
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				v := int(gray[y*w+x]) + cur[x+1]
				q := 255
				if v < 128 {
					q = 0
					out[y*w+x] = true
				}
				e := v - q
				cur[x+2] += e * 7 / 16
				next[x] += e * 3 / 16
				next[x+1] += e * 5 / 16
				next[x+2] += e / 16
			}
			cur, next = next, cur
			clear(next)
		}
	default:
		return nil, fmt.Errorf("Unknown dithering %q (use bayer, floyd or threshold).", method)
	}
	return out, nil
}
