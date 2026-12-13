package templates

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"p1labelstudio/internal/p1"
	"p1labelstudio/internal/render"
)

// DrawingPrefix starts the template name of a history entry that prints a saved drawing
// ("drawing:name.png"). A real template cannot use it.
const DrawingPrefix = "drawing:"

// Errors of SaveUser and DeleteUser.
var (
	ErrBuiltin = errors.New("A built-in template cannot be replaced or deleted. Save your changes under another name.")
	ErrExists  = errors.New("a template with that name already exists")
)

// Problem is something wrong with a template. Element is the 0-based index of the element,
// or -1 for the template itself.
type Problem struct {
	Element int    `json:"element"`
	Message string `json:"message"`
}

// PayloadParams lists the parameters of a QR payload kind.
func PayloadParams(kind string) []string { return append([]string(nil), payloadParams[kind]...) }

// Problems checks a template like Validate does, but reports every problem and says which
// element it belongs to, so that an editor can show it next to the element.
func Problems(t Template) []Problem {
	out := []Problem{}
	add := func(i int, msg string) { out = append(out, Problem{Element: i, Message: msg}) }
	if err := validateName(t.Name); err != nil {
		add(-1, err.Error())
	}
	if err := p1.CheckHeat(t.Density, t.Speed); err != nil {
		add(-1, err.Error())
	}
	if len(t.Elements) == 0 {
		add(-1, "the template has no elements")
	}
	for i, e := range t.Elements {
		if e.Type == render.ElClassic && len(t.Elements) != 1 {
			add(i, "classic must be the only element")
		}
		if err := render.ValidateElement(e); err != nil {
			add(i, err.Error())
			continue
		}
		if err := checkStrings(e); err != nil {
			add(i, err.Error())
		}
	}
	return out
}

func validateName(name string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || len([]rune(trimmed)) > 60 || trimmed != name {
		return errors.New("A template needs a name of 1 to 60 characters, without spaces at the ends.")
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return errors.New("The template name must not contain control characters.")
		}
	}
	if strings.HasPrefix(strings.ToLower(name), DrawingPrefix) {
		return fmt.Errorf("The template name must not start with %q (it is reserved for drawings).", DrawingPrefix)
	}
	return nil
}

// checkStrings checks the placeholders and the payload of one element.
func checkStrings(src render.Element) error {
	elems := cloneElements([]render.Element{src})
	e := &elems[0]
	if err := visit(e, func(s *string, _ strContext) error {
		_, err := parseString(*s)
		return err
	}); err != nil {
		return err
	}
	if e.Payload != nil {
		if e.Type != render.ElQR {
			return errors.New("only a qr element has a payload")
		}
		allowed, ok := payloadParams[e.Payload.Kind]
		if !ok {
			return fmt.Errorf("unknown payload kind %q (use wifi, vcard, mailto or sms)", e.Payload.Kind)
		}
		for k := range e.Payload.Params {
			found := false
			for _, a := range allowed {
				found = found || a == k
			}
			if !found {
				return fmt.Errorf("the %s payload has no parameter %q (it has %s)", e.Payload.Kind, k, strings.Join(allowed, ", "))
			}
		}
	}
	return nil
}

// IsBuiltin reports whether a built-in template has this name.
func IsBuiltin(name string) bool {
	all, _ := Builtins()
	for _, t := range all {
		if t.Name == name {
			return true
		}
	}
	return false
}

// SafeFileName turns a template name into a file name (without extension): letters, digits,
// space, - and _ are kept, the rest becomes _.
func SafeFileName(name string) string {
	var b strings.Builder
	for _, r := range name {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == ' ' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.TrimSpace(b.String())
	if strings.Trim(out, "_ ") == "" {
		out = "template"
	}
	return out
}

// SaveUser writes the template to the user directory (validated first; a built-in's name
// is refused). If a user template with that name exists it is replaced only when overwrite
// is set, otherwise ErrExists comes back. It returns the file name.
func SaveUser(t Template, overwrite bool) (string, error) {
	if err := validateName(t.Name); err != nil {
		return "", err
	}
	if err := Validate(t); err != nil {
		return "", err
	}
	if IsBuiltin(t.Name) {
		return "", ErrBuiltin
	}
	raw, err := marshal(t)
	if err != nil {
		return "", err
	}
	if _, err := Parse(raw); err != nil { // what is written must load again
		return "", err
	}
	file := SafeFileName(t.Name) + ".json"
	existing := false
	for _, e := range Load().Entries {
		if !e.Builtin && e.Name == t.Name {
			file, existing = e.File, true
		}
	}
	path := filepath.Join(UserDir(), file)
	if !existing {
		if _, err := os.Stat(path); err == nil {
			return "", fmt.Errorf("The file %s already holds another template. Use another name.", file)
		}
	} else if !overwrite {
		return file, ErrExists
	}
	if err := os.MkdirAll(UserDir(), 0o755); err != nil {
		return "", err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return file, nil
}

func marshal(t Template) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(t); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// DeleteUser removes the user template with the name. A built-in cannot be deleted.
func DeleteUser(name string) error {
	if IsBuiltin(name) {
		return ErrBuiltin
	}
	for _, e := range Load().Entries {
		if !e.Builtin && e.Name == name {
			return os.Remove(filepath.Join(UserDir(), e.File))
		}
	}
	return fmt.Errorf("There is no template named %q.", name)
}
