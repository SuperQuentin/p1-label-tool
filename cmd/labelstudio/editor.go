package main

// Template editor methods of the App. The editor shows the label rendered here by
// templates.RenderTemplate and draws boxes over it from the geometry computed here; it
// never renders anything itself.

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"p1labelstudio/internal/render"
	"p1labelstudio/internal/templates"
)

// EditorDoc is a template opened in the editor.
type EditorDoc struct {
	Template templates.Template `json:"template"`
	Builtin  bool               `json:"builtin"` // opened from a built-in: it can only be saved as a copy
	File     string             `json:"file"`    // user templates: the file
}

// blankTemplate is what "New template" starts with.
func blankTemplate() templates.Template {
	return templates.Template{Name: "my template", Description: "",
		Elements: []render.Element{{Type: render.ElText, X: render.Dim{}, Y: render.Dim{}, W: render.Dim{V: 100, Pct: true},
			H: render.Dim{V: 30, Pct: true}, Text: "{text}", Size: 48, Align: "center", VAlign: "middle", Shrink: true}}}
}

// OpenTemplateForEdit returns a copy of the named template for the editor ("" = a new
// one). A built-in opens as a copy under a free name.
func (a *App) OpenTemplateForEdit(name string) (EditorDoc, error) {
	cat := templates.Load()
	if name == "" {
		return EditorDoc{Template: blankTemplate()}, nil
	}
	for _, e := range cat.Entries {
		if e.Name != name {
			continue
		}
		t := e.Template
		t.Elements = append([]render.Element(nil), t.Elements...)
		for i := range t.Elements {
			if p := t.Elements[i].Payload; p != nil {
				q := &render.Payload{Kind: p.Kind, Params: map[string]string{}}
				for k, v := range p.Params {
					q.Params[k] = v
				}
				t.Elements[i].Payload = q
			}
		}
		if e.Builtin {
			t.Name = freeName(cat, name+" copy")
		}
		return EditorDoc{Template: t, Builtin: e.Builtin, File: e.File}, nil
	}
	return EditorDoc{}, fmt.Errorf("The template %q is not available.", name)
}

// freeName returns base, or base with a number, so that no template has that name.
func freeName(cat templates.Catalog, base string) string {
	if r := []rune(base); len(r) > 52 {
		base = string(r[:52])
	}
	taken := func(n string) bool { _, ok := cat.Find(n); return ok }
	if !taken(base) {
		return base
	}
	for i := 2; ; i++ {
		if n := fmt.Sprintf("%s %d", base, i); !taken(n) {
			return n
		}
	}
}

// EditorPreview is the template rendered for the editor.
type EditorPreview struct {
	PreviewResult
	Frame    render.Frame        `json:"frame"`    // where the content area lies on the bitmap
	Boxes    []render.Box        `json:"boxes"`    // per element, in dots of the content area
	Problems []templates.Problem `json:"problems"` // what Go finds wrong with the template
	Fields   []templates.Field   `json:"fields"`   // the placeholders to give a value for the preview
}

// EditorPreview renders the template as it is being edited. values fills the placeholders;
// a missing value gets the field's sample. Problems are returned instead of an image when
// the template is not valid; a rendering problem (a QR too big...) is in Error.
func (a *App) EditorPreview(t templates.Template, values map[string]string) EditorPreview {
	s := a.getSettings()
	out := EditorPreview{Problems: templates.Problems(t), Boxes: make([]render.Box, len(t.Elements))}
	out.Fields = templates.FormFields(t)
	if out.Fields == nil {
		out.Fields = []templates.Field{}
	}
	fr, err := render.FrameOf(s)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	out.Frame = fr
	for i, e := range t.Elements {
		if e.Type != render.ElClassic && render.ValidateElement(e) == nil {
			out.Boxes[i] = render.BoxOf(e, fr.CW, fr.CH)
		}
	}
	if len(out.Problems) > 0 {
		out.Error = "Fix the problems listed under the elements to see the label."
		return out
	}
	v := templates.Values{Fields: map[string]string{}, Now: time.Now(), Counter: 1}
	for _, f := range out.Fields {
		val := values[f.Key]
		if strings.TrimSpace(val) == "" {
			val = f.Sample
		}
		v.Fields[f.Key] = val
	}
	bm, err := templates.RenderTemplate(t, v, s)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	res := previewOf(bm, s)
	res.Error = ""
	out.PreviewResult = res
	return out
}

// SaveTemplateResult is the outcome of SaveTemplate. Exists asks the UI to confirm replacing
// the user template of that name.
type SaveTemplateResult struct {
	OK       bool                `json:"ok"`
	Exists   bool                `json:"exists"`
	File     string              `json:"file"`
	Error    string              `json:"error"`
	Problems []templates.Problem `json:"problems"`
}

// SaveTemplate validates the template and writes it to the user templates folder. A
// built-in's name is refused; replacing an existing user template needs overwrite.
func (a *App) SaveTemplate(t templates.Template, overwrite bool) SaveTemplateResult {
	if p := templates.Problems(t); len(p) > 0 {
		return SaveTemplateResult{Error: "The template has problems: " + p[0].Message, Problems: p}
	}
	file, err := templates.SaveUser(t, overwrite)
	switch {
	case errors.Is(err, templates.ErrExists):
		return SaveTemplateResult{Exists: true, File: file, Error: fmt.Sprintf("A template named %q already exists.", t.Name)}
	case err != nil:
		return SaveTemplateResult{Error: err.Error()}
	}
	return SaveTemplateResult{OK: true, File: file}
}

// DeleteTemplate deletes a user template (the UI confirms first). Built-ins cannot be deleted.
func (a *App) DeleteTemplate(name string) error { return templates.DeleteUser(name) }
