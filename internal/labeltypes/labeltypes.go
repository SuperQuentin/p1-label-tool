// Package labeltypes is the catalog of label rolls the P1 can print on (rectangles,
// rounded, round, cable flags, continuous paper, black-mark tags) and the rules that
// make a label definition valid. The catalog is embedded JSON (types.json).
package labeltypes

import (
	"embed"
	"encoding/json"
	"fmt"
	"math"
	"sync"

	"p1labelstudio/internal/p1"
)

//go:embed types.json
var catalogFS embed.FS

// Shapes.
const (
	ShapeRect       = "rect"
	ShapeRounded    = "rounded"
	ShapeRound      = "round"
	ShapeCableFlag  = "cable_flag"
	ShapeContinuous = "continuous"
)

// Custom is the id of the user-defined type.
const Custom = "custom"

// Limits.
const (
	MinWidthMM  = 10
	MaxWidthMM  = 57
	MinHeightMM = 5
	MaxHeightMM = 500
	MaxGapMM    = 10
	MaxDiameter = 50
)

// Type is one label definition. WidthMM runs across the print head, HeightMM along the
// feed (for cable flags: both faces plus the tail; for continuous paper: the default length).
type Type struct {
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	Category       string  `json:"category"`
	Shape          string  `json:"shape"`
	WidthMM        float64 `json:"width_mm"`
	HeightMM       float64 `json:"height_mm"`
	GapMM          float64 `json:"gap_mm"`
	Paper          string  `json:"paper"` // gap | continuous | black_mark
	CornerRadiusMM float64 `json:"corner_radius_mm,omitempty"`
	BodyMM         float64 `json:"body_mm,omitempty"`   // cable_flag: printed body along the feed
	FaceWMM        float64 `json:"face_w_mm,omitempty"` // cable_flag: width of each of the two faces
	TailMM         float64 `json:"tail_mm,omitempty"`   // cable_flag: unprinted tail along the feed
	TailWMM        float64 `json:"tail_w_mm,omitempty"` // cable_flag: width of the tail strip
	Editable       bool    `json:"editable,omitempty"`  // the user may change the size (flags, continuous, custom)
	Description    string  `json:"description"`
}

var (
	once    sync.Once
	catalog []Type
	loadErr error
)

func load() {
	raw, err := catalogFS.ReadFile("types.json")
	if err != nil {
		loadErr = err
		return
	}
	if err := json.Unmarshal(raw, &catalog); err != nil {
		loadErr = fmt.Errorf("label type catalog: %w", err)
		return
	}
	seen := map[string]bool{}
	for i := range catalog {
		Normalize(&catalog[i])
		if err := Validate(catalog[i]); err != nil {
			loadErr = fmt.Errorf("label type %q: %w", catalog[i].ID, err)
			return
		}
		if seen[catalog[i].ID] {
			loadErr = fmt.Errorf("label type %q is listed twice", catalog[i].ID)
			return
		}
		seen[catalog[i].ID] = true
	}
}

// All returns a copy of the catalog in display order.
func All() ([]Type, error) {
	once.Do(load)
	if loadErr != nil {
		return nil, loadErr
	}
	return append([]Type(nil), catalog...), nil
}

// ByID returns the catalog entry with the id.
func ByID(id string) (Type, bool) {
	all, err := All()
	if err != nil {
		return Type{}, false
	}
	for _, t := range all {
		if t.ID == id {
			return t, true
		}
	}
	return Type{}, false
}

// Categories lists the categories in order of first appearance.
func Categories() []string {
	all, _ := All()
	var out []string
	seen := map[string]bool{}
	for _, t := range all {
		if !seen[t.Category] {
			seen[t.Category] = true
			out = append(out, t.Category)
		}
	}
	return out
}

// Normalize derives the fields that follow from others: a round label is as high as it
// is wide, a cable flag is two faces wide and body plus tail long, continuous paper has no gap.
func Normalize(t *Type) {
	switch t.Shape {
	case ShapeRound:
		t.HeightMM = t.WidthMM
	case ShapeCableFlag:
		t.WidthMM = 2 * t.FaceWMM
		t.HeightMM = t.BodyMM + t.TailMM
	case ShapeContinuous:
		t.Paper = "continuous"
	}
	if t.Paper == "continuous" {
		t.GapMM = 0
	}
}

