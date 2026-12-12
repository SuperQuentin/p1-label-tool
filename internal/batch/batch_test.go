package batch_test

import (
	"reflect"
	"testing"

	"p1labelstudio/internal/batch"
	"p1labelstudio/internal/golden"
)

type goldenCase struct {
	Input  string  `json:"input"`
	Output [][]any `json:"output"`
}

func toItems(out [][]any) []batch.Item {
	var items []batch.Item
	for _, r := range out {
		items = append(items, batch.Item{QR: r[0].(string), Caption: r[1].(string), Copies: int(r[2].(float64))})
	}
	return items
}

func TestParseTextGolden(t *testing.T) {
	var cases []goldenCase
	golden.JSON(t, &cases, "batch_text.json")
	for i, c := range cases {
		got, want := batch.ParseText(c.Input), toItems(c.Output)
		if len(got) == 0 && len(want) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("case %d %q:\n got %v\nwant %v", i, c.Input, got, want)
		}
	}
}

func TestParseCSVGolden(t *testing.T) {
	var cases []goldenCase
	golden.JSON(t, &cases, "batch_csv.json")
	for i, c := range cases {
		got, err := batch.ParseCSV(c.Input)
		if err != nil {
			t.Errorf("case %d: %v", i, err)
			continue
		}
		if want := toItems(c.Output); !reflect.DeepEqual(got, want) {
			t.Errorf("case %d %q:\n got %v\nwant %v", i, c.Input, got, want)
		}
	}
}
