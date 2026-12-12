package p1_test

import (
	"bytes"
	"encoding/hex"
	"os"
	"reflect"
	"strings"
	"testing"

	"p1labelstudio/internal/golden"
	"p1labelstudio/internal/p1"
)

type jobCase struct {
	Name     string      `json:"name"`
	Settings p1.Settings `json:"settings"`
	Copies   int         `json:"copies"`
	Input    string      `json:"input"`
	Output   string      `json:"output"`
}

func TestBuildJobGolden(t *testing.T) {
	var cases []jobCase
	golden.JSON(t, &cases, "job", "manifest.json")
	if len(cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			img := golden.Bitmap(t, "job", c.Input)
			if img.W != c.Settings.PrintWDots() || img.H != c.Settings.PrintHDots() {
				t.Fatalf("input is %dx%d, settings say %dx%d", img.W, img.H, c.Settings.PrintWDots(), c.Settings.PrintHDots())
			}
			got := p1.BuildJob(img, c.Settings, c.Copies)
			want := golden.Bytes(t, "job", c.Output)
			if !bytes.Equal(got, want) {
				t.Fatalf("job differs (got %d bytes, want %d)\n got head: %q\nwant head: %q", len(got), len(want), head(got), head(want))
			}
		})
	}
}

func head(b []byte) []byte { return b[:min(len(b), 120)] }

func TestDecodeStatusGolden(t *testing.T) {
	var cases []struct {
		InputHex string   `json:"input_hex"`
		Output   []string `json:"output"`
	}
	golden.JSON(t, &cases, "status.json")
	for _, c := range cases {
		in, _ := hex.DecodeString(c.InputHex)
		if got := p1.DecodeStatus(in); !reflect.DeepEqual(got, c.Output) {
			t.Errorf("%s: got %v want %v", c.InputHex, got, c.Output)
		}
	}
}

func TestPrintDotsBankersRounding(t *testing.T) {
	// 0.0625 mm * 8 = 0.5 -> 0 ; 0.1875 * 8 = 1.5 -> 2 ; 0.3125*8 = 2.5 -> 2 (Python round)
	s := p1.DefaultSettings()
	for _, c := range []struct {
		mm   float64
		want int
	}{{0.0625, 0}, {0.1875, 2}, {0.3125, 2}, {50, 384}, {40, 320}, {25.5, 204}} {
		s.LabelWMM, s.LabelHMM = c.mm, c.mm
		if got := s.PrintHDots(); got != c.want && c.mm < 48 {
			t.Errorf("H(%v)=%d want %d", c.mm, got, c.want)
		}
	}
	s.LabelWMM = 60
	if s.PrintWDots() != 384 {
		t.Error("width not capped")
	}
}

func TestSettingsRoundTrip(t *testing.T) {
	old := p1.DataDir
	p1.DataDir = t.TempDir()
	defer func() { p1.DataDir = old }()

	if got := p1.LoadSettings(); got != p1.DefaultSettings() {
		t.Fatalf("missing file: %+v", got)
	}
	s := p1.DefaultSettings()
	s.MAC, s.Density, s.LabelWMM = "AA:BB:CC:DD:EE:FF", 12, 40
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	if got := p1.LoadSettings(); got != s {
		t.Fatalf("round trip: %+v", got)
	}
	// unknown keys ignored, missing keys default (file written by an older/newer Python)
	os.WriteFile(p1.SettingsPath(), []byte(`{"mac":"X","bogus":1,"label_w_mm":30}`), 0o644)
	got := p1.LoadSettings()
	want := p1.DefaultSettings()
	want.MAC, want.LabelWMM = "X", 30
	if got != want {
		t.Fatalf("partial: %+v", got)
	}
	os.WriteFile(p1.SettingsPath(), []byte(`{not json`), 0o644)
	if p1.LoadSettings() != p1.DefaultSettings() {
		t.Fatal("invalid file should give defaults")
	}
}

func TestHistory(t *testing.T) {
	old := p1.DataDir
	p1.DataDir = t.TempDir()
	defer func() { p1.DataDir = old }()

	h := p1.LoadHistory()
	for i := 0; i < 2003; i++ {
		e := p1.NewHistoryEntry("qr", "cap é", 2)
		e.QR = string(rune('a' + i%26))
		if err := h.Add(e); err != nil {
			t.Fatal(err)
		}
	}
	if len(h.Entries) != 2000 {
		t.Fatalf("len=%d", len(h.Entries))
	}
	h2 := p1.LoadHistory()
	if len(h2.Entries) != 2000 || !reflect.DeepEqual(h2.Entries[0], h.Entries[0]) || h2.Entries[0].Caption != "cap é" {
		t.Fatal("reload mismatch")
	}
	// Python-written entry without "when": defaults; unknown key: whole history dropped
	os.WriteFile(p1.HistoryPath(), []byte(`[{"qr":"x"}]`), 0o644)
	e := p1.LoadHistory().Entries
	if len(e) != 1 || e[0].Copies != 1 || !e[0].OK || e[0].When == "" {
		t.Fatalf("%+v", e)
	}
	os.WriteFile(p1.HistoryPath(), []byte(`[{"qr":"x","extra":1}]`), 0o644)
	if len(p1.LoadHistory().Entries) != 0 {
		t.Fatal("unknown key should empty the history, like Python")
	}
}

func TestHistoryRemoveClear(t *testing.T) {
	old := p1.DataDir
	p1.DataDir = t.TempDir()
	defer func() { p1.DataDir = old }()

	h := p1.LoadHistory()
	fill := func() {
		h.Entries = nil
		for _, q := range []string{"e", "d", "c", "b", "a"} { // Add puts newest first: a, b, c, d, e
			if err := h.Add(p1.NewHistoryEntry(q, "", 1)); err != nil {
				t.Fatal(err)
			}
		}
	}
	qrs := func(es []p1.HistoryEntry) string {
		s := ""
		for _, e := range es {
			s += e.QR
		}
		return s
	}
	fill()
	if err := h.Remove([]int{1}); err != nil || qrs(h.Entries) != "acde" || qrs(p1.LoadHistory().Entries) != "acde" {
		t.Fatalf("remove one: %v %q", err, qrs(h.Entries))
	}
	fill()
	if err := h.Remove([]int{4, 0, 2, 2}); err != nil || qrs(h.Entries) != "bd" || qrs(p1.LoadHistory().Entries) != "bd" {
		t.Fatalf("remove several: %v %q", err, qrs(h.Entries))
	}
	fill()
	for _, bad := range [][]int{{5}, {-1}, {0, 2, 9}} {
		if err := h.Remove(bad); err == nil || qrs(h.Entries) != "abcde" || qrs(p1.LoadHistory().Entries) != "abcde" {
			t.Fatalf("out of range %v: %v %q", bad, err, qrs(h.Entries))
		}
	}
	if err := h.Remove(nil); err != nil || len(h.Entries) != 5 {
		t.Fatal("empty remove")
	}
	if err := h.Clear(); err != nil || len(h.Entries) != 0 || len(p1.LoadHistory().Entries) != 0 {
		t.Fatal("clear")
	}
	if raw, _ := os.ReadFile(p1.HistoryPath()); strings.TrimSpace(string(raw)) != "[]" {
		t.Errorf("file after clear: %q", raw)
	}
}
