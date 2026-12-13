package render

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif" // decoders for image elements
	_ "image/jpeg"
	_ "image/png"
	"math"
	"os"
	"strconv"
	"strings"

	"github.com/boombuler/barcode"
	"github.com/boombuler/barcode/code128"
	"github.com/boombuler/barcode/ean"
	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"

	"p1labelstudio/internal/p1"
	"p1labelstudio/internal/pystr"
)

// Element types of a template.
const (
	ElClassic = "classic" // the QR + caption layout of RenderLabel; the only element of its template
	ElQR      = "qr"
	ElBarcode = "barcode"
	ElText    = "text"
	ElImage   = "image"
	ElLine    = "line"
	ElRect    = "rect"
)

// ErrBarcodeTooLong is returned when a barcode cannot have 2 dots per narrow module in its box.
var ErrBarcodeTooLong = errors.New("barcode too long for its box")

// Dim is a length in a template: millimetres, or a percentage of the content area. In
// JSON: 12.5, "12.5", "12.5mm" or "50%".
type Dim struct {
	V   float64
	Pct bool
}

// IsZero makes "omitzero" drop an unset length.
func (d Dim) IsZero() bool { return d.V == 0 }

func (d Dim) MarshalJSON() ([]byte, error) {
	if d.Pct {
		return json.Marshal(strconv.FormatFloat(d.V, 'g', -1, 64) + "%")
	}
	return json.Marshal(d.V)
}

func (d *Dim) UnmarshalJSON(b []byte) error {
	var v float64
	if err := json.Unmarshal(b, &v); err == nil {
		*d = Dim{V: v}
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("a length is a number of mm or a text like \"50%%\", not %s", string(b))
	}
	s = strings.TrimSpace(s)
	pct := strings.HasSuffix(s, "%")
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(s, "%"), "mm"))
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return fmt.Errorf("bad length %q", s)
	}
	*d = Dim{V: v, Pct: pct}
	return nil
}

// Payload builds the QR content from named parameters (Wi-Fi, vCard, mail, SMS); the
// templates package turns it into Data before rendering.
type Payload struct {
	Kind   string            `json:"kind"`
	Params map[string]string `json:"params"`
}

// Element is one thing drawn on a label. The box (x, y, w, h) is relative to the content
// area; an omitted w or h reaches the edge of the content area (except for lines).
type Element struct {
	Type string `json:"type"`
	X    Dim    `json:"x,omitzero"`
	Y    Dim    `json:"y,omitzero"`
	W    Dim    `json:"w,omitzero"`
	H    Dim    `json:"h,omitzero"`

	// qr, barcode, classic: the content. image: base64 PNG/JPEG/GIF (a data URL is fine).
	Data    string   `json:"data,omitempty"`
	Payload *Payload `json:"payload,omitempty"` // qr: builds Data

	ECC      string `json:"ecc,omitempty"`       // qr: L, M (default), Q, H
	Kind     string `json:"kind,omitempty"`      // barcode: code128 (default) or ean13
	HideText bool   `json:"hide_text,omitempty"` // barcode: no human-readable text

	// text (classic: the caption)
	Text     string `json:"text,omitempty"`
	Size     int    `json:"size,omitempty"`      // dots; 0 = the caption size of the settings
	Align    string `json:"align,omitempty"`     // left (default), center, right
	VAlign   string `json:"valign,omitempty"`    // top (default), middle, bottom
	Bold     bool   `json:"bold,omitempty"`      // the regular font is used otherwise
	Wrap     bool   `json:"wrap,omitempty"`      // wrap at the box width
	Shrink   bool   `json:"shrink,omitempty"`    // reduce the size until the text fits the box
	MaxLines int    `json:"max_lines,omitempty"` // 0 = no limit

	// image
	Path   string     `json:"path,omitempty"`
	Fit    string     `json:"fit,omitempty"`    // contain (default) or cover
	Dither string     `json:"dither,omitempty"` // bayer (default), floyd, threshold, ... (see DitherMethods)
	Level  int        `json:"level,omitempty"`  // threshold: black below this gray (1..255, default 128)
	Tune   *ImageTune `json:"tune,omitempty"`   // adjustments, tone curve, dithering options, dot cleanup

	// line, rect
	Stroke int  `json:"stroke,omitempty"` // dots
	Filled bool `json:"filled,omitempty"` // rect: solid black
	Gray   *int `json:"gray,omitempty"`   // rect: fill with this gray (0 black .. 255 white), ordered dither
}

