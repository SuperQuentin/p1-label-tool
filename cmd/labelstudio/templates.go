package main

// Template methods of the App: the template list for the picker, preview and print of a
// template, and the QR payload helpers. All rendering is done by templates.RenderTemplate.

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"p1labelstudio/internal/batch"
	"p1labelstudio/internal/p1"
	"p1labelstudio/internal/pystr"
	"p1labelstudio/internal/templates"
)

// maxCopies bounds the copies of one label.
const maxCopies = 99

// TemplateInfo is a template as the UI needs it: the form to build and what it prints.
type TemplateInfo struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Builtin     bool              `json:"builtin"`
	File        string            `json:"file"`
	Fields      []templates.Field `json:"fields"`       // the form: text and CSV placeholders
	UsesCounter bool              `json:"uses_counter"` // the label carries a running number
	NextCounter int               `json:"next_counter"` // the number the next label gets
}

// TemplateList is the template picker's content.
type TemplateList struct {
	Templates []TemplateInfo        `json:"templates"`
	Errors    []templates.LoadError `json:"errors"` // template files that could not be used
	Payloads  []string              `json:"payloads"`
}

// ListTemplates returns the built-in and user templates (user files are read again each time).
func (a *App) ListTemplates() TemplateList {
	cat := templates.Load()
	out := TemplateList{Errors: cat.Errors, Payloads: templates.PayloadKinds()}
	if out.Errors == nil {
		out.Errors = []templates.LoadError{}
	}
	for _, e := range cat.Entries {
		info := TemplateInfo{Name: e.Name, Description: e.Description, Builtin: e.Builtin, File: e.File,
			Fields: templates.FormFields(e.Template), UsesCounter: templates.UsesCounter(e.Template)}
		if info.Fields == nil {
			info.Fields = []templates.Field{}
		}
		if info.UsesCounter {
			info.NextCounter, _ = templates.NextCounter(e.Name)
		}
		out.Templates = append(out.Templates, info)
	}
	return out
}

// renderClassic is the original QR + caption label, drawn by the classic template.
func renderClassic(qr, caption string, s p1.Settings) (*p1.Bitmap, error) {
	return templates.RenderTemplate(templates.Classic(), templates.Values{Fields: map[string]string{"qr": qr, "caption": caption}}, s)
}

func findTemplate(name string) (templates.Template, error) {
	if name == "" || name == templates.ClassicName {
		return templates.Classic(), nil
	}
	if t, ok := templates.Load().Find(name); ok {
		return t, nil
	}
	return templates.Template{}, fmt.Errorf("The template %q is not available (is its file still in the templates folder?).", name)
}

// formValues keeps the fields the template asks for (missing ones are empty).
func formValues(tpl templates.Template, fields map[string]string) map[string]string {
	out := map[string]string{}
	for _, f := range templates.FormFields(tpl) {
		out[f.Key] = fields[f.Key]
	}
	return out
}

func anyContent(values map[string]string) bool {
	for _, v := range values {
		if pystr.Strip(v) != "" {
			return true
		}
	}
	return false
}

// PreviewTemplate renders the template with the typed values (and the next counter value,
// without using it). Nothing typed yet gives an empty result, like Preview.
func (a *App) PreviewTemplate(name string, fields map[string]string) PreviewResult {
	tpl, err := findTemplate(name)
	if err != nil {
		return PreviewResult{Error: err.Error()}
	}
	values := formValues(tpl, fields)
	if len(values) > 0 && !anyContent(values) {
		return PreviewResult{}
	}
	v := templates.Values{Fields: values, Now: time.Now()}
	if templates.UsesCounter(tpl) {
		if v.Counter, err = templates.NextCounter(tpl.Name); err != nil {
			return PreviewResult{Error: err.Error()}
		}
	}
	s := a.getSettings()
	bm, err := templates.RenderTemplate(tpl, v, s)
	if err != nil {
		return PreviewResult{Error: err.Error()}
	}
	return previewOf(bm, s)
}

