package main

// Image tuning methods of the App: the printer tone curves (calibration ramp and curve
// list) and the preview of one image element. Everything is computed by render and calib;
// the UI only shows it.

import (
	"errors"
	"fmt"
	"time"

	"p1labelstudio/internal/calib"
	"p1labelstudio/internal/drawing"
	"p1labelstudio/internal/p1"
	"p1labelstudio/internal/render"
)

// PreviewToneRamp renders the calibration ramp as it will print: 16 gray patches dithered
// with the method (and options) of the tune.
func (a *App) PreviewToneRamp(tune *render.ImageTune) PreviewResult {
	s := a.getSettings()
	bm, err := calib.Ramp(s, tune, time.Now())
	if err != nil {
		return PreviewResult{Error: err.Error()}
	}
	return previewOf(bm, s)
}

// PrintToneRamp queues the calibration ramp (printed with the density and speed of the
// settings now: the curve made from it is only right for them).
func (a *App) PrintToneRamp(tune *render.ImageTune) error {
	if err := tune.Validate(); err != nil {
		return err
	}
	return a.enqueueJob("Tone ramp", func(s p1.Settings) ([][]byte, error) {
		if s.Connection == "cloud" {
			return nil, errCloudLocalOnly
		}
		bm, err := calib.Ramp(s, tune, time.Now())
		if err != nil {
			return nil, err
		}
		return [][]byte{p1.BuildJob(bm, s, 1)}, nil
	})
}

// ToneCurveFromRatings computes the 256-entry table for the 16 answers of the user (the
// number of the ideal patch each printed patch looks like), to plot it while they answer.
func (a *App) ToneCurveFromRatings(ratings []int) ([]int, error) {
	lut, err := calib.LUTFromRatings(ratings)
	if err != nil {
		return nil, err
	}
	out := make([]int, 256)
	for i, v := range lut {
		out[i] = int(v)
	}
	return out, nil
}

// SaveToneCurveResult is the outcome of SaveToneCurve. Exists asks the UI to confirm replacing.
type SaveToneCurveResult struct {
	OK     bool        `json:"ok"`
	Exists bool        `json:"exists"`
	Curve  calib.Curve `json:"curve"`
	Error  string      `json:"error"`
}

// SaveToneCurve makes the curve from the answers and saves it under the name, tagged with
// the density, speed and paper of the settings now and the method of the ramp.
func (a *App) SaveToneCurve(name string, ratings []int, tune *render.ImageTune, overwrite bool) SaveToneCurveResult {
	method := ""
	if tune != nil {
		method = tune.Method
	}
	c, err := calib.New(name, ratings, a.getSettings(), method, time.Now())
	if err != nil {
		return SaveToneCurveResult{Error: err.Error()}
	}
	switch err := calib.Save(c, overwrite); {
	case errors.Is(err, calib.ErrExists):
		return SaveToneCurveResult{Exists: true, Curve: c, Error: fmt.Sprintf("A curve named %q already exists.", name)}
	case err != nil:
		return SaveToneCurveResult{Error: err.Error()}
	}
	return SaveToneCurveResult{OK: true, Curve: c}
}

// ListToneCurves returns the saved printer tone curves, by name.
func (a *App) ListToneCurves() ([]calib.Curve, error) {
	l, err := calib.List()
	if l == nil {
		l = []calib.Curve{}
	}
	return l, err
}

// DeleteToneCurve removes a saved curve (the UI confirms first).
func (a *App) DeleteToneCurve(name string) error { return calib.Delete(name) }

// ImagePreviewRequest asks for the picture of an image element in its box.
type ImagePreviewRequest struct {
	Element render.Element `json:"element"`
	W       int            `json:"w"` // the box in dots
	H       int            `json:"h"`
}

// ImagePreview is an image element in its box, before and after the tune.
type ImagePreview struct {
	Before string `json:"before"` // gray picture (PNG data URL), as it is before the tune
	After  string `json:"after"`  // the dots that print
	W      int    `json:"w"`
	H      int    `json:"h"`
	Error  string `json:"error"`
}

// PreviewImageElement renders one image element alone, for the before / after toggle.
func (a *App) PreviewImageElement(req ImagePreviewRequest) ImagePreview {
	if req.W < 1 || req.H < 1 || req.W > 4000 || req.H > 4000 {
		return ImagePreview{Error: "The image has no box yet."}
	}
	if req.Element.Type != render.ElImage {
		return ImagePreview{Error: "Not an image element."}
	}
	if err := render.ValidateElement(req.Element); err != nil {
		return ImagePreview{Error: err.Error()}
	}
	before, bm, err := render.PreviewImage(req.Element, req.W, req.H)
	if err != nil {
		return ImagePreview{Error: err.Error()}
	}
	g, err := drawing.DataURL(drawing.Gray{W: req.W, H: req.H, Pix: before})
	if err != nil {
		return ImagePreview{Error: err.Error()}
	}
	after, err := drawing.BitmapURL(bm)
	if err != nil {
		return ImagePreview{Error: err.Error()}
	}
	return ImagePreview{Before: g, After: after, W: req.W, H: req.H}
}