const (
	maxElementDots = 4000
	maxTextSize    = 600
)

// ValidateElement checks an element that has no placeholders left to resolve (strings
// with placeholders are checked as far as they can be).
func ValidateElement(e Element) error {
	for _, d := range []Dim{e.X, e.Y, e.W, e.H} {
		if math.IsNaN(d.V) || math.IsInf(d.V, 0) || d.V < 0 {
			return errors.New("positions and sizes must be positive numbers")
		}
		if d.V > 1000 {
			return errors.New("a position or size is far too big")
		}
	}
	switch e.Align {
	case "", "left", "center", "right":
	default:
		return fmt.Errorf("unknown align %q (use left, center or right)", e.Align)
	}
	switch e.VAlign {
	case "", "top", "middle", "bottom":
	default:
		return fmt.Errorf("unknown valign %q (use top, middle or bottom)", e.VAlign)
	}
	if e.Size < 0 || e.Size > maxTextSize || e.MaxLines < 0 || e.Stroke < 0 || e.Stroke > 200 {
		return errors.New("size, max_lines or stroke out of range")
	}
	switch e.Type {
	case ElClassic, ElQR, ElText, ElLine, ElRect:
	case ElBarcode:
		switch e.Kind {
		case "", "code128", "ean13":
		default:
			if !strings.Contains(e.Kind, "{") {
				return fmt.Errorf("unknown barcode kind %q (use code128 or ean13)", e.Kind)
			}
		}
	case ElImage:
		if (e.Path == "") == (e.Data == "") {
			return errors.New("an image needs either a path or data")
		}
		switch e.Fit {
		case "", "contain", "cover":
		default:
			return fmt.Errorf("unknown fit %q (use contain or cover)", e.Fit)
		}
		if !ValidDither(e.Dither) {
			return fmt.Errorf("unknown dither %q (use %s)", e.Dither, strings.Join(DitherMethods, ", "))
		}
		if e.Level < 0 || e.Level > 255 {
			return errors.New("level must be between 1 and 255")
		}
		if err := e.Tune.Validate(); err != nil {
			return fmt.Errorf("tune: %w", err)
		}
	default:
		return fmt.Errorf("unknown element type %q", e.Type)
	}
	if e.Tune != nil && e.Type != ElImage {
		return errors.New("only an image element can have a tune (text, QR codes and barcodes stay crisp)")
	}
	if e.Type == ElQR {
		if e.Data == "" && e.Payload == nil {
			return errors.New("a qr element needs data or a payload")
		}
		switch e.ECC {
		case "", "L", "M", "Q", "H":
		default:
			return fmt.Errorf("unknown ecc %q (use L, M, Q or H)", e.ECC)
		}
	}
	if e.Type == ElBarcode && e.Data == "" {
		return errors.New("a barcode element needs data")
	}
	if e.Gray != nil && (*e.Gray < 0 || *e.Gray > 255) {
		return errors.New("gray must be between 0 and 255")
	}
	return nil
}

// ValidateElements checks a whole element list (classic stands alone).
func ValidateElements(elems []Element) error {
	if len(elems) == 0 {
		return errors.New("the template has no elements")
	}
	for i, e := range elems {
		if e.Type == ElClassic && len(elems) != 1 {
			return fmt.Errorf("element %d: classic must be the only element", i+1)
		}
		if err := ValidateElement(e); err != nil {
			return fmt.Errorf("element %d (%s): %w", i+1, e.Type, err)
		}
	}
	return nil
}

