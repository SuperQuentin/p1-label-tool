package templates

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"p1labelstudio/internal/render"
)

// Placeholder kinds.
const (
	KindText    = "text"    // {name}: a field the user types
	KindCSV     = "csv"     // {csv:Column}: a column of a CSV row (typed in the form of a single label)
	KindDate    = "date"    // {date} or {date:02.01.2006}
	KindTime    = "time"    // {time} or {time:15:04}
	KindCounter = "counter" // {counter} or {counter:0001}
)

// Default layouts of {date} and {time} (Go reference time).
const (
	DefaultDateLayout = "02.01.2006"
	DefaultTimeLayout = "15:04"
)

// Field is one placeholder of a template. The UI builds a form from the KindText and
// KindCSV fields; the others are filled in by the app.
type Field struct {
	Key       string `json:"key"`       // name in Values.Fields: "name" or "csv:Column"
	Kind      string `json:"kind"`      // text, csv, date, time or counter
	Name      string `json:"name"`      // placeholder name, or the CSV column
	Arg       string `json:"arg"`       // format, for date, time and counter
	Label     string `json:"label"`     // label for the form
	Multiline bool   `json:"multiline"` // the value may span several lines (QR content, wrapped text)
	QR        bool   `json:"qr"`        // the value is (part of) a QR code: the QR helpers apply
	Sample    string `json:"sample"`    // a short value that fits any label, for thumbnails
}

var nameRE = regexp.MustCompile(`^[\p{L}_][\p{L}\p{N}_]*$`)

type placeholder struct {
	kind, name, arg string
}

func (p placeholder) key() string {
	if p.kind == KindCSV {
		return "csv:" + p.name
	}
	return p.name
}

type segment struct {
	lit string
	ph  *placeholder
}

func parsePlaceholder(body string) (*placeholder, error) {
	name, arg, hasArg := strings.Cut(body, ":")
	name = strings.TrimSpace(name)
	switch name {
	case KindDate, KindTime:
		return &placeholder{kind: name, name: name, arg: arg}, nil
	case KindCounter:
		if arg != "" && strings.Trim(arg, "0123456789") != "" {
			return nil, fmt.Errorf("Bad placeholder {%s}: a counter format is digits, like {counter:0001}.", body)
		}
		return &placeholder{kind: KindCounter, name: name, arg: arg}, nil
	case KindCSV:
		col := strings.TrimSpace(arg)
		if !hasArg || col == "" {
			return nil, fmt.Errorf("Bad placeholder {%s}: name the CSV column, like {csv:Column}.", body)
		}
		return &placeholder{kind: KindCSV, name: col}, nil
	}
	if hasArg || !nameRE.MatchString(name) {
		return nil, fmt.Errorf("Unknown placeholder {%s}: use {name} for a field (letters, digits and _), or {date}, {time}, {counter}, {csv:Column}. Write {{ and }} for literal braces.", body)
	}
	return &placeholder{kind: KindText, name: name}, nil
}

// parseString splits s into literal text and placeholders; {{ and }} are literal braces.
func parseString(s string) ([]segment, error) {
	var segs []segment
	var lit strings.Builder
	flush := func() {
		if lit.Len() > 0 {
			segs = append(segs, segment{lit: lit.String()})
			lit.Reset()
		}
	}
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '{' && i+1 < len(s) && s[i+1] == '{':
			lit.WriteByte('{')
			i += 2
		case c == '}' && i+1 < len(s) && s[i+1] == '}':
			lit.WriteByte('}')
			i += 2
		case c == '{':
			j := strings.IndexByte(s[i:], '}')
			if j < 0 {
				return nil, fmt.Errorf("Unclosed placeholder in %q: a { needs its }.", clip(s))
			}
			ph, err := parsePlaceholder(s[i+1 : i+j])
			if err != nil {
				return nil, err
			}
			flush()
			segs = append(segs, segment{ph: ph})
			i += j + 1
		case c == '}':
			return nil, fmt.Errorf("Stray } in %q: write }} for a literal brace.", clip(s))
		default:
			lit.WriteByte(c)
			i++
		}
	}
	flush()
	return segs, nil
}

func clip(s string) string {
	if utf8.RuneCountInString(s) > 40 {
		return string([]rune(s)[:40]) + "..."
	}
	return s
}

