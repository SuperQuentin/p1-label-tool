package server

import (
	"bytes"
	"strconv"
	"strings"
	"testing"

	"p1labelstudio/internal/p1"
)

// a tiny valid PNG (1 x 1 gray) embedded as data
const tinyPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAAAAAA6fptVAAAACklEQVR4nGNgAAAAAgABSK+kcQAAAABJRU5ErkJggg=="

func tunedTemplate(extra string) string {
	return `{"name":"hot photo",` + extra + `"elements":[{"type":"image","x":0,"y":0,"w":"100%","h":"60%","data":"` + tinyPNG + `","dither":"bayer",` +
		`"tune":{"invert":true,"method":"atkinson","min_dot":"remove","max_black":50}}]}`
}

func TestTemplateTuneAndHeat(t *testing.T) {
	e := newEnv(t)
	put := func(name, body string) int {
		resp, _ := e.do("PUT", "/templates/"+strings.ReplaceAll(name, " ", "%20"), tokCli, body)
		return resp.StatusCode
	}
	if c := put("hot photo", tunedTemplate(`"density":14,"speed":3,`)); c != 200 {
		t.Fatalf("PUT: %d", c)
	}
	for name, body := range map[string]string{
		"density 16": tunedTemplate(`"density":16,`),
		"speed 0":    tunedTemplate(`"speed":0,`),
		"bad tune":   strings.Replace(tunedTemplate(``), `"invert":true`, `"brightness":900`, 1),
	} {
		if c := put("hot photo", body); c != 400 {
			t.Errorf("%s: %d, want 400", name, c)
		}
	}

	// the job carries the template's own density and speed; another template keeps the printer's
	e.post("p1-a", "hot photo", nil, 2)
	_, hot := e.next("p1-a", tokA)
	if !bytes.Contains(hot, []byte("DENSITY 14\r\n")) || !bytes.Contains(hot, []byte("SPEED 3\r\n")) {
		t.Errorf("job without the template's heat: %q", hot[:80])
	}
	e.post("p1-a", "classic", map[string]string{"qr": "x"}, 1)
	_, plain := e.next("p1-a", tokA)
	def := p1.DefaultSettings()
	if !bytes.Contains(plain, []byte("DENSITY "+itoa(def.Density)+"\r\n")) || bytes.Contains(plain, []byte("DENSITY 14")) {
		t.Errorf("the heat leaked to another label: %q", plain[:80])
	}
	// an inline template (the cloud client sends it whole) works the same
	e.post("p1-a", map[string]any{"name": "inline", "density": 2, "elements": []map[string]any{{"type": "text", "text": "a", "size": 30}}}, nil, 1)
	_, inl := e.next("p1-a", tokA)
	if !bytes.Contains(inl, []byte("DENSITY 2\r\n")) {
		t.Errorf("inline template heat: %q", inl[:60])
	}
	// the tune is rendered: the preview works, and an unknown curve is a clear 400
	resp, body := e.do("POST", "/preview", tokCli, map[string]any{"printer": "p1-a", "template": "hot photo"})
	if resp.StatusCode != 200 {
		t.Errorf("preview: %d %s", resp.StatusCode, body)
	}
	curve := strings.Replace(tunedTemplate(``), `"invert":true`, `"curve":"nothing"`, 1)
	if c := put("hot photo", curve); c != 200 {
		t.Fatalf("a curve name is accepted at upload: %d", c)
	}
	resp, body = e.do("POST", "/jobs", tokCli, map[string]any{"printer": "p1-a", "template": "hot photo"})
	if resp.StatusCode != 400 || !strings.Contains(string(body), "tone curve") {
		t.Errorf("unknown curve: %d %s", resp.StatusCode, body)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
