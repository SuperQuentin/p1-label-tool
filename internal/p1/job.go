package p1

import (
	"fmt"
	"sort"
	"strings"
)

var paperByte = map[string]byte{"continuous": 1, "gap": 2, "black_mark": 3}

// fmtMM is Python's f"{v:.2f}".rstrip("0").rstrip(".") or "0".
func fmtMM(v float64) string {
	s := strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", v), "0"), ".")
	if s == "" {
		return "0"
	}
	return s
}

// BuildJob returns the ToPrint P1 TSPL job (same order as TiMini-Print's build_p1_job).
// Pillow's mode "1" packing (MSB first, 1 = white) is exactly the P1's inverted BITMAP
// mode 0 convention, so the bitmap bytes are sent as they are.
func BuildJob(img *Bitmap, s Settings, copies int) []byte {
	w, h := img.W, img.H
	cmd := func(t string) []byte { return []byte(t + "\r\n") }

	paper := s.Paper
	if _, ok := paperByte[paper]; !ok {
		paper = "gap"
	}
	job := []byte{0x10, 0xff, 0x10, 0x03, paperByte[paper]}
	heightExtra := 0.0
	if paper == "continuous" {
		heightExtra = 5.0
	}
	job = append(job, cmd(fmt.Sprintf("SIZE %s mm,%s mm", fmtMM(float64(w)/DotsPerMM), fmtMM(float64(h)/DotsPerMM+heightExtra)))...)
	job = append(job, cmd("DIRECTION 0,0")...)
	sensor := "GAP"
	if paper == "black_mark" {
		sensor = "BLINE"
	}
	gap := s.GapMM
	if paper == "continuous" {
		gap = 0
	}
	job = append(job, cmd(fmt.Sprintf("%s %s mm,0 mm", sensor, fmtMM(gap)))...)
	job = append(job, cmd("SET RIBBON OFF")...)
	job = append(job, cmd(fmt.Sprintf("DENSITY %d", max(0, min(15, s.Density))))...)
	job = append(job, cmd("REFERENCE 0,0")...)
	if paper == "gap" {
		job = append(job, cmd(fmt.Sprintf("SPEED %d", s.Speed))...)
	}
	job = append(job, cmd("CLS")...)
	job = append(job, fmt.Sprintf("BITMAP 0,0,%d,%d,0,", (w+7)/8, h)...)
	job = append(job, img.Pix...)
	job = append(job, "\r\n\r\n"...)
	job = append(job, cmd(fmt.Sprintf("PRINT 1,%d", max(1, copies)))...)
	return job
}

// DecodeStatus decodes unsolicited status bytes; 0xAA prefixes a 2-byte mode reply.
// The result is sorted and never nil.
func DecodeStatus(data []byte) []string {
	errs := map[string]bool{}
	skip := false
	for _, b := range data {
		if skip {
			skip = false
			continue
		}
		if b == 0xAA {
			skip = true
			continue
		}
		if b&0x01 != 0 {
			errs["paper out"] = true
		}
		if b&0x02 != 0 {
			errs["cover open"] = true
		}
		if b&0x05 == 0x05 {
			errs["low battery"] = true
		}
	}
	out := make([]string, 0, len(errs))
	for e := range errs {
		out = append(out, e)
	}
	sort.Strings(out)
	return out
}
