// Package templates holds label templates: a list of elements (QR codes, barcodes, text,
// images, lines, rectangles) positioned in millimetres inside the content area of any label
// type, with {placeholders} that are filled in when the label is rendered. Built-in
// templates are embedded JSON; users add their own files to the P1LabelStudio data folder (templates).
package templates

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"p1labelstudio/internal/p1"
	"p1labelstudio/internal/render"
)

//go:embed builtin/*.json
var builtinFS embed.FS

// ClassicName is the template that reproduces the original QR + caption label.
const ClassicName = "classic"

// builtinOrder is the display order of the built-in templates (file names in builtin/).
var builtinOrder = []string{"classic", "qr-text", "asset-tag", "barcode-code128", "barcode-ean13", "box-contents", "wifi", "gray-calibration"}

// Template is a label design.
type Template struct {
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"` // form label of a field, by Field.Key
	Elements    []render.Element  `json:"elements"`

	// Heat of this label: they replace the density (0..15) and the speed (1..30) of the
	// printer settings when the label is printed. Unset = the printer's.
	Density *int `json:"density,omitempty"`
	Speed   *int `json:"speed,omitempty"`
}

// Heat returns the settings to build the job of this template with.
func (t Template) Heat(s p1.Settings) p1.Settings { return s.WithHeat(t.Density, t.Speed) }

// Entry is a template in the catalog.
type Entry struct {
	Template
	Builtin bool   `json:"builtin"`
	File    string `json:"file,omitempty"` // user templates: the file name
}

// LoadError is a user template file that could not be used.
type LoadError struct {
	File  string `json:"file"`
	Error string `json:"error"`
}

// Catalog is every usable template and the files that were rejected.
type Catalog struct {
	Entries []Entry     `json:"entries"`
	Errors  []LoadError `json:"errors"`
}

// Find returns the template with the name.
func (c Catalog) Find(name string) (Template, bool) {
	for _, e := range c.Entries {
		if e.Name == name {
			return e.Template, true
		}
	}
	return Template{}, false
}

// UserDir is where user templates live.
func UserDir() string { return filepath.Join(p1.DataDir, "templates") }

func cloneElements(in []render.Element) []render.Element {
	out := append([]render.Element(nil), in...)
	for i := range out {
		if p := out[i].Payload; p != nil {
			q := &render.Payload{Kind: p.Kind, Params: make(map[string]string, len(p.Params))}
			for k, v := range p.Params {
				q.Params[k] = v
			}
			out[i].Payload = q
		}
	}
	return out
}

// Parse reads a template from JSON, rejecting unknown keys, and validates it.
func Parse(raw []byte) (Template, error) {
	var t Template
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&t); err != nil {
		return Template{}, fmt.Errorf("not a valid template: %w", err)
	}
	if dec.More() {
		return Template{}, errors.New("not a valid template: more than one JSON value")
	}
	if err := Validate(t); err != nil {
		return Template{}, err
	}
	return t, nil
}

// Validate checks a template: name, elements and the syntax of every placeholder.
func Validate(t Template) error {
	if err := validateName(t.Name); err != nil {
		return err
	}
	if err := p1.CheckHeat(t.Density, t.Speed); err != nil {
		return err
	}
	if err := render.ValidateElements(t.Elements); err != nil {
		return err
	}
	elems := cloneElements(t.Elements)
	for i := range elems {
		e := &elems[i]
		if err := visit(e, func(s *string, _ strContext) error {
			_, err := parseString(*s)
			return err
		}); err != nil {
			return fmt.Errorf("element %d (%s): %w", i+1, e.Type, err)
		}
		if e.Payload != nil {
			if e.Type != render.ElQR {
				return fmt.Errorf("element %d (%s): only a qr element has a payload", i+1, e.Type)
			}
			allowed, ok := payloadParams[e.Payload.Kind]
			if !ok {
				return fmt.Errorf("element %d (qr): unknown payload kind %q (use wifi, vcard, mailto or sms)", i+1, e.Payload.Kind)
			}
			for k := range e.Payload.Params {
				found := false
				for _, a := range allowed {
					found = found || a == k
				}
				if !found {
					return fmt.Errorf("element %d (qr): the %s payload has no parameter %q (it has %s)", i+1, e.Payload.Kind, k, strings.Join(allowed, ", "))
				}
			}
		}
	}
	return nil
}

