package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"sort"
	"strings"

	"p1labelstudio/internal/labeltypes"
	"p1labelstudio/internal/p1"
	"p1labelstudio/internal/pystr"
	"p1labelstudio/internal/templates"
)

const (
	maxCopies     = 99
	maxFieldBytes = 4000
	maxFields     = 64
	maxTemplates  = 200
)

// JobRequest is the body of POST /jobs and POST /preview.
type JobRequest struct {
	Printer string `json:"printer"`
	// Template is the name of a template (a JSON string) or a whole template (a JSON object).
	Template json.RawMessage   `json:"template"`
	Fields   map[string]string `json:"fields"`
	Copies   int               `json:"copies"`
}

// sanitizeSettings keeps the label settings and drops what only means something on the
// desktop (how it reaches the printer, and the cloud connection with its token).
func sanitizeSettings(s p1.Settings) p1.Settings {
	s.Connection, s.MAC, s.Channel, s.ComPort = "", "", 0, ""
	s.CloudURL, s.CloudToken, s.CloudPrinter = "", "", ""
	return s
}

// validateSettings checks label settings pushed by a client.
func validateSettings(s p1.Settings) error {
	t := labeltypes.OfSettings(s)
	labeltypes.Normalize(&t)
	if err := labeltypes.Validate(t); err != nil {
		return err
	}
	if s.Orientation != "" && !labeltypes.ValidOrientation(s.Orientation) {
		return fmt.Errorf("Unknown orientation %q.", s.Orientation)
	}
	if s.TailSide != "" && s.TailSide != "left" && s.TailSide != "right" {
		return fmt.Errorf("The tail side must be left or right, not %q.", s.TailSide)
	}
	switch {
	case s.Density < 0 || s.Density > 15:
		return errors.New("The density must be between 0 and 15.")
	case s.Speed < 1 || s.Speed > 30:
		return errors.New("The speed must be between 1 and 30.")
	case s.CaptionSize < 10 || s.CaptionSize > 600:
		return errors.New("The caption size must be between 10 and 600 dots.")
	case s.XOffsetMM < -10 || s.XOffsetMM > 10:
		return errors.New("The x offset must be between -10 and 10 mm.")
	}
	return nil
}

// printerSettings loads the label settings of a printer: the defaults, then what a client pushed.
func (s *Server) printerSettings(id string) (p1.Settings, error) {
	raw, err := s.store.PrinterSettings(id)
	if err != nil {
		return p1.Settings{}, err
	}
	set := p1.DefaultSettings()
	if err := json.Unmarshal(raw, &set); err != nil {
		return set, fmt.Errorf("stored settings of %s: %w", id, err)
	}
	return set, nil
}

// checkTemplate refuses what a server must not do for a client. An image element that
// reads a file by path would let a client print any image file of the server.
func checkTemplate(t templates.Template) error {
	for i, e := range t.Elements {
		if e.Path != "" {
			return fmt.Errorf("element %d: an image can only be embedded (data), not read from a path, on the server", i+1)
		}
	}
	return nil
}

// resolveTemplate turns the template of a request (name or object) into a template.
func (s *Server) resolveTemplate(raw json.RawMessage) (templates.Template, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return templates.Template{}, errors.New("The template is required (a name or a template object).")
	}
	if raw[0] == '"' {
		var name string
		if err := json.Unmarshal(raw, &name); err != nil {
			return templates.Template{}, err
		}
		return s.findTemplate(name)
	}
	t, err := templates.Parse(raw)
	if err != nil {
		return t, err
	}
	return t, checkTemplate(t)
}

func (s *Server) findTemplate(name string) (templates.Template, error) {
	all, _ := templates.Builtins()
	for _, t := range all {
		if t.Name == name {
			return t, nil
		}
	}
	raw, err := s.store.UserTemplate(name)
	if errors.Is(err, ErrNotFound) {
		return templates.Template{}, fmt.Errorf("There is no template named %q.", name)
	}
	if err != nil {
		return templates.Template{}, &storeFailure{err}
	}
	return templates.Parse(raw)
}

