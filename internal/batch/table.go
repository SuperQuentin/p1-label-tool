package batch

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"p1labelstudio/internal/pystr"
)

// Table is a CSV file read as a header row and data rows, for filling the placeholders of
// a template (the older qr, caption, copies format is read by ParseCSV).
type Table struct {
	Header []string   `json:"header"`
	Rows   [][]string `json:"rows"` // every row has len(Header) cells
}

// maxTableRows bounds a batch file.
const maxTableRows = 5000

// ReadTable reads a CSV or text file as a Table.
func ReadTable(path string) (Table, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Table{}, err
	}
	if !utf8.Valid(b) {
		return Table{}, os.ErrInvalid
	}
	return ParseTable(string(b))
}

// ParseTable reads CSV content (the delimiter is sniffed like ParseCSV does). The first
// non-empty row is the header. Cells are trimmed; short rows are padded, blank rows skipped.
func ParseTable(content string) (Table, error) {
	content = strings.TrimPrefix(content, "\xef\xbb\xbf")
	sample := content
	if r := []rune(sample); len(r) > 4096 {
		sample = string(r[:4096])
	}
	delim, skipSpace := sniff(sample)
	rd := csv.NewReader(strings.NewReader(content))
	rd.Comma = delim
	rd.LazyQuotes = true
	rd.FieldsPerRecord = -1
	rd.TrimLeadingSpace = skipSpace
	var t Table
	for {
		row, err := rd.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return Table{}, err
		}
		blank := true
		for i := range row {
			row[i] = pystr.Strip(row[i])
			blank = blank && row[i] == ""
		}
		if blank {
			continue
		}
		if t.Header == nil {
			t.Header = row
			continue
		}
		if len(t.Rows) >= maxTableRows {
			return Table{}, fmt.Errorf("The file has more than %d rows.", maxTableRows)
		}
		for len(row) < len(t.Header) {
			row = append(row, "")
		}
		t.Rows = append(t.Rows, row[:len(t.Header)])
	}
	if t.Header == nil {
		return Table{}, errors.New("The file is empty.")
	}
	return t, nil
}

// Column returns the index of the header named name, or -1. An exact match wins over a
// match that ignores case and surrounding spaces.
func (t Table) Column(name string) int {
	for i, h := range t.Header {
		if h == name {
			return i
		}
	}
	for i, h := range t.Header {
		if strings.EqualFold(pystr.Strip(h), pystr.Strip(name)) {
			return i
		}
	}
	return -1
}

// AutoMap proposes, for every wanted name (a placeholder), the header of the column of that
// name (exact, then ignoring case). Names without a column are left out.
func (t Table) AutoMap(wanted []string) map[string]string {
	m := map[string]string{}
	for _, w := range wanted {
		if i := t.Column(w); i >= 0 {
			m[w] = t.Header[i]
		}
	}
	return m
}

// Row is one row of a table seen through a mapping.
type Row struct {
	Fields map[string]string // by placeholder key
	Copies int
}

// Map reads the row at index n: Fields[key] is the cell of the column mapping[key]. A key
// whose column does not exist is an error, naming the column. A key that is not in the
// mapping is left empty unless required lists it, which is an error. copiesCol names the
// column holding the number of copies ("" = 1 each; a blank or bad cell counts as 1).
func (t Table) Map(n int, keys []string, mapping map[string]string, required map[string]bool, copiesCol string) (Row, error) {
	if n < 0 || n >= len(t.Rows) {
		return Row{}, fmt.Errorf("There is no row %d.", n+1)
	}
	r := Row{Fields: map[string]string{}, Copies: 1}
	for _, k := range keys {
		col, ok := mapping[k]
		if !ok || col == "" {
			if required[k] {
				return Row{}, fmt.Errorf("Choose a CSV column for %s.", k)
			}
			r.Fields[k] = ""
			continue
		}
		i := t.Column(col)
		if i < 0 {
			return Row{}, fmt.Errorf("The CSV has no column %q.", col)
		}
		r.Fields[k] = t.Rows[n][i]
	}
	if copiesCol != "" {
		i := t.Column(copiesCol)
		if i < 0 {
			return Row{}, fmt.Errorf("The CSV has no column %q for the copies.", copiesCol)
		}
		r.Copies = parseCopies(t.Rows[n][i])
	}
	return r, nil
}
