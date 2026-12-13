package render

import (
	"math"
	"sync"
)

// ---- blue noise ------------------------------------------------------------------------
//
// The "bluenoise" method compares every dot with a 64 x 64 matrix of the ranks 0..4095 that
// tiles the picture. Blue noise has no low-frequency structure, so a gray area looks evenly
// grainy instead of showing the grid of an ordered dither or the worms of error diffusion,
// and (unlike error diffusion) it cannot smear.
//
// The matrix is not stored: it is generated once, on first use, by the void-and-cluster
// algorithm of Robert Ulichney (1993), on a torus so that it tiles:
//
//  1. Put 10% of the cells in a binary pattern, at positions from a fixed pseudo-random
//     sequence (splitmix64, constant seed). The "energy" of a cell is the sum of a Gaussian
//     (sigma 1.5 cells) over the set cells around it. Repeatedly move the set cell of highest
//     energy (the tightest cluster) to the unset cell of lowest energy (the largest void)
//     until that move would put it back.
//  2. Rank the set cells from the last to the first by removing, each time, the one of highest
//     energy: they get the ranks N0-1 .. 0.
//  3. Starting again from the stable pattern, give the next rank to the largest void and set
//     it, until every cell has a rank (0 .. 4095).
//
// Energies are integers (the Gaussian scaled by 2^20), and ties go to the lowest index, so
// the matrix is identical on every platform and run (a test pins its checksum).

const blueN = 64

var (
	blueOnce sync.Once
	blueMat  *[blueN * blueN]uint16
)

func blueNoiseMatrix() *[blueN * blueN]uint16 {
	blueOnce.Do(func() { blueMat = genBlueNoise() })
	return blueMat
}

func genBlueNoise() *[blueN * blueN]uint16 {
	const (
		n      = blueN * blueN
		radius = 6
		sigma  = 1.5
	)
	var kern [2*radius + 1][2*radius + 1]int64
	for dy := -radius; dy <= radius; dy++ {
		for dx := -radius; dx <= radius; dx++ {
			kern[dy+radius][dx+radius] = int64(math.Round(math.Exp(-float64(dx*dx+dy*dy)/(2*sigma*sigma)) * (1 << 20)))
		}
	}
	energy := make([]int64, n)
	set := make([]bool, n)
	apply := func(i int, sign int64) {
		x, y := i%blueN, i/blueN
		for dy := -radius; dy <= radius; dy++ {
			row := ((y + dy + blueN) % blueN) * blueN
			for dx := -radius; dx <= radius; dx++ {
				energy[row+(x+dx+blueN)%blueN] += sign * kern[dy+radius][dx+radius]
			}
		}
	}
	tightest := func() int { // set cell of highest energy
		best := -1
		for i := 0; i < n; i++ {
			if set[i] && (best < 0 || energy[i] > energy[best]) {
				best = i
			}
		}
		return best
	}
	largestVoid := func() int { // unset cell of lowest energy
		best := -1
		for i := 0; i < n; i++ {
			if !set[i] && (best < 0 || energy[i] < energy[best]) {
				best = i
			}
		}
		return best
	}

	state := uint64(0x9E3779B97F4A7C15)
	next := func() uint64 { // splitmix64
		state += 0x9E3779B97F4A7C15
		z := state
		z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9
		z = (z ^ (z >> 27)) * 0x94D049BB133111EB
		return z ^ (z >> 31)
	}
	ones := n / 10
	for placed := 0; placed < ones; {
		i := int(next() % n)
		if !set[i] {
			set[i] = true
			apply(i, 1)
			placed++
		}
	}
	for iter := 0; iter < n; iter++ { // phase 1: spread the initial pattern
		c := tightest()
		set[c] = false
		apply(c, -1)
		v := largestVoid()
		set[v] = true
		apply(v, 1)
		if v == c {
			break
		}
	}
	initial := append([]bool(nil), set...)

	rank := new([n]uint16)
	for r := ones - 1; r >= 0; r-- { // phase 2: rank the initial cells, tightest first
		c := tightest()
		rank[c] = uint16(r)
		set[c] = false
		apply(c, -1)
	}
	copy(set, initial) // phase 3: rank the rest, largest void first
	clear(energy)
	for i := 0; i < n; i++ {
		if set[i] {
			apply(i, 1)
		}
	}
	for r := ones; r < n; r++ {
		v := largestVoid()
		rank[v] = uint16(r)
		set[v] = true
		apply(v, 1)
	}
	return rank
}

// ---- clustered-dot halftone --------------------------------------------------------------
//
// A rotated screen: every dot gets the value of a spot function, high at the centre of a
// cell and low between cells. The darker the gray, the lower the spot values that print, so
// black dots grow around the cell centres. The spot values are turned into their rank among
// all values of the screen, so a gray of v prints (255 - v) / 255 of the dots black whatever
// the angle (the rank table is measured on a 256 x 256 patch of the screen).

const (
	halftonePatch = 256
	halftoneBins  = 1024
)

type screenKey struct{ cell, angle int }

var screenCache sync.Map // screenKey -> *[halftoneBins]float64

func spot(x, y int, cell float64, sin, cos float64) float64 {
	fx, fy := float64(x)+0.5, float64(y)+0.5
	u := (fx*cos + fy*sin) / cell
	v := (-fx*sin + fy*cos) / cell
	return 0.5 + (math.Cos(2*math.Pi*u)+math.Cos(2*math.Pi*v))/4
}

func spotBin(s float64) int { return min(halftoneBins-1, max(0, int(s*halftoneBins))) }

// screenRanks returns, per spot bin, the share of the screen whose spot value is higher: 0
// for the very centre of a cell, close to 1 between cells.
func screenRanks(cell, angle int) *[halftoneBins]float64 {
	key := screenKey{cell, angle}
	if r, ok := screenCache.Load(key); ok {
		return r.(*[halftoneBins]float64)
	}
	sin, cos := math.Sincos(float64(angle) * math.Pi / 180)
	var hist [halftoneBins]int
	for y := 0; y < halftonePatch; y++ {
		for x := 0; x < halftonePatch; x++ {
			hist[spotBin(spot(x, y, float64(cell), sin, cos))]++
		}
	}
	r := new([halftoneBins]float64)
	total := float64(halftonePatch * halftonePatch)
	above := 0 // samples in higher bins
	for b := halftoneBins - 1; b >= 0; b-- {
		r[b] = (float64(above) + float64(hist[b])/2) / total
		above += hist[b]
	}
	screenCache.Store(key, r)
	return r
}

func halftone(out []bool, gray []uint8, w, h, cell, angle int) {
	ranks := screenRanks(cell, angle)
	sin, cos := math.Sincos(float64(angle) * math.Pi / 180)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := gray[y*w+x]
			switch v {
			case 255:
				continue
			case 0:
				out[y*w+x] = true
				continue
			}
			r := ranks[spotBin(spot(x, y, float64(cell), sin, cos))]
			out[y*w+x] = r*255 < float64(255-int(v))
		}
	}
}