// formValues keeps the fields the template asks for (missing ones are empty, like the
// desktop app does) and refuses fields it does not know.
func formValues(tpl templates.Template, fields map[string]string) (map[string]string, error) {
	if len(fields) > maxFields {
		return nil, errors.New("Too many fields.")
	}
	form := templates.FormFields(tpl)
	known := map[string]bool{}
	values := map[string]string{}
	any := false
	for _, f := range form {
		known[f.Key] = true
		v := fields[f.Key]
		if len(v) > maxFieldBytes {
			return nil, fmt.Errorf("The field %q is too long (at most %d bytes).", f.Key, maxFieldBytes)
		}
		values[f.Key] = v
		any = any || pystr.Strip(v) != ""
	}
	for k := range fields {
		if !known[k] {
			return nil, fmt.Errorf("The template %q has no field %q.", tpl.Name, k)
		}
	}
	if tpl.Name == templates.ClassicName {
		if pystr.Strip(values["qr"]) == "" {
			return nil, errors.New("Enter the QR content first.")
		}
	} else if len(values) > 0 && !any {
		return nil, errors.New("Fill in the label first.")
	}
	return values, nil
}

// summary is the text shown in the job list.
func summary(tpl templates.Template, values map[string]string) string {
	var parts []string
	for _, f := range templates.FormFields(tpl) {
		if v := pystr.Strip(values[f.Key]); v != "" {
			parts = append(parts, strings.Join(strings.Fields(v), " "))
		}
	}
	text := tpl.Name
	if len(parts) > 0 {
		text += ": " + strings.Join(parts, " | ")
	}
	if r := []rune(text); len(r) > 160 {
		text = string(r[:160]) + "..."
	}
	return text
}

// renderRequest renders a request for its printer. With a counter template every copy is a
// job of its own (its own number, taken after the committed ones and the ones still
// queued); otherwise one job prints all the copies. The caller holds submitMu when the
// jobs are going to be stored.
func (s *Server) renderRequest(req JobRequest) (jobs []NewJob, first *p1.Bitmap, err error) {
	if req.Copies == 0 {
		req.Copies = 1
	}
	if req.Copies < 0 || req.Copies > maxCopies {
		return nil, nil, fmt.Errorf("The copies must be between 1 and %d.", maxCopies)
	}
	set, err := s.printerSettings(req.Printer)
	if err != nil {
		return nil, nil, &storeFailure{err}
	}
	tpl, err := s.resolveTemplate(req.Template)
	if err != nil {
		return nil, nil, err
	}
	values, err := formValues(tpl, req.Fields)
	if err != nil {
		return nil, nil, err
	}
	set = tpl.Heat(set) // the density and speed of the template, if it has its own
	v := templates.Values{Fields: values, Now: s.Now().In(s.cfg.Location)}
	desc := summary(tpl, values)
	if !templates.UsesCounter(tpl) {
		bm, err := templates.RenderTemplate(tpl, v, set)
		if err != nil {
			return nil, nil, err
		}
		return []NewJob{{Bytes: p1.BuildJob(bm, set, req.Copies), Description: desc, Template: tpl.Name, Fields: values, Copies: req.Copies}}, bm, nil
	}
	n, err := s.store.NextCounter(tpl.Name)
	if err != nil {
		return nil, nil, &storeFailure{err}
	}
	for c := 0; c < req.Copies; c++ {
		v.Counter = n + c
		bm, err := templates.RenderTemplate(tpl, v, set)
		if err != nil {
			return nil, nil, err
		}
		if first == nil {
			first = bm
		}
		jobs = append(jobs, NewJob{Bytes: p1.BuildJob(bm, set, 1), Description: fmt.Sprintf("%s (#%d)", desc, v.Counter),
			Template: tpl.Name, Fields: values, Copies: 1, CounterTpl: tpl.Name, CounterVal: v.Counter})
	}
	return jobs, first, nil
}

func encodePNG(bm *p1.Bitmap) ([]byte, error) {
	var buf bytes.Buffer
	err := png.Encode(&buf, bm.ToImage())
	return buf.Bytes(), err
}

func jsonBytes(v any) ([]byte, error) { return json.Marshal(v) }

func sortStrings(s []string) { sort.Strings(s) }
