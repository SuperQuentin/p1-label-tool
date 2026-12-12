package main

// Label type methods of the App: the catalog, thumbnails for the picker, selecting a
// type or a custom size, and the calibration label.

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"

	"p1labelstudio/internal/labeltypes"
	"p1labelstudio/internal/p1"
	"p1labelstudio/internal/pystr"
	"p1labelstudio/internal/render"
	"p1labelstudio/internal/templates"
)

// thumbMax is the longest side, in pixels, of a picker thumbnail.
const thumbMax = 220

// sample content for thumbnails while the user has typed nothing yet.
// (short, so that it fits even the smallest labels).
const sampleQR = "P1"

// LabelTypeList is the catalog as the picker shows it.
type LabelTypeList struct {
	Types       []labeltypes.Type `json:"types"`
	Categories  []string          `json:"categories"`
	Current     string            `json:"current"`     // id of the selected type
	Orientation string            `json:"orientation"` // portrait | landscape
	TailFirst   bool              `json:"tail_first"`  // cable labels: the tail feeds first
	TailSide    string            `json:"tail_side"`   // cable labels: left | right
}

func shapeOf(s p1.Settings) string {
	if s.Shape == "" {
		return labeltypes.ShapeRect
	}
	return s.Shape
}

func orientationOf(s p1.Settings) string {
	if s.Landscape() {
		return "landscape"
	}
	return "portrait"
}

// resolveType finds a type by id; the selected type is the one stored in the settings,
// which may differ from the catalog entry (custom size, edited cable lengths).
func (a *App) resolveType(id string) (labeltypes.Type, error) {
	a.mu.Lock()
	s := a.settings
	a.mu.Unlock()
	t, ok := labeltypes.ByID(id)
	if !ok {
		return t, fmt.Errorf("Unknown label type %q.", id)
	}
	if id == s.LabelType { // the selected type carries the user's edits (custom size, cable lengths)
		t = labeltypes.OfSettings(s)
	}
	return t, nil
}

// ListLabelTypes returns the catalog and the current selection.
func (a *App) ListLabelTypes() (LabelTypeList, error) {
	all, err := labeltypes.All()
	if err != nil {
		return LabelTypeList{}, err
	}
	a.mu.Lock()
	cur, orient := a.settings.LabelType, orientationOf(a.settings)
	tailFirst, tailSide := a.settings.TailFirst, a.settings.TailSide
	a.mu.Unlock()
	for i := range all {
		if all[i].ID == cur {
			if t, err := a.resolveType(cur); err == nil {
				all[i] = t
			}
		}
	}
	return LabelTypeList{Types: all, Categories: labeltypes.Categories(), Current: cur, Orientation: orient, TailFirst: tailFirst, TailSide: tailSide}, nil
}

// LabelTypeThumbnail renders the template (empty = classic) with the typed values on the
// label type and returns a small PNG data URL (the longest side is at most thumbMax
// pixels). Nothing typed yet gives a sample. The error text is shown on the card when the
// content does not fit that label.
func (a *App) LabelTypeThumbnail(typeID, orientation, template string, fields map[string]string) (string, error) {
	t, err := a.resolveType(typeID)
	if err != nil {
		return "", err
	}
	if orientation == "" {
		orientation = "portrait"
	}
	if !labeltypes.ValidOrientation(orientation) {
		return "", fmt.Errorf("Unknown orientation %q.", orientation)
	}
	tpl, err := findTemplate(template)
	if err != nil {
		return "", err
	}
	s := labeltypes.Apply(t, orientation, a.getSettings())
	s.XOffsetMM = 0
	values := formValues(tpl, fields)
	blank := !anyContent(values)
	if tpl.Name == templates.ClassicName {
		blank = pystr.Strip(values["qr"]) == ""
	}
	if blank {
		for _, f := range templates.FormFields(tpl) {
			values[f.Key] = f.Sample
		}
		if tpl.Name == templates.ClassicName {
			values["qr"], values["caption"] = sampleQR, ""
		}
	}
	v := templates.Values{Fields: values, Counter: 1}
	if templates.UsesCounter(tpl) {
		if v.Counter, err = templates.NextCounter(tpl.Name); err != nil {
			v.Counter = 1
		}
	}
	bm, err := templates.RenderTemplate(tpl, v, s)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, downscale(bm, thumbMax)); err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

// downscale box-filters the bitmap so that its longest side is at most max pixels.
func downscale(b *p1.Bitmap, max int) *image.Gray {
	long := b.W
	if b.H > long {
		long = b.H
	}
	if long <= max {
		return b.ToImage()
	}
	nw, nh := b.W*max/long, b.H*max/long
	if nw < 1 {
		nw = 1
	}
	if nh < 1 {
		nh = 1
	}
	out := image.NewGray(image.Rect(0, 0, nw, nh))
	for j := 0; j < nh; j++ {
		y0, y1 := j*b.H/nh, (j+1)*b.H/nh
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for i := 0; i < nw; i++ {
			x0, x1 := i*b.W/nw, (i+1)*b.W/nw
			if x1 <= x0 {
				x1 = x0 + 1
			}
			black := 0
			for y := y0; y < y1; y++ {
				for x := x0; x < x1; x++ {
					if b.Black(x, y) {
						black++
					}
				}
			}
			out.SetGray(i, j, color.Gray{Y: uint8(255 - 255*black/((y1-y0)*(x1-x0)))})
		}
	}
	return out
}

