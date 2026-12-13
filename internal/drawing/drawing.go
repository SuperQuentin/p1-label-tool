// Package drawing holds the gray drawings of the Draw tab: decoding what the canvas sends,
// and the files in the P1LabelStudio data folder (drawings) (8-bit grayscale PNG).
package drawing

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	"p1labelstudio/internal/p1"
)

// Limits: a label is at most 384 dots wide; the length is bounded for continuous paper.
const (
	maxSide     = 4000
	maxFileSize = 8 << 20
	maxNameLen  = 60
)

// Gray is an 8-bit gray image, row by row (0 black .. 255 white).
type Gray struct {
	W, H int
	Pix  []uint8
}

// Dir is where the drawings are saved.
func Dir() string { return filepath.Join(p1.DataDir, "drawings") }

func luma(r, g, b uint32) uint8 { // r, g, b are 16-bit; Rec. 709 like the image elements
	return uint8((2126*uint64(r>>8) + 7152*uint64(g>>8) + 722*uint64(b>>8) + 5000) / 10000)
}

// FromImage converts an image to gray; transparent parts count as white.
func FromImage(img image.Image) (Gray, error) {
	b := img.Bounds()
	if b.Dx() < 1 || b.Dy() < 1 || b.Dx() > maxSide || b.Dy() > maxSide {
		return Gray{}, fmt.Errorf("The drawing is %d x %d dots, which is not supported.", b.Dx(), b.Dy())
	}
	g := Gray{W: b.Dx(), H: b.Dy(), Pix: make([]uint8, b.Dx()*b.Dy())}
	for y := 0; y < g.H; y++ {
		for x := 0; x < g.W; x++ {
			r, gg, bl, a := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			if a != 0xffff { // composite on white
				r, gg, bl = r+(0xffff-a), gg+(0xffff-a), bl+(0xffff-a)
			}
			g.Pix[y*g.W+x] = luma(r, gg, bl)
		}
	}
	return g, nil
}

// DecodePNG reads a PNG given as a data URL or as plain base64.
func DecodePNG(s string) (Gray, error) {
	if i := strings.Index(s, ";base64,"); strings.HasPrefix(s, "data:") && i >= 0 {
		s = s[i+len(";base64,"):]
	}
	raw, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(s), ""))
	if err != nil {
		return Gray{}, errors.New("The drawing data is not valid base64.")
	}
	return decode(raw)
}

func decode(raw []byte) (Gray, error) {
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return Gray{}, fmt.Errorf("The drawing is not a valid PNG: %w", err)
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxSide || cfg.Height > maxSide {
		return Gray{}, fmt.Errorf("The drawing is %d x %d dots, which is not supported.", cfg.Width, cfg.Height)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return Gray{}, fmt.Errorf("The drawing is not a valid PNG: %w", err)
	}
	return FromImage(img)
}

// EncodePNG writes the drawing as an 8-bit grayscale PNG.
func EncodePNG(g Gray) ([]byte, error) {
	if len(g.Pix) != g.W*g.H || g.W < 1 || g.H < 1 {
		return nil, errors.New("The drawing is empty.")
	}
	img := &image.Gray{Pix: g.Pix, Stride: g.W, Rect: image.Rect(0, 0, g.W, g.H)}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// DataURL is the drawing as a PNG data URL.
func DataURL(g Gray) (string, error) {
	raw, err := EncodePNG(g)
	if err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(raw), nil
}

// BitmapURL is a 1-bit bitmap as a PNG data URL (1 pixel = 1 dot).
func BitmapURL(b *p1.Bitmap) (string, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, b.ToImage()); err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

// SafeName turns a drawing name into a file base name: letters, digits, space, - and _;
// anything else becomes "_". Empty or too long names are refused.
func SafeName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("Give the drawing a name.")
	}
	if len([]rune(name)) > maxNameLen {
		return "", fmt.Errorf("The drawing name is limited to %d characters.", maxNameLen)
	}
	var b strings.Builder
	for _, r := range name {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == ' ' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.TrimSpace(b.String())
	if strings.Trim(out, "_ .") == "" {
		return "", errors.New("The drawing name needs at least one letter or digit.")
	}
	return out, nil
}

// Info describes a saved drawing.
type Info struct {
	File string `json:"file"` // file name inside Dir, "name.png"
	Name string `json:"name"`
	W    int    `json:"w"`
	H    int    `json:"h"`
	When string `json:"when"`
}

// FileOf checks a file name coming from the UI or the history and returns its path: a plain
// "*.png" name inside Dir, nothing else.
func FileOf(file string) (string, error) {
	if file == "" || file != filepath.Base(file) || strings.ContainsAny(file, `/\:`) ||
		!strings.EqualFold(filepath.Ext(file), ".png") || strings.HasPrefix(file, ".") {
		return "", fmt.Errorf("%q is not a drawing file.", file)
	}
	return filepath.Join(Dir(), file), nil
}

// Save writes the drawing as name.png. An existing drawing of that name is replaced only
// when overwrite is set; otherwise ErrExists is returned.
func Save(name string, g Gray, overwrite bool) (Info, error) {
	base, err := SafeName(name)
	if err != nil {
		return Info{}, err
	}
	raw, err := EncodePNG(g)
	if err != nil {
		return Info{}, err
	}
	file := base + ".png"
	path, err := FileOf(file)
	if err != nil {
		return Info{}, err
	}
	if _, err := os.Stat(path); err == nil && !overwrite {
		return Info{File: file, Name: base}, ErrExists
	}
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		return Info{}, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return Info{}, err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return Info{}, err
	}
	return Info{File: file, Name: base, W: g.W, H: g.H, When: time.Now().Format("2006-01-02 15:04:05")}, nil
}

// ErrExists is returned by Save when a drawing of that name exists and overwrite is not set.
var ErrExists = errors.New("a drawing with that name already exists")

// Load reads a saved drawing.
func Load(file string) (Gray, error) {
	path, err := FileOf(file)
	if err != nil {
		return Gray{}, err
	}
	st, err := os.Stat(path)
	if err != nil {
		return Gray{}, fmt.Errorf("The drawing %q is not available (was the file deleted?).", file)
	}
	if st.Size() > maxFileSize {
		return Gray{}, errors.New("The drawing file is too big.")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return Gray{}, err
	}
	return decode(raw)
}

// Delete removes a saved drawing.
func Delete(file string) error {
	path, err := FileOf(file)
	if err != nil {
		return err
	}
	return os.Remove(path)
}

// List returns the saved drawings, newest first.
func List() []Info {
	files, _ := filepath.Glob(filepath.Join(Dir(), "*.png"))
	type item struct {
		Info
		t time.Time
	}
	var items []item
	for _, p := range files {
		st, err := os.Stat(p)
		if err != nil || st.IsDir() || st.Size() > maxFileSize {
			continue
		}
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		cfg, err := png.DecodeConfig(f)
		f.Close()
		if err != nil {
			continue
		}
		file := filepath.Base(p)
		items = append(items, item{Info{File: file, Name: strings.TrimSuffix(file, filepath.Ext(file)),
			W: cfg.Width, H: cfg.Height, When: st.ModTime().Format("2006-01-02 15:04:05")}, st.ModTime()})
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].t.After(items[j].t) })
	out := make([]Info, len(items))
	for i, it := range items {
		out[i] = it.Info
	}
	return out
}