// Layouts returns the area and face layouts that draw the (resolved) elements. captionSize
// is the default text size. A classic element lays out like RenderShaped does.
func Layouts(elems []Element, captionSize int) (area, face LayoutFunc, err error) {
	if err := ValidateElements(elems); err != nil {
		return nil, nil, err
	}
	if elems[0].Type == ElClassic {
		qr, caption := pystr.Strip(elems[0].Data), elems[0].Text
		matrix, err := QRMatrix(qr)
		if err != nil {
			return nil, nil, err
		}
		area = func(w, h, margin int) (*p1.Bitmap, error) {
			return layout(qr, caption, captionSize, w, h, margin, matrix)
		}
		face = func(w, h, margin int) (*p1.Bitmap, error) {
			return layoutSide(caption, captionSize, w, h, margin, qr, matrix)
		}
		return area, face, nil
	}
	f := func(w, h, margin int) (*p1.Bitmap, error) { return composeElements(elems, captionSize, w, h, margin) }
	return f, f, nil
}

// composeElements draws the elements on a w x h canvas inside its margin.
func composeElements(elems []Element, captionSize, w, h, margin int) (*p1.Bitmap, error) {
	cw, ch := w-2*margin, h-2*margin
	if cw < 1 || ch < 1 {
		return nil, errors.New("The label is too small for any content.")
	}
	content := p1.NewBitmap(cw, ch)
	for i, e := range elems {
		if e.Type == ElLine {
			paste(content, drawLine(e, cw, ch), 0, 0)
			continue
		}
		x, y, bw, bh := boxOf(e, cw, ch)
		if bw < 1 || bh < 1 {
			continue // outside the content area or empty: nothing to draw
		}
		if bw > maxElementDots*4 || bh > maxElementDots*4 {
			return nil, fmt.Errorf("element %d (%s): the box is too big", i+1, e.Type)
		}
		var sub *p1.Bitmap
		var err error
		switch e.Type {
		case ElQR:
			sub, err = drawQR(e, bw, bh)
		case ElBarcode:
			sub, err = drawBarcode(e, bw, bh, captionSize)
		case ElText:
			sub, err = drawTextBox(e, bw, bh, captionSize)
		case ElImage:
			sub, err = drawImage(e, bw, bh)
		case ElRect:
			sub, err = drawRect(e, bw, bh)
		}
		if err != nil {
			return nil, fmt.Errorf("element %d (%s): %w", i+1, e.Type, err)
		}
		if sub != nil {
			paste(content, sub, x, y)
		}
	}
	out := p1.NewBitmap(w, h)
	paste(out, content, margin, margin)
	return out, nil
}

func dotsOf(d Dim, total int) int {
	if d.Pct {
		return int(math.RoundToEven(d.V / 100 * float64(total)))
	}
	return int(math.RoundToEven(d.V * p1.DotsPerMM))
}

// boxOf resolves the box of e in dots inside a cw x ch content area, clipped to it. A
// missing w or h reaches the right or bottom edge. (For a line the box is the extent.)
func boxOf(e Element, cw, ch int) (x, y, w, h int) {
	x, y = dotsOf(e.X, cw), dotsOf(e.Y, ch)
	if e.Type == ElLine {
		return x, y, dotsOf(e.W, cw), dotsOf(e.H, ch)
	}
	w, h = cw-x, ch-y
	if !e.W.IsZero() {
		w = dotsOf(e.W, cw)
	}
	if !e.H.IsZero() {
		h = dotsOf(e.H, ch)
	}
	w, h = min(w, cw-x), min(h, ch-y)
	return
}

// ---- qr ----------------------------------------------------------------------

func drawQR(e Element, bw, bh int) (*p1.Bitmap, error) {
	data := e.Data
	if pystr.Strip(data) == "" {
		return nil, nil // nothing to encode yet
	}
	m, err := QRMatrixLevel(data, e.ECC)
	if err != nil {
		return nil, err
	}
	n := len(m)
	avail := min(bw, bh)
	scale := floorDiv(avail, n+4) // whole dots per module, 2 modules of quiet zone
	if scale < 2 {
		return nil, fmt.Errorf("%w: the QR code needs %d modules of at least 2 dots plus a quiet zone (%.1f mm) but its box leaves only %.1f mm.",
			ErrTooLong, n, float64(2*(n+4))/p1.DotsPerMM, float64(avail)/p1.DotsPerMM)
	}
	img := p1.NewBitmap(bw, bh)
	ox, oy := (bw-n*scale)/2, (bh-n*scale)/2
	for y, row := range m {
		for x, black := range row {
			if black {
				img.FillRect(ox+x*scale, oy+y*scale, ox+(x+1)*scale-1, oy+(y+1)*scale-1, true)
			}
		}
	}
	return img, nil
}