var (
	builtinOnce sync.Once
	builtinList []Template
	builtinErrs []LoadError
)

// Builtins returns the built-in templates in display order, and the problems found in them.
// The templates must not be modified.
func Builtins() ([]Template, []LoadError) {
	builtinOnce.Do(func() {
		for _, id := range builtinOrder {
			file := "builtin/" + id + ".json"
			raw, err := builtinFS.ReadFile(file)
			if err == nil {
				var t Template
				if t, err = Parse(raw); err == nil {
					builtinList = append(builtinList, t)
					continue
				}
			}
			builtinErrs = append(builtinErrs, LoadError{File: file, Error: err.Error()})
		}
	})
	return append([]Template(nil), builtinList...), append([]LoadError(nil), builtinErrs...)
}

// Classic returns the built-in classic template.
func Classic() Template {
	all, _ := Builtins()
	for _, t := range all {
		if t.Name == ClassicName {
			return t
		}
	}
	return Template{Name: ClassicName}
}

// maxTemplateFile bounds a user template file (images may be embedded as base64).
const maxTemplateFile = 8 << 20

// Load returns the built-in templates and then the valid ones of the user directory, by
// file name. A file that cannot be used, or whose name is taken, is listed in Errors.
func Load() Catalog {
	var c Catalog
	built, errs := Builtins()
	c.Errors = errs
	taken := map[string]bool{}
	for _, t := range built {
		c.Entries = append(c.Entries, Entry{Template: t, Builtin: true})
		taken[t.Name] = true
	}
	files, err := filepath.Glob(filepath.Join(UserDir(), "*.json"))
	if err != nil {
		return c
	}
	sort.Strings(files)
	for _, path := range files {
		file := filepath.Base(path)
		fail := func(err error) { c.Errors = append(c.Errors, LoadError{File: file, Error: err.Error()}) }
		st, err := os.Stat(path)
		if err != nil || st.IsDir() {
			continue
		}
		if st.Size() > maxTemplateFile {
			fail(errors.New("the file is too big"))
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			fail(err)
			continue
		}
		t, err := Parse(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf")))
		if err != nil {
			fail(err)
			continue
		}
		if taken[t.Name] {
			fail(fmt.Errorf("a template named %q already exists", t.Name))
			continue
		}
		taken[t.Name] = true
		c.Entries = append(c.Entries, Entry{Template: t, File: file})
	}
	return c
}

// Resolve fills in the placeholders and payloads and returns the elements to draw.
func Resolve(tpl Template, v Values) ([]render.Element, error) {
	elems := cloneElements(tpl.Elements)
	for i := range elems {
		e := &elems[i]
		if err := visit(e, func(s *string, _ strContext) error {
			out, err := v.resolve(*s)
			*s = out
			return err
		}); err != nil {
			return nil, err
		}
		if e.Payload != nil {
			data, err := BuildPayload(e.Payload.Kind, e.Payload.Params)
			if err != nil {
				return nil, err
			}
			e.Data, e.Payload = data, nil
		}
	}
	return elems, nil
}

// RenderTemplate draws the template with the values on the label type in s. It is the
// single way the app renders a label; the classic template gives the same bitmap as
// render.RenderShaped.
func RenderTemplate(tpl Template, v Values, s p1.Settings) (*p1.Bitmap, error) {
	elems, err := Resolve(tpl, v)
	if err != nil {
		return nil, err
	}
	area, face, err := render.Layouts(elems, s.CaptionSize)
	if err != nil {
		return nil, err
	}
	return render.RenderWith(s, area, face)
}