// summary is the text the history shows for a template label.
func summary(tpl templates.Template, values map[string]string) string {
	var parts []string
	for _, f := range templates.FormFields(tpl) {
		if v := pystr.Strip(values[f.Key]); v != "" {
			parts = append(parts, strings.Join(strings.Fields(v), " "))
		}
	}
	text := strings.Join(parts, " | ")
	if r := []rune(text); len(r) > 200 {
		text = string(r[:200]) + "..."
	}
	return text
}

// PrintTemplate prints the template with the typed values. A template with a counter gets
// the next numbers (one per copy), saved when the print succeeded. The history keeps the
// template name and values, so a reprint recreates the label.
func (a *App) PrintTemplate(name string, fields map[string]string, copies int) error {
	tpl, err := findTemplate(name)
	if err != nil {
		return err
	}
	values := formValues(tpl, fields)
	copies = max(1, min(copies, maxCopies))
	if tpl.Name == templates.ClassicName { // a classic label is a plain history entry, as the Python app writes it
		if pystr.Strip(values["qr"]) == "" {
			return errors.New("Enter the QR content first.")
		}
		return a.Print([]batch.Item{{QR: values["qr"], Caption: pystr.Strip(values["caption"]), Copies: copies}})
	}
	if len(values) > 0 && !anyContent(values) {
		return errors.New("Fill in the label first.")
	}
	e := p1.HistoryEntry{QR: summary(tpl, values), Caption: tpl.Name, Copies: copies, Template: tpl.Name, Fields: values}
	return a.printEntries([]p1.HistoryEntry{e})
}

// buildJobs renders the labels of the entries. The first number a template's counter gives
// is recorded in the entry (a reprint keeps the recorded numbers); used collects, per
// template, the last number handed out, for the caller to save once the print succeeded.
func buildJobs(entries []p1.HistoryEntry, s p1.Settings, used map[string]int) ([][]byte, error) {
	var jobs [][]byte
	next := map[string]int{}
	now := time.Now()
	for i := range entries {
		e := &entries[i]
		copies := max(1, e.Copies)
		if file, ok := strings.CutPrefix(e.Template, templates.DrawingPrefix); ok { // a saved drawing
			bm, err := renderDrawingFile(file, e.Fields, s)
			if err != nil {
				return nil, err
			}
			jobs = append(jobs, p1.BuildJob(bm, drawingHeat(e.Fields, s), copies))
			continue
		}
		var tpl templates.Template
		var fields map[string]string
		if e.Template == "" { // classic label of the batch tab, the Python app or an old history
			tpl, fields = templates.Classic(), map[string]string{"qr": e.QR, "caption": e.Caption}
		} else {
			var err error
			if tpl, err = findTemplate(e.Template); err != nil {
				return nil, err
			}
			fields = e.Fields
		}
		v := templates.Values{Fields: fields, Now: now}
		if !templates.UsesCounter(tpl) {
			bm, err := templates.RenderTemplate(tpl, v, s)
			if err != nil {
				return nil, err
			}
			jobs = append(jobs, p1.BuildJob(bm, tpl.Heat(s), copies))
			continue
		}
		first := e.Counter
		if first <= 0 { // a new print: continue the template's numbers
			n, ok := next[tpl.Name]
			if !ok {
				var err error
				if n, err = templates.NextCounter(tpl.Name); err != nil {
					return nil, err
				}
			}
			first = n
			e.Counter = first
			next[tpl.Name] = first + copies
			used[tpl.Name] = first + copies - 1
		}
		for c := 0; c < copies; c++ { // every copy is a label of its own, with its own number
			v.Counter = first + c
			bm, err := templates.RenderTemplate(tpl, v, s)
			if err != nil {
				return nil, err
			}
			jobs = append(jobs, p1.BuildJob(bm, tpl.Heat(s), 1))
		}
	}
	return jobs, nil
}

// QRPayload builds the QR content for a helper form: kind is wifi, vcard, mailto or sms and
// params are its fields (see templates.BuildPayload).
func (a *App) QRPayload(kind string, params map[string]string) (string, error) {
	return templates.BuildPayload(kind, params)
}
