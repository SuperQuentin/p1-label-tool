package calib

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"p1labelstudio/internal/p1"
	"p1labelstudio/internal/render"
)

// Curve is a saved printer tone curve, with what it was measured at.
type Curve struct {
	Name    string `json:"name"`
	LUT     []int  `json:"lut"`     // 256 entries: wanted gray -> gray to dither
	Density int    `json:"density"` // printer settings of the measurement
	Speed   int    `json:"speed"`
	Method  string `json:"method"` // dithering method of the ramp
	Paper   string `json:"paper"`
	Created string `json:"created"`
	Ratings []int  `json:"ratings"` // the 16 answers it was made from
}

// Path is the file the curves are kept in: curves.json in the data folder.
func Path() string { return filepath.Join(p1.DataDir, "curves.json") }

type fileData struct {
	Curves []Curve `json:"curves"`
}

var mu sync.Mutex

// maxCurves bounds the file.
const maxCurves = 200

func load() ([]Curve, error) {
	raw, err := os.ReadFile(Path())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var f fileData
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("curves.json is not valid: %w", err)
	}
	var out []Curve
	for _, c := range f.Curves { // a damaged curve is ignored rather than failing every print
		if validName(c.Name) == nil && len(c.LUT) == 256 {
			out = append(out, c)
		}
	}
	return out, nil
}

func save(list []Curve) error {
	if err := os.MkdirAll(p1.DataDir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(fileData{Curves: list}, "", "  ")
	if err != nil {
		return err
	}
	tmp := Path() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, Path())
}

func validName(name string) error {
	t := strings.TrimSpace(name)
	if t == "" || t != name || len([]rune(name)) > 40 {
		return errors.New("A curve needs a name of 1 to 40 characters, without spaces at the ends.")
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return errors.New("The curve name must not contain control characters.")
		}
	}
	return nil
}

// List returns the saved curves, sorted by name.
func List() ([]Curve, error) {
	mu.Lock()
	defer mu.Unlock()
	l, err := load()
	sort.Slice(l, func(i, j int) bool { return strings.ToLower(l[i].Name) < strings.ToLower(l[j].Name) })
	return l, err
}

// Get returns the saved curve with the name.
func Get(name string) (Curve, error) {
	mu.Lock()
	defer mu.Unlock()
	l, err := load()
	if err != nil {
		return Curve{}, err
	}
	for _, c := range l {
		if c.Name == name {
			return c, nil
		}
	}
	return Curve{}, fmt.Errorf("The tone curve %q is not available (create it in Settings > Printer tone curves).", name)
}

// ErrExists is returned by Save when the name is taken and overwrite is not set.
var ErrExists = errors.New("a curve with this name already exists")

// Save stores the curve (replacing the one of the same name when overwrite is set).
func Save(c Curve, overwrite bool) error {
	if err := validName(c.Name); err != nil {
		return err
	}
	if len(c.LUT) != 256 {
		return errors.New("The curve table must have 256 entries.")
	}
	mu.Lock()
	defer mu.Unlock()
	l, err := load()
	if err != nil {
		return err
	}
	for i, o := range l {
		if o.Name == c.Name {
			if !overwrite {
				return ErrExists
			}
			l[i] = c
			return save(l)
		}
	}
	if len(l) >= maxCurves {
		return fmt.Errorf("There are already %d curves: delete one first.", maxCurves)
	}
	return save(append(l, c))
}

// Delete removes the curve with the name.
func Delete(name string) error {
	mu.Lock()
	defer mu.Unlock()
	l, err := load()
	if err != nil {
		return err
	}
	for i, c := range l {
		if c.Name == name {
			return save(append(l[:i], l[i+1:]...))
		}
	}
	return fmt.Errorf("The tone curve %q does not exist.", name)
}

// New builds a curve from the answers, tagged with the settings it was measured at.
func New(name string, ratings []int, s p1.Settings, method string, now time.Time) (Curve, error) {
	if err := validName(name); err != nil {
		return Curve{}, err
	}
	lut, err := LUTFromRatings(ratings)
	if err != nil {
		return Curve{}, err
	}
	if method == "" {
		method = render.DitherBayer
	}
	c := Curve{Name: name, LUT: make([]int, 256), Density: s.Density, Speed: s.Speed, Method: method, Paper: s.Paper,
		Created: now.Format("2006-01-02 15:04"), Ratings: append([]int(nil), ratings...)}
	for i, v := range lut {
		c.LUT[i] = int(v)
	}
	return c, nil
}

// Install makes the saved curves available to render (ImageTune.Curve).
func Install() {
	render.CurveLookup = func(name string) (*[256]uint8, error) {
		c, err := Get(name)
		if err != nil {
			return nil, err
		}
		var l [256]uint8
		for i, v := range c.LUT {
			l[i] = uint8(min(255, max(0, v)))
		}
		return &l, nil
	}
}
