package labeltypes

import (
	"strings"
	"testing"

	"p1labelstudio/internal/p1"
)

func TestCatalogLoads(t *testing.T) {
	all, err := All()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 27 {
		t.Fatalf("only %d types", len(all))
	}
	ids := map[string]bool{}
	for _, ty := range all {
		if ids[ty.ID] {
			t.Errorf("duplicate id %s", ty.ID)
		}
		ids[ty.ID] = true
		if ty.Name == "" || ty.Description == "" || ty.Category == "" {
			t.Errorf("%s: missing text", ty.ID)
		}
		if err := Validate(ty); err != nil {
			t.Errorf("%s: %v", ty.ID, err)
		}
	}
	for _, id := range []string{"rect-50x60", "rect-20x10", "rrect-40x30", "round-20", "round-50", "cable-25x38+40", "cable-20x30+35", "cable-30x45+50", "cable-40x60+60", "continuous-50", "continuous-57", "blackmark-50x30", "custom"} {
		if !ids[id] {
			t.Errorf("missing %s", id)
		}
	}
	want := "Rectangle,Rounded,Round,Cable flag,Continuous,Black mark,Custom"
	if got := strings.Join(Categories(), ","); got != want {
		t.Errorf("categories %s", got)
	}
}

func TestDefaultSettingsMatchCatalog(t *testing.T) {
	d := p1.DefaultSettings()
	ty, ok := ByID(d.LabelType)
	if !ok {
		t.Fatal("default type not in catalog")
	}
	if got := Apply(ty, "", d); got != d {
		t.Errorf("applying the default type changes the settings:\n%+v\n%+v", got, d)
	}
}

func TestShapeSpecifics(t *testing.T) {
	f, _ := ByID("cable-25x38+40")
	if f.Name != "Cable 25\u00d738+40 mm" || f.WidthMM != 25 || f.HeightMM != 78 || f.BodyMM != 38 || f.FaceWMM != 12.5 || f.TailMM != 40 || f.TailWMM <= 0 || f.TailWMM > 12.5 || f.GapMM != 3 || !f.Editable {
		t.Errorf("%+v", f)
	}
	if all, _ := All(); !firstCable(all) {
		t.Error("the 25x38+40 roll must be the first cable entry")
	}
	r, _ := ByID("round-30")
	if r.WidthMM != 30 || r.HeightMM != 30 {
		t.Errorf("%+v", r)
	}
	c, _ := ByID("continuous-57")
	if c.Paper != "continuous" || c.GapMM != 0 || c.WidthMM != 57 {
		t.Errorf("%+v", c)
	}
	b, _ := ByID("blackmark-50x30")
	if b.Paper != "black_mark" {
		t.Errorf("%+v", b)
	}
}

func TestValidate(t *testing.T) {
	ok := Type{Shape: ShapeRect, Paper: "gap", WidthMM: 50, HeightMM: 30, GapMM: 3}
	if err := Validate(ok); err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(*Type){
		"width":       func(x *Type) { x.WidthMM = 9 },
		"width ":      func(x *Type) { x.WidthMM = 58 },
		"height":      func(x *Type) { x.HeightMM = 4 },
		"height ":     func(x *Type) { x.HeightMM = 501 },
		"gap":         func(x *Type) { x.GapMM = 11 },
		"gap ":        func(x *Type) { x.GapMM = -1 },
		"shape":       func(x *Type) { x.Shape = "star" },
		"paper":       func(x *Type) { x.Paper = "silk" },
		"numbers":     func(x *Type) { x.WidthMM = nan() },
		"continuous":  func(x *Type) { x.Shape = ShapeContinuous },
		"diameter":    func(x *Type) { x.Shape, x.WidthMM, x.HeightMM = ShapeRound, 55, 55 },
		"round":       func(x *Type) { x.Shape = ShapeRound },
		"radius":      func(x *Type) { x.Shape, x.CornerRadiusMM = ShapeRounded, 20 },
		"flag":        func(x *Type) { x.Shape, x.HeightMM = ShapeCableFlag, 60 },
		"flag length": func(x *Type) { x.Shape, x.BodyMM, x.FaceWMM, x.TailMM, x.TailWMM = ShapeCableFlag, 20, 10, 0, 5 },
		"tail wide":   func(x *Type) { x.Shape, x.BodyMM, x.FaceWMM, x.TailMM, x.TailWMM = ShapeCableFlag, 20, 10, 30, 11 },
	}
	for name, mod := range cases {
		x := ok
		mod(&x)
		if err := Validate(x); err == nil {
			t.Errorf("%s: accepted %+v", name, x)
		}
	}
	f := Type{Shape: ShapeCableFlag, Paper: "gap", BodyMM: 38, FaceWMM: 12.5, TailMM: 40, TailWMM: 10, GapMM: 3}
	Normalize(&f)
	if f.HeightMM != 78 || f.WidthMM != 25 {
		t.Errorf("cable size %gx%g", f.WidthMM, f.HeightMM)
	}
	if err := Validate(f); err != nil {
		t.Error(err)
	}
	f.BodyMM, f.TailMM = 300, 300 // 600 mm
	Normalize(&f)
	if err := Validate(f); err == nil {
		t.Error("600 mm cable label accepted")
	}
	f.BodyMM, f.TailMM, f.FaceWMM = 30, 30, 25 // 50 mm of faces
	Normalize(&f)
	if err := Validate(f); err == nil {
		t.Error("faces wider than the head accepted")
	}
}

func TestApplyKeepsOtherSettings(t *testing.T) {
	s := p1.DefaultSettings()
	s.MAC, s.Density, s.XOffsetMM = "AA:BB:CC:DD:EE:FF", 12, 1.5
	ty, _ := ByID("cable-25x38+40")
	got := Apply(ty, "landscape", s)
	if got.MAC != s.MAC || got.Density != 12 || got.XOffsetMM != 1.5 {
		t.Errorf("%+v", got)
	}
	if got.Shape != ShapeCableFlag || got.LabelWMM != 25 || got.LabelHMM != 78 || got.BodyMM != 38 || got.FaceWMM != 12.5 || got.TailMM != 40 || got.Orientation != "landscape" || got.LabelType != "cable-25x38+40" {
		t.Errorf("%+v", got)
	}
	if o := OfSettings(got); o.Name != "Cable 25\u00d738+40 mm" || o.Shape != ShapeCableFlag {
		t.Errorf("%+v", o)
	}
}

func nan() float64 { z := 0.0; return z / z }

func firstCable(all []Type) bool {
	for _, t := range all {
		if t.Shape == ShapeCableFlag {
			return t.ID == "cable-25x38+40"
		}
	}
	return false
}