// ---- barcode -----------------------------------------------------------------

// Quiet zone, in modules, of a barcode: this much if the box allows, at least the minimum.
const (
	quietPreferred = 10
	quietMin       = 5
	barsMinHeight  = 8
)

// BarcodeModules encodes data as a Code 128 or EAN-13 symbol and returns its modules
// (true = bar) and the text to print under it.
func BarcodeModules(kind, data string) ([]bool, string, error) {
	var bc barcode.Barcode
	var err error
	switch kind {
	case "", "code128":
		bc, err = code128.Encode(data)
	case "ean13":
		if n := len(data); n != 12 && n != 13 {
			return nil, "", fmt.Errorf("an EAN-13 needs 12 or 13 digits, got %d", n)
		}
		bc, err = ean.Encode(data)
	default:
		return nil, "", fmt.Errorf("unknown barcode kind %q (use code128 or ean13)", kind)
	}
	if err != nil {
		return nil, "", fmt.Errorf("cannot encode %q as %s: %w", data, kind, err)
	}
	b := bc.Bounds()
	mods := make([]bool, b.Dx())
	for i := range mods {
		r, g, bl, _ := bc.At(b.Min.X+i, b.Min.Y).RGBA()
		mods[i] = r == 0 && g == 0 && bl == 0
	}
	return mods, bc.Content(), nil
}

func drawBarcode(e Element, bw, bh, captionSize int) (*p1.Bitmap, error) {
	if pystr.Strip(e.Data) == "" {
		return nil, nil
	}
	mods, shown, err := BarcodeModules(e.Kind, pystr.Strip(e.Data))
	if err != nil {
		return nil, err
	}
	n := len(mods)
	scale := bw / (n + 2*quietPreferred) // whole dots per module, 10 modules of quiet zone
	if scale < 2 {
		scale = bw / (n + 2*quietMin) // no room: settle for the minimum quiet zone
	}
	if scale < 2 {
		return nil, fmt.Errorf("%w: %d modules of at least 2 dots plus a quiet zone need %.1f mm, the box has %.1f mm.",
			ErrBarcodeTooLong, n, float64(2*(n+2*quietMin))/p1.DotsPerMM, float64(bw)/p1.DotsPerMM)
	}
	// the symbol is centred: the free space on each side is at least the quiet zone used above

	// human-readable text under the bars
	textH := 0
	var f font.Face
	if !e.HideText {
		size := e.Size
		if size == 0 {
			size = 22
		}
		size = max(size, 10)
		for ; size >= 10; size -= 2 {
			ff, err := faceOf(size, false)
			if err != nil {
				return nil, err
			}
			f = ff
			if textLength(f, shown) <= float64(bw) {
				break
			}
		}
		textH = int(float64(f.Metrics().Height)/64) + 2
		if textLength(f, shown) > float64(bw) { // even the smallest text is wider than the box
			f, textH = nil, 0
		}
	}
	barsH := bh - textH
	if barsH < barsMinHeight {
		return nil, fmt.Errorf("the barcode box is too short (%d dots) for bars and text", bh)
	}
	img := p1.NewBitmap(bw, bh)
	ox := (bw - n*scale) / 2
	for i, on := range mods {
		if on {
			img.FillRect(ox+i*scale, 0, ox+(i+1)*scale-1, barsH-1, true)
		}
	}
	if f != nil {
		drawText(img, f, shown, int((float64(bw)-textLength(f, shown))/2), barsH+1)
	}
	return img, nil
}

// ---- text --------------------------------------------------------------------

func textLines(f font.Face, text string, wrapW int, doWrap bool) []string {
	if doWrap {
		return wrap(f, pystr.Strip(text), wrapW)
	}
	lines := pystr.SplitLines(text)
	if len(lines) == 0 {
		lines = []string{""}
	}
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \t\r")
	}
	return lines
}

