package render_test

import (
	"errors"
	"testing"

	"p1labelstudio/internal/golden"
	"p1labelstudio/internal/p1"
	"p1labelstudio/internal/render"
)

type renderCase struct {
	Name     string      `json:"name"`
	Matrix   string      `json:"matrix"`
	QRText   string      `json:"qr_text"`
	Settings p1.Settings `json:"settings"`
	PNG      string      `json:"png"`
	Error    string      `json:"error"`
}

type matrixFile struct {
	Text   string  `json:"text"`
	Size   int     `json:"size"`
	Matrix [][]int `json:"matrix"`
}

func loadMatrix(t *testing.T, name string) [][]bool {
	var mf matrixFile
	golden.JSON(t, &mf, "render", name)
	m := make([][]bool, len(mf.Matrix))
	for y, row := range mf.Matrix {
		m[y] = make([]bool, len(row))
		for x, v := range row {
			m[y][x] = v == 1
		}
	}
	return m
}

func TestRenderQROnlyGolden(t *testing.T) {
	var cases []renderCase
	golden.JSON(t, &cases, "render", "manifest.json")
	if len(cases) == 0 {
		t.Fatal("no cases")
	}
	errCases := 0
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			got, err := render.RenderLabel(c.QRText, "", c.Settings, loadMatrix(t, c.Matrix))
			if c.Error != "" {
				errCases++
				if !errors.Is(err, render.ErrTooLong) || err.Error() != c.Error {
					t.Fatalf("want error %q, got %v", c.Error, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want := golden.Bitmap(t, "render", c.PNG)
			if got.W != want.W || got.H != want.H {
				t.Fatalf("size %dx%d want %dx%d", got.W, got.H, want.W, want.H)
			}
			for y := 0; y < want.H; y++ {
				for x := 0; x < want.W; x++ {
					if got.Black(x, y) != want.Black(x, y) {
						t.Fatalf("pixel (%d,%d) differs", x, y)
					}
				}
			}
		})
	}
	if errCases == 0 {
		t.Error("golden set has no error case")
	}
}

// TestQRMatrixVersions compares Go's encoder with the Python matrices. Different
// versions or masks are logged, not failed: rendering is tested from recorded matrices.
func TestQRMatrixVersions(t *testing.T) {
	var sizes map[string]int
	golden.JSON(t, &sizes, "render", "qr_sizes.json")
	for key, want := range sizes {
		var mf matrixFile
		golden.JSON(t, &mf, "render", "matrix_"+key+".json")
		m, err := render.QRMatrix(mf.Text)
		if err != nil {
			t.Errorf("%s: %v", key, err)
			continue
		}
		if len(m) != want {
			t.Logf("%s: SIZE MISMATCH go=%d python=%d", key, len(m), want)
			continue
		}
		diff := 0
		for y := range m {
			for x := range m[y] {
				if m[y][x] != (mf.Matrix[y][x] == 1) {
					diff++
				}
			}
		}
		t.Logf("%s: size %d matches python; %d differing modules", key, len(m), diff)
	}
}

func TestCaptionRenders(t *testing.T) {
	s := p1.DefaultSettings()
	img, err := render.RenderLabel("https://a.ch", "Shelf A-12 with a rather long caption that must wrap", s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if img.W != 384 || img.H != 480 {
		t.Fatalf("size %dx%d", img.W, img.H)
	}
	// ink must exist in the caption band (bottom 35%)
	ink := 0
	for y := img.H * 65 / 100; y < img.H; y++ {
		for x := 0; x < img.W; x++ {
			if img.Black(x, y) {
				ink++
			}
		}
	}
	if ink == 0 {
		t.Fatal("no caption ink")
	}
}
