package batch

import (
	"strings"
	"testing"
)

func TestParseTable(t *testing.T) {
	tb, err := ParseTable("\xef\xbb\xbfName;Qty ;Link\nAnna;2;https://a\n\n  ;;\nBob;x;\n")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(tb.Header, "|") != "Name|Qty|Link" || len(tb.Rows) != 2 {
		t.Fatalf("%+v", tb)
	}
	if strings.Join(tb.Rows[1], "|") != "Bob|x|" {
		t.Errorf("short row not padded: %q", tb.Rows[1])
	}
	if _, err := ParseTable("  \n\n"); err == nil {
		t.Error("empty file accepted")
	}
}

func TestAutoMapAndColumn(t *testing.T) {
	tb, _ := ParseTable("name,CODE,Code,Copies\nA,1,2,3\n")
	m := tb.AutoMap([]string{"name", "Code", "code", "missing"})
	if m["name"] != "name" || m["Code"] != "Code" || m["missing"] != "" {
		t.Errorf("%v", m)
	}
	if m["code"] != "CODE" { // no exact match: the first column that differs only in case
		t.Errorf("case-insensitive: %v", m)
	}
	if _, has := m["missing"]; has {
		t.Error("a missing column was mapped")
	}
}

func TestMapRow(t *testing.T) {
	tb, _ := ParseTable("Name,Qty,N\nAnna,3,\nBob,,5\nCy,0,7\n")
	keys := []string{"csv:Name", "text"}
	row, err := tb.Map(0, keys, map[string]string{"csv:Name": "Name"}, map[string]bool{"csv:Name": true}, "Qty")
	if err != nil || row.Fields["csv:Name"] != "Anna" || row.Fields["text"] != "" || row.Copies != 3 {
		t.Errorf("%+v %v", row, err)
	}
	if r, _ := tb.Map(1, keys, map[string]string{"csv:Name": "Name"}, nil, "Qty"); r.Copies != 1 {
		t.Errorf("blank copies: %+v", r)
	}
	if r, _ := tb.Map(2, keys, map[string]string{"csv:Name": "Name"}, nil, "Qty"); r.Copies != 1 {
		t.Errorf("zero copies: %+v", r)
	}
	if r, _ := tb.Map(0, keys, map[string]string{"csv:Name": "Name"}, nil, ""); r.Copies != 1 {
		t.Errorf("no copies column: %+v", r)
	}
	if _, err := tb.Map(0, keys, map[string]string{"csv:Name": "Nope"}, nil, ""); err == nil || !strings.Contains(err.Error(), `no column "Nope"`) {
		t.Errorf("missing column: %v", err)
	}
	if _, err := tb.Map(0, keys, map[string]string{}, map[string]bool{"csv:Name": true}, ""); err == nil {
		t.Error("an unmapped required field was accepted")
	}
	if _, err := tb.Map(0, keys, map[string]string{"csv:Name": "Name"}, nil, "Nope"); err == nil {
		t.Error("missing copies column accepted")
	}
	if _, err := tb.Map(9, keys, nil, nil, ""); err == nil {
		t.Error("row out of range")
	}
	// the old two-column files still go through ParseCSV
	items, err := ParseCSV("qr,caption\nhttps://a,hello\n")
	if err != nil || len(items) != 1 || items[0].Caption != "hello" {
		t.Errorf("old format: %+v %v", items, err)
	}
}
