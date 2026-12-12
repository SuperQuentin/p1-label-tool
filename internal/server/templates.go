package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"p1labelstudio/internal/templates"
)

// TemplateInfo is a template as the list shows it.
type TemplateInfo struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Builtin     bool              `json:"builtin"`
	Fields      []templates.Field `json:"fields"`
	UsesCounter bool              `json:"uses_counter"`
}

func info(t templates.Template, builtin bool) TemplateInfo {
	f := templates.FormFields(t)
	if f == nil {
		f = []templates.Field{}
	}
	return TemplateInfo{Name: t.Name, Description: t.Description, Builtin: builtin, Fields: f, UsesCounter: templates.UsesCounter(t)}
}

// GET /templates: the built-in templates, then the stored ones.
func (s *Server) listTemplates(w http.ResponseWriter, r *http.Request) {
	out := []TemplateInfo{}
	built, _ := templates.Builtins()
	for _, t := range built {
		out = append(out, info(t, true))
	}
	user, err := s.store.UserTemplates()
	if err != nil {
		s.internal(w, err)
		return
	}
	names := make([]string, 0, len(user))
	for n := range user {
		names = append(names, n)
	}
	sortStrings(names)
	for _, n := range names {
		t, err := templates.Parse(user[n])
		if err != nil {
			s.logf("stored template %q is invalid: %v", n, err)
			continue
		}
		out = append(out, info(t, false))
	}
	writeJSON(w, http.StatusOK, map[string]any{"templates": out})
}

// GET /templates/{name}/fields: the form fields of a template.
func (s *Server) templateFields(w http.ResponseWriter, r *http.Request) {
	t, err := s.findTemplate(r.PathValue("name"))
	if err != nil {
		var sf *storeFailure
		if errors.As(err, &sf) {
			s.internal(w, err)
			return
		}
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	i := info(t, templates.IsBuiltin(t.Name))
	writeJSON(w, http.StatusOK, map[string]any{"name": t.Name, "fields": i.Fields, "uses_counter": i.UsesCounter})
}

// PUT /templates/{name}: the body is the template, whose name must be the one of the path.
func (s *Server) putTemplate(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	r.Body = http.MaxBytesReader(w, r.Body, maxJobBody)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var mb *http.MaxBytesError
		if errors.As(err, &mb) {
			writeErr(w, http.StatusRequestEntityTooLarge, "the template is too big")
		} else {
			writeErr(w, http.StatusBadRequest, err.Error())
		}
		return
	}
	t, err := templates.Parse(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf")))
	if err == nil {
		err = checkTemplate(t)
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if t.Name != name {
		writeErr(w, http.StatusBadRequest, "the name in the template must be the name in the URL")
		return
	}
	if templates.IsBuiltin(name) {
		writeErr(w, http.StatusConflict, templates.ErrBuiltin.Error())
		return
	}
	// Stored compactly, in the form the server parses again.
	stored, err := json.Marshal(t)
	if err != nil {
		s.internal(w, err)
		return
	}
	if err := s.store.PutTemplate(name, stored, s.Now(), maxTemplates); err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info(t, false))
}

// DELETE /templates/{name}
func (s *Server) deleteTemplate(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if templates.IsBuiltin(name) {
		writeErr(w, http.StatusConflict, templates.ErrBuiltin.Error())
		return
	}
	if err := s.store.DeleteTemplate(name); err != nil {
		s.storeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