func drawTextBox(e Element, bw, bh, defSize int) (*p1.Bitmap, error) {
	if pystr.Strip(e.Text) == "" {
		return nil, nil
	}
	size := e.Size
	if size == 0 {
		size = defSize
	}
	if size < 6 {
		size = 6
	}
	minSize := min(size, 10)
	var f font.Face
	var lines []string
	var lineH int
	for ; ; size -= 2 {
		ff, err := faceOf(size, e.Bold)
		if err != nil {
			return nil, err
		}
		f = ff
		lines = textLines(f, e.Text, bw, e.Wrap)
		lineH = int(float64(size) * 1.2)
		if !e.Shrink {
			break
		}
		widest := 0.0
		for _, l := range lines {
			widest = max(widest, textLength(f, l))
		}
		if widest <= float64(bw) && lineH*len(lines) <= bh && (e.MaxLines == 0 || len(lines) <= e.MaxLines) {
			break
		}
		if size-2 < minSize {
			return nil, fmt.Errorf("the text %q does not fit its box (%.1f x %.1f mm) even at %d dots.",
				pystr.Strip(e.Text), float64(bw)/p1.DotsPerMM, float64(bh)/p1.DotsPerMM, size)
		}
	}
	if e.MaxLines > 0 && len(lines) > e.MaxLines {
		lines = lines[:e.MaxLines]
	}
	total := lineH * len(lines)
	y := 0
	switch e.VAlign {
	case "middle":
		y = (bh - total) / 2
	case "bottom":
		y = bh - total
	}
	img := p1.NewBitmap(bw, bh)
	for _, l := range lines {
		tw := textLength(f, l)
		x := 0
		switch e.Align {
		case "center":
			x = int((float64(bw) - tw) / 2)
		case "right":
			x = int(float64(bw) - tw)
		}
		drawText(img, f, l, x, y)
		y += lineH
	}
	return img, nil
}

// ---- image -------------------------------------------------------------------

func loadImage(e Element) (image.Image, error) {
	var raw []byte
	if e.Path != "" {
		b, err := os.ReadFile(e.Path)
		if err != nil {
			return nil, fmt.Errorf("cannot read the image: %w", err)
		}
		raw = b
	} else {
		d := e.Data
		if i := strings.Index(d, ";base64,"); strings.HasPrefix(d, "data:") && i >= 0 {
			d = d[i+len(";base64,"):]
		}
		b, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(d), ""))
		if err != nil {
			return nil, fmt.Errorf("the image data is not valid base64: %w", err)
		}
		raw = b
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("cannot read the image (PNG, JPEG or GIF): %w", err)
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 12000 || cfg.Height > 12000 {
		return nil, fmt.Errorf("the image is %d x %d pixels, too big", cfg.Width, cfg.Height)
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	return img, err
}

// luminance is the Rec. 709 luma of an 8-bit RGB color.
func luminance(r, g, b uint8) uint8 {
	return uint8((2126*int(r) + 7152*int(g) + 722*int(b) + 5000) / 10000)
}

func drawImage(e Element, bw, bh int) (*p1.Bitmap, error) {
	_, bm, err := PreviewImage(e, bw, bh)
	return bm, err
}