// Values are what the placeholders of a template are filled with.
type Values struct {
	Fields  map[string]string // by Field.Key: custom fields, and "csv:Column"
	Now     time.Time         // for {date} and {time}; zero means now
	Counter int               // value of {counter}; required if the template uses one
}

func (v Values) resolve(s string) (string, error) {
	segs, err := parseString(s)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, sg := range segs {
		if sg.ph == nil {
			b.WriteString(sg.lit)
			continue
		}
		p := sg.ph
		switch p.kind {
		case KindText, KindCSV:
			val, ok := v.Fields[p.key()]
			if !ok {
				if p.kind == KindCSV {
					return "", fmt.Errorf("The CSV column %q has no value ({csv:%s}).", p.name, p.name)
				}
				return "", fmt.Errorf("The field {%s} has no value.", p.name)
			}
			b.WriteString(val)
		case KindDate, KindTime:
			now := v.Now
			if now.IsZero() {
				now = time.Now()
			}
			layout := p.arg
			if layout == "" {
				layout = DefaultDateLayout
				if p.kind == KindTime {
					layout = DefaultTimeLayout
				}
			}
			b.WriteString(now.Format(layout))
		case KindCounter:
			if v.Counter <= 0 {
				return "", fmt.Errorf("The template uses {counter} but no counter value was given.")
			}
			b.WriteString(fmt.Sprintf("%0*d", len(p.arg), v.Counter))
		}
	}
	return b.String(), nil
}

// strContext says what a string of an element is used for.
type strContext struct {
	qr, multiline, ean bool
}

// visit calls fn for every string of the element that may hold placeholders.
func visit(e *render.Element, fn func(s *string, c strContext) error) error {
	ctx := strContext{qr: e.Type == render.ElQR || e.Type == render.ElClassic, ean: e.Type == render.ElBarcode && e.Kind == "ean13"}
	dataCtx := ctx
	dataCtx.multiline = ctx.qr
	textCtx := strContext{multiline: e.Wrap}
	if err := fn(&e.Data, dataCtx); err != nil {
		return err
	}
	if e.Type == render.ElClassic { // the caption of a classic label is plain text
		textCtx.multiline = false
	}
	for _, p := range []*string{&e.Text, &e.Path, &e.Kind} {
		c := textCtx
		if p == &e.Path || p == &e.Kind {
			c = strContext{}
		}
		if err := fn(p, c); err != nil {
			return err
		}
	}
	if e.Payload != nil {
		for k, v := range e.Payload.Params {
			v := v
			if err := fn(&v, strContext{qr: true}); err != nil {
				return err
			}
			e.Payload.Params[k] = v
		}
	}
	return nil
}

// Placeholders lists the placeholders of the template in order of first appearance, each
// once. A malformed placeholder is skipped (Validate reports it).
func Placeholders(tpl Template) []Field {
	var out []Field
	seen := map[string]int{}
	elems := cloneElements(tpl.Elements)
	for i := range elems {
		_ = visit(&elems[i], func(s *string, c strContext) error {
			segs, err := parseString(*s)
			if err != nil {
				return nil
			}
			for _, sg := range segs {
				if sg.ph == nil {
					continue
				}
				p := sg.ph
				key := p.key()
				if p.kind == KindDate || p.kind == KindTime || p.kind == KindCounter {
					key = p.kind + ":" + p.arg
				}
				idx, ok := seen[key]
				if !ok {
					f := Field{Key: p.key(), Kind: p.kind, Name: p.name, Arg: p.arg, Sample: "P1"}
					f.Label = tpl.Labels[f.Key]
					if f.Label == "" {
						f.Label = p.name
						if p.kind == KindCSV {
							f.Label = "CSV " + p.name
						}
					}
					idx = len(out)
					seen[key] = idx
					out = append(out, f)
				}
				f := &out[idx]
				f.Multiline = f.Multiline || c.multiline
				f.QR = f.QR || c.qr
				if c.ean {
					f.Sample = "5901234123457"
				}
			}
			return nil
		})
	}
	return out
}

// FormFields are the placeholders the user fills in: the custom and CSV ones.
func FormFields(tpl Template) []Field {
	var out []Field
	for _, f := range Placeholders(tpl) {
		if f.Kind == KindText || f.Kind == KindCSV {
			out = append(out, f)
		}
	}
	return out
}

// UsesCounter reports whether the template has a {counter}.
func UsesCounter(tpl Template) bool {
	for _, f := range Placeholders(tpl) {
		if f.Kind == KindCounter {
			return true
		}
	}
	return false
}
