package main

// Draw tab methods of the App: the target of a drawing (the whole label or the box of an
// image element), the dithered preview, saving and listing drawings, and printing one.
// Dithering and masking are done by render.DitherGray / render.RenderGray, the code that
// prints, so the preview shows what will print.

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strconv"
	"strings"

	"p1labelstudio/internal/drawing"
	"p1labelstudio/internal/p1"
	"p1labelstudio/internal/render"
	"p1labelstudio/internal/templates"
)

// DrawingTarget is the canvas of a drawing that covers the whole label.
type DrawingTarget struct {
	W     int    `json:"w"` // canvas size in dots (1 canvas pixel = 1 printed dot)
	H     int    `json:"h"`
	Guide string `json:"guide"` // PNG data URL, same size: shades what is outside the label and outlines its edge
	Shape string `json:"shape"`
	Error string `json:"error"`
}

// GetDrawingTarget describes the canvas for the current label type and orientation.
func (a *App) GetDrawingTarget() DrawingTarget {
	s := a.getSettings()
	w, h := render.CanvasSize(s)
	inside, err := render.LogicalInside(s)
	if err != nil {
		return DrawingTarget{Error: err.Error()}
	}
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	shade, edge := color.NRGBA{40, 40, 60, 110}, color.NRGBA{0, 103, 192, 255}
	in := func(x, y int) bool { return x >= 0 && y >= 0 && x < w && y < h && inside(x, y) }
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			switch {
			case !in(x, y):
				img.SetNRGBA(x, y, shade)
			case !in(x-1, y) || !in(x+1, y) || !in(x, y-1) || !in(x, y+1):
				img.SetNRGBA(x, y, edge)
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return DrawingTarget{Error: err.Error()}
	}
	return DrawingTarget{W: w, H: h, Shape: shapeOf(s),
		Guide: "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())}
}

// DitherRequest asks for the dithered version of a drawing.
type DitherRequest struct {
	Image  string            `json:"image"`  // PNG data URL of the gray canvas
	Method string            `json:"method"` // see render.DitherMethods
	Level  int               `json:"level"`  // threshold only
	Tune   *render.ImageTune `json:"tune"`   // adjustments, tone curve, dithering options, dot cleanup (nil = none)
	Target string            `json:"target"` // "label": the whole label (masked to its shape); "box": an image element
}

// DitherResult is the 1-bit image, one pixel per dot, in the orientation of the canvas.
type DitherResult struct {
	Image string `json:"image"`
	W     int    `json:"w"`
	H     int    `json:"h"`
	Error string `json:"error"`
}

// DitherDrawing converts the canvas to black and white with the method that will print.
func (a *App) DitherDrawing(req DitherRequest) DitherResult {
	g, err := drawing.DecodePNG(req.Image)
	if err != nil {
		return DitherResult{Error: err.Error()}
	}
	s := a.getSettings()
	label := req.Target != "box"
	if label {
		if w, h := render.CanvasSize(s); g.W != w || g.H != h {
			return DitherResult{Error: fmt.Sprintf("The canvas is %d x %d dots but the label needs %d x %d.", g.W, g.H, w, h)}
		}
	}
	bm, err := render.DitherGrayTuned(s, g.Pix, g.W, g.H, req.Method, req.Level, req.Tune, label)
	if err != nil {
		return DitherResult{Error: err.Error()}
	}
	url, err := drawing.BitmapURL(bm)
	if err != nil {
		return DitherResult{Error: err.Error()}
	}
	return DitherResult{Image: url, W: bm.W, H: bm.H}
}

// SaveDrawingResult is the outcome of SaveDrawing. Exists asks the UI to confirm replacing.
type SaveDrawingResult struct {
	OK     bool         `json:"ok"`
	Exists bool         `json:"exists"`
	Info   drawing.Info `json:"info"`
	Error  string       `json:"error"`
}

// SaveDrawing saves the canvas as an 8-bit grayscale PNG named name in the drawings folder.
func (a *App) SaveDrawing(name, image string, overwrite bool) SaveDrawingResult {
	g, err := drawing.DecodePNG(image)
	if err != nil {
		return SaveDrawingResult{Error: err.Error()}
	}
	info, err := drawing.Save(name, g, overwrite)
	switch {
	case errors.Is(err, drawing.ErrExists):
		return SaveDrawingResult{Exists: true, Info: info, Error: fmt.Sprintf("A drawing named %q already exists.", info.Name)}
	case err != nil:
		return SaveDrawingResult{Error: err.Error()}
	}
	return SaveDrawingResult{OK: true, Info: info}
}

// ListDrawings returns the saved drawings, newest first.
func (a *App) ListDrawings() []drawing.Info {
	l := drawing.List()
	if l == nil {
		l = []drawing.Info{}
	}
	return l
}

// DrawingData is a saved drawing for the canvas.
type DrawingData struct {
	Image string `json:"image"`
	W     int    `json:"w"`
	H     int    `json:"h"`
}

// LoadDrawing returns a saved drawing as a PNG data URL.
func (a *App) LoadDrawing(file string) (DrawingData, error) {
	g, err := drawing.Load(file)
	if err != nil {
		return DrawingData{}, err
	}
	url, err := drawing.DataURL(g)
	return DrawingData{Image: url, W: g.W, H: g.H}, err
}

// DeleteDrawing removes a saved drawing.
func (a *App) DeleteDrawing(file string) error {
	if err := drawing.Delete(file); err != nil {
		return fmt.Errorf("Could not delete the drawing: %w", err)
	}
	return nil
}

// DrawingPrint is what a drawing label is printed with.
type DrawingPrint struct {
	File    string            `json:"file"`
	Method  string            `json:"method"`
	Level   int               `json:"level"`
	Copies  int               `json:"copies"`
	Tune    *render.ImageTune `json:"tune"`    // nil = none
	Density *int              `json:"density"` // heat of this label (nil = the printer's)
	Speed   *int              `json:"speed"`
}

// drawingFields are the history fields of a drawing label: the method, and, when set, the
// tune (as JSON) and the heat, so that a reprint prints the same.
func drawingFields(method string, level int) map[string]string {
	return drawingFieldsOf(DrawingPrint{Method: method, Level: level})
}

// drawingFieldsOf is drawingFields with the tune and the heat of a print.
func drawingFieldsOf(p DrawingPrint) map[string]string {
	method := p.Method
	if method == "" {
		method = render.DitherBayer
	}
	f := map[string]string{"dither": method, "level": strconv.Itoa(p.Level)}
	if !p.Tune.IsZero() {
		if b, err := json.Marshal(p.Tune); err == nil {
			f["tune"] = string(b)
		}
	}
	if p.Density != nil {
		f["density"] = strconv.Itoa(*p.Density)
	}
	if p.Speed != nil {
		f["speed"] = strconv.Itoa(*p.Speed)
	}
	return f
}

// drawingHeat returns the settings of a drawing label: its own density and speed, if any.
func drawingHeat(fields map[string]string, s p1.Settings) p1.Settings {
	d, errD := strconv.Atoi(fields["density"])
	sp, errS := strconv.Atoi(fields["speed"])
	var dp, sq *int
	if errD == nil {
		dp = &d
	}
	if errS == nil {
		sq = &sp
	}
	if p1.CheckHeat(dp, sq) != nil {
		return s
	}
	return s.WithHeat(dp, sq)
}

// renderDrawingFile renders a saved drawing as a whole label, as a history entry says.
func renderDrawingFile(file string, fields map[string]string, s p1.Settings) (*p1.Bitmap, error) {
	g, err := drawing.Load(file)
	if err != nil {
		return nil, err
	}
	level, _ := strconv.Atoi(fields["level"])
	var tune *render.ImageTune
	if raw := fields["tune"]; raw != "" {
		tune = &render.ImageTune{}
		if err := json.Unmarshal([]byte(raw), tune); err != nil {
			return nil, fmt.Errorf("The tuning of the drawing is not valid: %w", err)
		}
	}
	return render.RenderGrayTuned(s, g.Pix, g.W, g.H, fields["dither"], level, tune)
}

// PrintDrawing queues a saved drawing as a label (copies of it). The history keeps a
// reference to the file, so that a reprint prints the same drawing.
func (a *App) PrintDrawing(file, method string, level, copies int) error {
	return a.PrintDrawingTuned(DrawingPrint{File: file, Method: method, Level: level, Copies: copies})
}

// PrintDrawingTuned is PrintDrawing with a tune and a heat of its own.
func (a *App) PrintDrawingTuned(p DrawingPrint) error {
	if _, err := drawing.FileOf(p.File); err != nil {
		return err
	}
	if err := p.Tune.Validate(); err != nil {
		return err
	}
	if err := p1.CheckHeat(p.Density, p.Speed); err != nil {
		return err
	}
	name := strings.TrimSuffix(p.File, ".png")
	e := p1.HistoryEntry{QR: "Drawing: " + name, Caption: "drawing", Copies: max(1, min(p.Copies, maxCopies)),
		Template: templates.DrawingPrefix + p.File, Fields: drawingFieldsOf(p)}
	return a.printEntries([]p1.HistoryEntry{e})
}

// GrayPNG converts a canvas picture to an 8-bit grayscale PNG data URL (smaller than the
// RGBA picture a browser canvas produces), for embedding in a template.
func (a *App) GrayPNG(image string) (string, error) {
	g, err := drawing.DecodePNG(image)
	if err != nil {
		return "", err
	}
	return drawing.DataURL(g)
}
