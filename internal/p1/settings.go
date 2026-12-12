// Package p1 holds the ToPrint P1 printer core: settings, history and the TSPL job
// format. It is a port of desktop/label_studio.py and must stay byte-identical to it.
//
// The job recipe (command order, inverted bitmap bits, CRLF line ends) was recovered
// by TiMini-Print, Apache-2.0: https://github.com/Dejniel/TiMini-Print
// (timiniprint/protocol/families/toprint_tspl/core.py). See docs/protocol-p1.md.
package p1

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
)

const (
	DotsPerMM = 8   // 203 dpi
	HeadDots  = 384 // P1 print head width (48 mm)
)

// DataDir is %APPDATA%\P1LabelStudio (home directory if APPDATA is unset). Tests may override it.
var DataDir = defaultDataDir()

func defaultDataDir() string {
	base := os.Getenv("APPDATA")
	if base == "" {
		base, _ = os.UserHomeDir()
	}
	return filepath.Join(base, "P1LabelStudio")
}

// Settings mirrors the Python dataclass; JSON names are identical.
type Settings struct {
	Connection  string  `json:"connection"` // "bluetooth", "com" or "ble"
	MAC         string  `json:"mac"`
	Channel     int     `json:"channel"`
	ComPort     string  `json:"com_port"`
	LabelWMM    float64 `json:"label_w_mm"`
	LabelHMM    float64 `json:"label_h_mm"`
	GapMM       float64 `json:"gap_mm"`
	Paper       string  `json:"paper"` // "gap" | "continuous" | "black_mark"
	Density     int     `json:"density"`
	Speed       int     `json:"speed"`
	CaptionSize int     `json:"caption_size"`
}

// DefaultSettings returns the Python defaults.
func DefaultSettings() Settings {
	return Settings{
		Connection: "bluetooth", Channel: 1, ComPort: "COM5",
		LabelWMM: 50, LabelHMM: 60, GapMM: 3, Paper: "gap",
		Density: 9, Speed: 6, CaptionSize: 34,
	}
}

// SettingsPath is the settings file shared with the Python app.
func SettingsPath() string { return filepath.Join(DataDir, "settings.json") }

// LoadSettings reads the settings file. Missing keys keep their defaults, unknown keys
// are ignored, and a missing or invalid file gives the defaults.
func LoadSettings() Settings {
	s := DefaultSettings()
	raw, err := os.ReadFile(SettingsPath())
	if err != nil {
		return DefaultSettings()
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return DefaultSettings()
	}
	return s
}

// Save writes the settings file (indent 2, like Python).
func (s Settings) Save() error {
	if err := os.MkdirAll(DataDir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(SettingsPath(), b, 0o644)
}

// roundHalfEven is Python's round() (banker's rounding) to an int.
func roundHalfEven(v float64) int { return int(math.RoundToEven(v)) }

// PrintWDots is the printable width: the label width capped to the 384-dot head.
func (s Settings) PrintWDots() int {
	return min(HeadDots, roundHalfEven(s.LabelWMM*DotsPerMM))
}

// PrintHDots is the printable height in dots.
func (s Settings) PrintHDots() int { return roundHalfEven(s.LabelHMM * DotsPerMM) }
