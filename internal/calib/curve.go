// Package calib calibrates the tone response of the printer. The P1 prints only black
// dots, so a gray is a pattern of dots, and the heat and the paper make the pattern print
// darker or lighter than it should (dot gain). The user prints a ramp of 16 gray patches,
// says which ideal gray each printed patch looks like, and the answers become a tone curve:
// a 256-entry table that is applied to a picture before it is dithered, so that a gray v
// prints like v.
package calib

import (
	"errors"
	"fmt"
	"math"
	"sort"
)

// Patches is the number of gray patches of the ramp.
const Patches = 16

// PatchGray is the gray (0 black .. 255 white) of patch i: patch 0 is white and patch 15
// black, evenly spaced (17 apart).
func PatchGray(i int) int { return 255 - 17*i }

// LUTFromRatings builds the tone-correction table from what the user saw. ratings[i] is the
// number (0..15) of the ideal patch that the printed patch i looks like. The result maps a
// wanted gray to the gray to feed to the dithering so that it prints like the wanted one.
//
// Math: the measurement is a function f from the gray fed to the printer, L_i = PatchGray(i),
// to the gray it printed as, P_i = PatchGray(ratings[i]). A printer cannot print a lighter
// gray from a darker input, so f is monotonic: the answers are made so by isotonic regression
// (pool adjacent violators: the mean replaces the answers that go the wrong way). Patches
// that came out equal are one plateau and count with the mean of their inputs. The table is
// the inverse of f, c = f^-1, found by linear interpolation between those points; outside
// the range the printer reaches (a black that prints as a dark gray) it keeps the end values.
// A printer that prints as it should gives the identity table.
func LUTFromRatings(ratings []int) ([256]uint8, error) {
	var lut [256]uint8
	if len(ratings) != Patches {
		return lut, fmt.Errorf("Give a rating for each of the %d patches.", Patches)
	}
	for _, r := range ratings {
		if r < 0 || r >= Patches {
			return lut, fmt.Errorf("A rating must be between 0 and %d.", Patches-1)
		}
	}
	// points by increasing input gray: patch 15 (black) first
	type block struct {
		sumP, sumL float64
		n          int
	}
	var blocks []block
	for i := Patches - 1; i >= 0; i-- {
		blocks = append(blocks, block{float64(PatchGray(ratings[i])), float64(PatchGray(i)), 1})
		for len(blocks) > 1 {
			a, b := blocks[len(blocks)-2], blocks[len(blocks)-1]
			if a.sumP/float64(a.n) <= b.sumP/float64(b.n) {
				break
			}
			blocks = append(blocks[:len(blocks)-2], block{a.sumP + b.sumP, a.sumL + b.sumL, a.n + b.n})
		}
	}
	// knots (printed gray, input gray), plateaus of equal printed gray merged
	type knot struct{ p, l float64 }
	var knots []knot
	var plateau []block
	flush := func() {
		if len(plateau) == 0 {
			return
		}
		var sumL float64
		var n int
		for _, b := range plateau {
			sumL += b.sumL
			n += b.n
		}
		p := plateau[0].sumP / float64(plateau[0].n)
		knots = append(knots, knot{p, sumL / float64(n)})
		plateau = plateau[:0]
	}
	for _, b := range blocks {
		if len(plateau) > 0 && math.Abs(b.sumP/float64(b.n)-plateau[0].sumP/float64(plateau[0].n)) > 1e-9 {
			flush()
		}
		plateau = append(plateau, b)
	}
	flush()
	if len(knots) < 2 {
		return lut, errors.New("All the printed patches look the same, so no curve can be made. Rate each patch by the gray it looks like.")
	}
	for x := 0; x < 256; x++ {
		fx := float64(x)
		var v float64
		switch {
		case fx <= knots[0].p:
			v = knots[0].l
		case fx >= knots[len(knots)-1].p:
			v = knots[len(knots)-1].l
		default:
			j := sort.Search(len(knots), func(k int) bool { return knots[k].p > fx }) // knots[j-1].p <= fx < knots[j].p
			a, b := knots[j-1], knots[j]
			v = a.l + (b.l-a.l)*(fx-a.p)/(b.p-a.p)
		}
		lut[x] = uint8(math.Round(v))
		if x > 0 && lut[x] < lut[x-1] {
			lut[x] = lut[x-1]
		}
	}
	return lut, nil
}

// IdentityLUT is the table of a printer that prints every gray as it is.
func IdentityLUT() (l [256]uint8) {
	for i := range l {
		l[i] = uint8(i)
	}
	return
}