func finite(vs ...float64) bool {
	for _, v := range vs {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	return true
}

// Validate checks a (normalised) label definition and explains what is wrong.
func Validate(t Type) error {
	if !finite(t.WidthMM, t.HeightMM, t.GapMM, t.CornerRadiusMM, t.BodyMM, t.FaceWMM, t.TailMM, t.TailWMM) {
		return fmt.Errorf("Label sizes must be numbers.")
	}
	switch t.Shape {
	case ShapeRect, ShapeRounded, ShapeRound, ShapeCableFlag, ShapeContinuous:
	default:
		return fmt.Errorf("Unknown label shape %q.", t.Shape)
	}
	switch t.Paper {
	case "gap", "continuous", "black_mark":
	default:
		return fmt.Errorf("Unknown paper type %q.", t.Paper)
	}
	if t.Shape == ShapeContinuous && t.Paper != "continuous" {
		return fmt.Errorf("Continuous labels need the continuous paper type.")
	}
	if t.WidthMM < MinWidthMM || t.WidthMM > MaxWidthMM {
		return fmt.Errorf("Label width must be between %d and %d mm (got %g).", MinWidthMM, MaxWidthMM, t.WidthMM)
	}
	if t.HeightMM < MinHeightMM || t.HeightMM > MaxHeightMM {
		return fmt.Errorf("Label height must be between %d and %d mm (got %g).", MinHeightMM, MaxHeightMM, t.HeightMM)
	}
	if t.GapMM < 0 || t.GapMM > MaxGapMM {
		return fmt.Errorf("The gap must be between 0 and %d mm (got %g).", MaxGapMM, t.GapMM)
	}
	switch t.Shape {
	case ShapeRound:
		if t.WidthMM > MaxDiameter {
			return fmt.Errorf("A round label can be at most %d mm across (got %g).", MaxDiameter, t.WidthMM)
		}
		if math.Abs(t.WidthMM-t.HeightMM) > 0.01 {
			return fmt.Errorf("A round label must be as high as it is wide.")
		}
	case ShapeRounded:
		if t.CornerRadiusMM < 0 || t.CornerRadiusMM > math.Min(t.WidthMM, t.HeightMM)/2 {
			return fmt.Errorf("The corner radius must be between 0 and half the smaller side (got %g).", t.CornerRadiusMM)
		}
	case ShapeCableFlag:
		if t.BodyMM <= 0 || t.FaceWMM <= 0 || t.TailMM <= 0 || t.TailWMM <= 0 {
			return fmt.Errorf("A cable label needs a positive body length, face width, tail length and tail width.")
		}
		if t.TailWMM > t.FaceWMM {
			return fmt.Errorf("The tail (%g mm wide) cannot be wider than one face (%g mm).", t.TailWMM, t.FaceWMM)
		}
		if 2*t.FaceWMM > 48 {
			return fmt.Errorf("Two faces of %g mm are wider than the 48 mm print head.", t.FaceWMM)
		}
		if math.Abs(t.WidthMM-2*t.FaceWMM) > 0.01 || math.Abs(t.HeightMM-(t.BodyMM+t.TailMM)) > 0.01 {
			return fmt.Errorf("A cable label is two faces wide (%g mm) and body plus tail long (%g mm).", 2*t.FaceWMM, t.BodyMM+t.TailMM)
		}
	}
	return nil
}

// OfSettings returns the label definition stored in the settings.
func OfSettings(s p1.Settings) Type {
	shape := s.Shape
	if shape == "" {
		shape = ShapeRect
	}
	t := Type{ID: s.LabelType, Shape: shape, WidthMM: s.LabelWMM, HeightMM: s.LabelHMM, GapMM: s.GapMM,
		Paper: s.Paper, CornerRadiusMM: s.CornerRadiusMM, BodyMM: s.BodyMM, FaceWMM: s.FaceWMM, TailMM: s.TailMM, TailWMM: s.TailWMM}
	if t.ID == "" {
		t.ID = Custom
	}
	if c, ok := ByID(s.LabelType); ok {
		t.Name, t.Category, t.Description, t.Editable = c.Name, c.Category, c.Description, c.Editable
	}
	return t
}

// Reconcile makes the label type id of rectangular settings agree with their size. A
// settings file from before the label types has the default id with whatever size the
// user had: it gets the id of the catalog roll of exactly that size, or "custom".
func Reconcile(s p1.Settings) p1.Settings {
	if s.Shape != "" && s.Shape != ShapeRect {
		return s
	}
	cur, known := ByID(s.LabelType)
	if known && (cur.Editable || cur.Shape != ShapeRect || matches(cur, s)) && s.LabelType != Custom {
		return s
	}
	all, _ := All()
	for _, t := range all {
		if t.Shape == ShapeRect && !t.Editable && matches(t, s) {
			s.LabelType = t.ID
			return s
		}
	}
	s.LabelType = Custom
	return s
}

func matches(t Type, s p1.Settings) bool {
	return t.WidthMM == s.LabelWMM && t.HeightMM == s.LabelHMM && t.GapMM == s.GapMM && t.Paper == s.Paper
}

// Apply copies the definition into the settings, keeping everything that is not about
// the label (connection, density, x offset...). orientation "" keeps the current one.
func Apply(t Type, orientation string, s p1.Settings) p1.Settings {
	s.LabelType = t.ID
	s.Shape = t.Shape
	s.LabelWMM, s.LabelHMM, s.GapMM, s.Paper = t.WidthMM, t.HeightMM, t.GapMM, t.Paper
	s.CornerRadiusMM, s.BodyMM, s.FaceWMM, s.TailMM, s.TailWMM = t.CornerRadiusMM, t.BodyMM, t.FaceWMM, t.TailMM, t.TailWMM
	if orientation != "" {
		s.Orientation = orientation
	}
	if s.Orientation == "" {
		s.Orientation = "portrait"
	}
	return s
}

// ValidOrientation reports whether o is portrait or landscape.
func ValidOrientation(o string) bool { return o == "portrait" || o == "landscape" }
