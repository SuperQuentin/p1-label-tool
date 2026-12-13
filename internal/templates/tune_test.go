package templates_test

import (
	"strings"
	"testing"

	"p1labelstudio/internal/p1"
	"p1labelstudio/internal/templates"
)

const tunedTemplate = `{"name":"photo","density":12,"speed":4,"elements":[{"type":"image","x":0,"y":0,"w":"100%","h":"100%","data":"iVBORw0KGgo=","dither":"bayer",` +
	`"tune":{"auto_levels":true,"brightness":10,"contrast":15,"gamma":1.2,"sharpen":1,"remove_background":true,"background_level":210,` +
	`"curve":"my roll","method":"atkinson","serpentine":false,"cell_size":6,"angle":15,"min_dot":"grow","max_black":60}}]}`

func TestTemplateTuneAndHeatParse(t *testing.T) {
	tpl, err := templates.Parse([]byte(tunedTemplate))
	if err != nil {
		t.Fatal(err)
	}
	e := tpl.Elements[0]
	if e.Tune == nil || e.Tune.Method != "atkinson" || e.Tune.Serpentine == nil || *e.Tune.Serpentine || *e.Tune.Angle != 15 ||
		e.Tune.MinDot != "grow" || e.Tune.Curve != "my roll" || tpl.Density == nil || *tpl.Density != 12 || *tpl.Speed != 4 {
		t.Errorf("parsed %+v / %+v", e.Tune, tpl)
	}
	s := p1.DefaultSettings()
	h := tpl.Heat(s)
	if h.Density != 12 || h.Speed != 4 || s.Density != 9 {
		t.Errorf("heat %d/%d (printer %d)", h.Density, h.Speed, s.Density)
	}
	if got := (templates.Template{}).Heat(s); got != s {
		t.Error("a template without heat must keep the settings")
	}
}

func TestTemplateTuneValidation(t *testing.T) {
	withTune := func(tune string) string {
		return `{"name":"p","elements":[{"type":"image","data":"iVBORw0KGgo=","tune":{` + tune + `}}]}`
	}
	if _, err := templates.Parse([]byte(withTune(`"brightness":10`))); err != nil {
		t.Fatal(err)
	}
	for name, tune := range map[string]string{
		"brightness":       `"brightness":300`,
		"contrast":         `"contrast":-101`,
		"gamma":            `"gamma":10`,
		"method":           `"method":"plaid"`,
		"min_dot":          `"min_dot":"huge"`,
		"max_black":        `"max_black":150`,
		"angle":            `"angle":30`,
		"cell":             `"cell_size":2`,
		"unknown key":      `"colour":3`,
		"sharpen":          `"sharpen":5`,
		"background_level": `"background_level":999`,
	} {
		if _, err := templates.Parse([]byte(withTune(tune))); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for name, raw := range map[string]string{
		"density":      strings.Replace(tunedTemplate, `"density":12`, `"density":16`, 1),
		"density-":     strings.Replace(tunedTemplate, `"density":12`, `"density":-1`, 1),
		"speed":        strings.Replace(tunedTemplate, `"speed":4`, `"speed":0`, 1),
		"speed big":    strings.Replace(tunedTemplate, `"speed":4`, `"speed":31`, 1),
		"tune on text": `{"name":"x","elements":[{"type":"text","text":"a","tune":{"invert":true}}]}`,
	} {
		if _, err := templates.Parse([]byte(raw)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// the editor's problem list names the element
	tpl, _ := templates.Parse([]byte(tunedTemplate))
	tpl.Elements[0].Tune.Contrast = 500
	d := 99
	tpl.Density = &d
	p := templates.Problems(tpl)
	var general, element bool
	for _, pr := range p {
		general = general || (pr.Element < 0 && strings.Contains(pr.Message, "density"))
		element = element || (pr.Element == 0 && strings.Contains(pr.Message, "Contrast"))
	}
	if !general || !element {
		t.Errorf("problems: %+v", p)
	}
}

func TestTemplateTuneSurvivesSaveAndLoad(t *testing.T) {
	useTempData(t)
	tpl, err := templates.Parse([]byte(tunedTemplate))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := templates.SaveUser(tpl, false); err != nil {
		t.Fatal(err)
	}
	got, ok := templates.Load().Find("photo")
	if !ok || got.Elements[0].Tune == nil || got.Elements[0].Tune.MaxBlack != 60 || got.Density == nil || *got.Density != 12 {
		t.Errorf("loaded %+v", got)
	}
}
