// Package golden loads the files written by tools/make_golden.py (test helper).
package golden

import (
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"p1labelstudio/internal/p1"
)

// Path returns a path under testdata/golden (tests run in internal/<pkg>).
func Path(parts ...string) string {
	return filepath.Join(append([]string{"..", "..", "testdata", "golden"}, parts...)...)
}

// JSON decodes a golden JSON file into v.
func JSON(t testing.TB, v any, parts ...string) {
	t.Helper()
	b, err := os.ReadFile(Path(parts...))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("%v: %v", parts, err)
	}
}

// Bytes reads a golden file.
func Bytes(t testing.TB, parts ...string) []byte {
	t.Helper()
	b, err := os.ReadFile(Path(parts...))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Bitmap reads a PNG as a 1-bit bitmap.
func Bitmap(t testing.TB, parts ...string) *p1.Bitmap {
	t.Helper()
	f, err := os.Open(Path(parts...))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	return p1.FromImage(img)
}
