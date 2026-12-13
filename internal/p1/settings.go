// Package p1 holds the ToPrint P1 printer core: settings, history and the TSPL job
// format. It is a port of the original Python app (desktop/label_studio.py, removed
// after commit 3ca8fe5) and must stay byte-identical to it.
//
// The job recipe (command order, inverted bitmap bits, CRLF line ends) was recovered
// by TiMini-Print, Apache-2.0: https://github.com/Dejniel/TiMini-Print
// (timiniprint/protocol/families/toprint_tspl/core.py). See docs/protocol-p1.md.
package p1

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"runtime"
)

const (
	DotsPerMM = 8   // 203 dpi
	HeadDots  = 384 // P1 print head width (48 mm)
)

// DataDir is <user config dir>/P1LabelStudio: %APPDATA% on Windows, ~/Library/Application
// Support on macOS, $XDG_CONFIG_HOME or ~/.config on Linux. Tests may override it.
var DataDir = defaultDataDir()

func defaultDataDir() string {
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		base, _ = os.UserHomeDir()
	}
	return filepath.Join(base, "P1LabelStudio")
}

// Settings mirrors the Python dataclass; JSON names are identical.
type Settings struct {
	Connection  string  `json:"connection"` // "bluetooth", "com", "ble" or "cloud"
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

	// Label type (see internal/labeltypes). Zero values mean a plain portrait
	// rectangle without offset, which is what the settings had before these fields existed.
	LabelType      string  `json:"label_type"`       // catalog id, "custom" or ""
	Shape          string  `json:"shape"`            // rect | rounded | round | cable_flag | continuous
	CornerRadiusMM float64 `json:"corner_radius_mm"` // rounded only
	BodyMM         float64 `json:"body_mm"`          // cable_flag: length of the printed body along the feed
	FaceWMM        float64 `json:"face_w_mm"`        // cable_flag: width of each of the two faces (across the head)
	TailMM         float64 `json:"tail_mm"`          // cable_flag: unprinted wrap part, along the feed
	TailWMM        float64 `json:"tail_w_mm"`        // cable_flag: width of the tail strip
	TailFirst      bool    `json:"tail_first"`       // cable_flag: the tail leaves the printer before the body
	TailSide       string  `json:"tail_side"`        // cable_flag: left | right half of the head carrying the tail (face A)
	Orientation    string  `json:"orientation"`      // portrait | landscape
	XOffsetMM      float64 `json:"x_offset_mm"`      // horizontal calibration, -10..10
	FoldLine       bool    `json:"fold_line"`        // cable_flag: draw a dotted fold line

	// Cloud printer (Connection "cloud"): labels are queued on a p1server, which renders
	// them with its own profile of the printer. The token is kept in this file as plain text.
	CloudURL     string `json:"cloud_url"`
	CloudToken   string `json:"cloud_token"`
	CloudPrinter string `json:"cloud_printer"`
}

// DefaultSettings returns the Python defaults.
func DefaultSettings() Settings {
	conn, com := "bluetooth", "COM5" // Bluetooth Classic and COM5 are Windows things
	if runtime.GOOS != "windows" {
		conn, com = "ble", ""
	}
	return Settings{
		Connection: conn, Channel: 1, ComPort: com,
		LabelWMM: 50, LabelHMM: 60, GapMM: 3, Paper: "gap",
		Density: 9, Speed: 6, CaptionSize: 34,
		LabelType: "rect-50x60", Shape: "rect", Orientation: "portrait", TailSide: "left",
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

// Landscape reports whether the content is laid out sideways on the label.
func (s Settings) Landscape() bool { return s.Orientation == "landscape" }

// XOffsetDots is the horizontal calibration in dots (positive = right).
func (s Settings) XOffsetDots() int { return roundHalfEven(s.XOffsetMM * DotsPerMM) }

// CheckHeat validates a per-label heat override: density 0..15 and speed 1..30 (nil = the
// setting of the printer).
func CheckHeat(density, speed *int) error {
	if density != nil && (*density < 0 || *density > 15) {
		return errors.New("The density must be between 0 and 15.")
	}
	if speed != nil && (*speed < 1 || *speed > 30) {
		return errors.New("The speed must be between 1 and 30.")
	}
	return nil
}

// WithHeat returns a copy of the settings with the density and speed of one label (nil keeps
// the printer's). BuildJob is given this copy, so the job carries the label's own heat.
func (s Settings) WithHeat(density, speed *int) Settings {
	if density != nil {
		s.Density = max(0, min(15, *density))
	}
	if speed != nil {
		s.Speed = *speed
	}
	return s
}
