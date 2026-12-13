package render

// Error-diffusion dithering. One engine runs every kernel: the quantisation error of a dot
// is shared with its neighbours in integer arithmetic (error * weight / denominator, rounded
// toward zero). The Floyd-Steinberg kernel scanned left to right reproduces, bit for bit,
// the original implementation of Dither, so existing labels print as they always did.

type tap struct{ dx, dy, w int }

type kernel struct {
	den  int
	taps []tap
}

var (
	kernelFloyd = kernel{16, []tap{{1, 0, 7}, {-1, 1, 3}, {0, 1, 5}, {1, 1, 1}}}
	// Atkinson passes on only 6/8 of the error: highlights and shadows come out cleaner.
	kernelAtkinson = kernel{8, []tap{{1, 0, 1}, {2, 0, 1}, {-1, 1, 1}, {0, 1, 1}, {1, 1, 1}, {0, 2, 1}}}
	kernelStucki   = kernel{42, []tap{{1, 0, 8}, {2, 0, 4},
		{-2, 1, 2}, {-1, 1, 4}, {0, 1, 8}, {1, 1, 4}, {2, 1, 2},
		{-2, 2, 1}, {-1, 2, 2}, {0, 2, 4}, {1, 2, 2}, {2, 2, 1}}}
	kernelJarvis = kernel{48, []tap{{1, 0, 7}, {2, 0, 5},
		{-2, 1, 3}, {-1, 1, 5}, {0, 1, 7}, {1, 1, 5}, {2, 1, 3},
		{-2, 2, 1}, {-1, 2, 3}, {0, 2, 5}, {1, 2, 3}, {2, 2, 1}}}
	kernelSierra = kernel{32, []tap{{1, 0, 5}, {2, 0, 3},
		{-2, 1, 2}, {-1, 1, 4}, {0, 1, 5}, {1, 1, 4}, {2, 1, 2},
		{-1, 2, 2}, {0, 2, 3}, {1, 2, 2}}}
	kernelSierraLite = kernel{4, []tap{{1, 0, 2}, {-1, 1, 1}, {0, 1, 1}}}
)

// diffuse fills out (true = black) from gray. With serp the odd rows are scanned right to
// left and the kernel is mirrored, which removes the diagonal worms of a one-way scan.
func diffuse(out []bool, gray []uint8, w, h int, k kernel, serp bool) {
	const pad = 2
	rows := [3][]int{make([]int, w+2*pad), make([]int, w+2*pad), make([]int, w+2*pad)} // errors of rows y, y+1, y+2
	for y := 0; y < h; y++ {
		rev := serp && y&1 == 1
		for i := 0; i < w; i++ {
			x := i
			if rev {
				x = w - 1 - i
			}
			v := int(gray[y*w+x]) + rows[0][x+pad]
			q := 255
			if v < 128 {
				q = 0
				out[y*w+x] = true
			}
			e := v - q
			if e == 0 {
				continue
			}
			for _, t := range k.taps {
				dx := t.dx
				if rev {
					dx = -dx
				}
				rows[t.dy][x+dx+pad] += e * t.w / k.den
			}
		}
		rows[0], rows[1], rows[2] = rows[1], rows[2], rows[0]
		clear(rows[2])
	}
}