// saveLabel applies the type to the settings and saves them. The printer link is kept:
// the label size does not change how the printer is reached.
func (a *App) saveLabel(t labeltypes.Type, orientation string) (p1.Settings, error) {
	if orientation != "" && !labeltypes.ValidOrientation(orientation) {
		return a.settings, fmt.Errorf("Unknown orientation %q.", orientation)
	}
	labeltypes.Normalize(&t)
	if err := labeltypes.Validate(t); err != nil {
		return a.getSettings(), err
	}
	a.mu.Lock()
	s := labeltypes.Apply(t, orientation, a.settings)
	a.settings = s
	a.mu.Unlock()
	if err := s.Save(); err != nil {
		return s, fmt.Errorf("Could not save settings: %w", err)
	}
	return s, nil
}

func (a *App) getSettings() p1.Settings {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.settings
}

// SelectLabelType makes the catalog type the current label. orientation "" keeps the
// current one. Choosing "custom" keeps the saved custom size if there is one.
func (a *App) SelectLabelType(id, orientation string) (p1.Settings, error) {
	t, err := a.resolveType(id)
	if err != nil {
		return a.getSettings(), err
	}
	return a.saveLabel(t, orientation)
}

// SetOrientation switches between portrait and landscape for the current label.
func (a *App) SetOrientation(orientation string) (p1.Settings, error) {
	if !labeltypes.ValidOrientation(orientation) {
		return a.getSettings(), fmt.Errorf("Unknown orientation %q.", orientation)
	}
	a.mu.Lock()
	a.settings.Orientation = orientation
	s := a.settings
	a.mu.Unlock()
	if err := s.Save(); err != nil {
		return s, fmt.Errorf("Could not save settings: %w", err)
	}
	return s, nil
}

// SetCableLayout says how the cable label roll sits in the printer: whether the tail
// feeds before the body, and which half of the head (left or right) carries the tail.
func (a *App) SetCableLayout(tailFirst bool, tailSide string) (p1.Settings, error) {
	if tailSide != "left" && tailSide != "right" {
		return a.getSettings(), fmt.Errorf("The tail side must be left or right, not %q.", tailSide)
	}
	a.mu.Lock()
	a.settings.TailFirst, a.settings.TailSide = tailFirst, tailSide
	s := a.settings
	a.mu.Unlock()
	if err := s.Save(); err != nil {
		return s, fmt.Errorf("Could not save settings: %w", err)
	}
	return s, nil
}

// CustomLabelForm is the custom label form: numbers are still text.
type CustomLabelForm struct {
	Shape          string `json:"shape"` // rect | rounded | round | continuous
	WidthMM        string `json:"width_mm"`
	HeightMM       string `json:"height_mm"`
	GapMM          string `json:"gap_mm"`
	CornerRadiusMM string `json:"corner_radius_mm"`
	Paper          string `json:"paper"`
	Orientation    string `json:"orientation"`
}

// SaveCustomLabel validates the custom size and makes it the current label.
func (a *App) SaveCustomLabel(f CustomLabelForm) (p1.Settings, error) {
	switch f.Shape {
	case labeltypes.ShapeRect, labeltypes.ShapeRounded, labeltypes.ShapeRound, labeltypes.ShapeContinuous:
	default:
		return a.getSettings(), fmt.Errorf("Unknown label shape %q.", f.Shape)
	}
	base, _ := labeltypes.ByID(labeltypes.Custom)
	t := labeltypes.Type{ID: labeltypes.Custom, Name: base.Name, Category: base.Category, Shape: f.Shape, Paper: f.Paper}
	var err error
	if t.WidthMM, err = parseFloat(f.WidthMM); err != nil {
		return a.getSettings(), err
	}
	if f.Shape == labeltypes.ShapeRound {
		t.HeightMM = t.WidthMM
	} else if t.HeightMM, err = parseFloat(f.HeightMM); err != nil {
		return a.getSettings(), err
	}
	if t.GapMM, err = optFloat(f.GapMM, 0); err != nil {
		return a.getSettings(), err
	}
	if f.Shape == labeltypes.ShapeRounded {
		if t.CornerRadiusMM, err = optFloat(f.CornerRadiusMM, 0); err != nil {
			return a.getSettings(), err
		}
	}
	return a.saveLabel(t, f.Orientation)
}

// PrintCalibration prints the calibration label for the current label type: an outline,
// a centre line and millimetre ticks, to check the horizontal offset.
func (a *App) PrintCalibration() error {
	return a.enqueueJob("Calibration label", func(s p1.Settings) ([][]byte, error) {
		if s.Connection == "cloud" {
			return nil, errCloudLocalOnly
		}
		bm, err := render.Calibration(s)
		if err != nil {
			return nil, err
		}
		return [][]byte{p1.BuildJob(bm, s, 1)}, nil
	})
}

// PreviewCalibration renders the calibration label like Preview does.
func (a *App) PreviewCalibration() PreviewResult {
	s := a.getSettings()
	bm, err := render.Calibration(s)
	if err != nil {
		return PreviewResult{Error: err.Error()}
	}
	return previewOf(bm, s)
}