// PreviewImage draws the image element in a bw x bh box: the gray picture as it is before
// the tune (0 black .. 255 white, white where the picture does not reach), and the dots
// that print.
func PreviewImage(e Element, bw, bh int) (before []uint8, bm *p1.Bitmap, err error) {
	src, err := loadImage(e)
	if err != nil {
		return nil, nil, err
	}
	sb := src.Bounds()
	sx, sy := float64(bw)/float64(sb.Dx()), float64(bh)/float64(sb.Dy())
	scale := min(sx, sy)
	if e.Fit == "cover" {
		scale = max(sx, sy)
	}
	dw, dh := max(1, int(math.Round(float64(sb.Dx())*scale))), max(1, int(math.Round(float64(sb.Dy())*scale)))
	rgba := image.NewRGBA(image.Rect(0, 0, dw, dh))
	xdraw.Draw(rgba, rgba.Bounds(), image.NewUniform(color.White), image.Point{}, xdraw.Src) // transparency prints white
	xdraw.CatmullRom.Scale(rgba, rgba.Bounds(), src, sb, xdraw.Over, nil)

	pic := make([]uint8, dw*dh) // the picture itself: the tune adjusts it before it is placed in the box
	for y := 0; y < dh; y++ {
		for x := 0; x < dw; x++ {
			p := rgba.Pix[y*rgba.Stride+x*4:]
			pic[y*dw+x] = luminance(p[0], p[1], p[2])
		}
	}
	// the box, white where the image does not reach
	place := func(pic []uint8) []uint8 {
		gray := make([]uint8, bw*bh)
		for i := range gray {
			gray[i] = 255
		}
		ox, oy := (bw-dw)/2, (bh-dh)/2
		for y := 0; y < dh; y++ {
			for x := 0; x < dw; x++ {
				tx, ty := ox+x, oy+y
				if tx < 0 || ty < 0 || tx >= bw || ty >= bh {
					continue
				}
				gray[ty*bw+tx] = pic[y*dw+x]
			}
		}
		return gray
	}
	before = place(pic)
	adjusted, err := e.Tune.Adjust(pic, dw, dh)
	if err != nil {
		return nil, nil, err
	}
	gray := before
	if !e.Tune.IsZero() {
		gray = place(adjusted)
	}
	black, err := DitherTuned(gray, bw, bh, e.Dither, e.Level, e.Tune)
	if err != nil {
		return nil, nil, err
	}
	img := p1.NewBitmap(bw, bh)
	for i, b := range black {
		if b {
			img.SetBlack(i%bw, i/bw, true)
		}
	}
	return before, img, nil
}

// ---- line, rect --------------------------------------------------------------

func strokeOf(e Element, def int) int {
	if e.Stroke > 0 {
		return e.Stroke
	}
	return def
}

func drawRect(e Element, bw, bh int) (*p1.Bitmap, error) {
	img := p1.NewBitmap(bw, bh)
	switch {
	case e.Filled:
		img.FillRect(0, 0, bw-1, bh-1, true)
		return img, nil
	case e.Gray != nil:
		g := uint8(*e.Gray)
		for y := 0; y < bh; y++ {
			for x := 0; x < bw; x++ {
				if bayerBlack(g, x, y) {
					img.SetBlack(x, y, true)
				}
			}
		}
	}
	st := e.Stroke
	if st == 0 && e.Gray == nil {
		st = 2
	}
	if st > 0 {
		st = min(st, (min(bw, bh)+1)/2)
		img.FillRect(0, 0, bw-1, st-1, true)
		img.FillRect(0, bh-st, bw-1, bh-1, true)
		img.FillRect(0, 0, st-1, bh-1, true)
		img.FillRect(bw-st, 0, bw-1, bh-1, true)
	}
	return img, nil
}

// drawLine draws the segment from (x, y) to (x+w, y+h) of the content area on a bitmap of
// the size of the whole area.
func drawLine(e Element, cw, ch int) *p1.Bitmap {
	x0, y0 := dotsOf(e.X, cw), dotsOf(e.Y, ch)
	x1, y1 := x0+dotsOf(e.W, cw), y0+dotsOf(e.H, ch)
	st := strokeOf(e, 2)
	img := p1.NewBitmap(cw, ch)
	dot := func(x, y int) { img.FillRect(x, y, x+st-1, y+st-1, true) }
	// Bresenham
	dx, dy := abs(x1-x0), -abs(y1-y0)
	sx, sy := 1, 1
	if x0 > x1 {
		sx = -1
	}
	if y0 > y1 {
		sy = -1
	}
	err := dx + dy
	for {
		dot(x0, y0)
		if x0 == x1 && y0 == y1 {
			break
		}
		e2 := 2 * err
		if e2 >= dy {
			err += dy
			x0 += sx
		}
		if e2 <= dx {
			err += dx
			y0 += sy
		}
	}
	return img
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
