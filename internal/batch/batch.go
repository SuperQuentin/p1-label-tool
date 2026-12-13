// Package batch parses label batches: the semicolon text box and CSV files. Port of
// parse_batch and read_batch_csv from the original Python app (desktop/label_studio.py,
// removed after commit 3ca8fe5).
package batch

import (
	"encoding/csv"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"p1labelstudio/internal/pystr"
)

// Item is one label: QR text, caption and number of copies (>= 1).
type Item struct {
	QR      string `json:"qr"`
	Caption string `json:"caption"`
	Copies  int    `json:"copies"`
}

func parseCopies(s string) int {
	n, err := strconv.Atoi(pystr.Strip(s))
	if err != nil {
		return 1
	}
	return max(1, n)
}

// ParseText parses "qr ; caption ; copies" lines.
func ParseText(text string) []Item {
	var items []Item
	for _, line := range pystr.SplitLines(text) {
		parts := strings.Split(line, ";")
		for i := range parts {
			parts[i] = pystr.Strip(parts[i])
		}
		if parts[0] == "" {
			continue
		}
		it := Item{QR: parts[0], Copies: 1}
		if len(parts) > 1 {
			it.Caption = parts[1]
		}
		if len(parts) > 2 && parts[2] != "" {
			it.Copies = parseCopies(parts[2])
		}
		items = append(items, it)
	}
	return items
}

// ReadCSV reads a CSV file with columns qr[,caption[,copies]]; header row optional.
func ReadCSV(path string) ([]Item, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(b) {
		return nil, os.ErrInvalid
	}
	return ParseCSV(string(b))
}

// ParseCSV is ReadCSV on in-memory content. The delimiter (",", ";" or tab) is sniffed
// like Python's csv.Sniffer, except that its quoted-field heuristic is not ported
// (only the character-frequency heuristic is), so quoted files may sniff differently.
func ParseCSV(content string) ([]Item, error) {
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
	// Go skips blank lines, Python counts them as rows (matters for the header check only).
	headerAllowed := !(strings.HasPrefix(content, "\n") || strings.HasPrefix(content, "\r\n"))
	var items []Item
	first := true
	for {
		row, err := rd.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		isFirst := first && headerAllowed
		first = false
		if len(row) == 0 || pystr.Strip(row[0]) == "" {
			continue
		}
		if isFirst {
			switch strings.ToLower(pystr.Strip(row[0])) {
			case "qr", "url", "text", "data", "code":
				continue
			}
		}
		it := Item{QR: pystr.Strip(row[0]), Copies: 1}
		if len(row) > 1 {
			it.Caption = pystr.Strip(row[1])
		}
		if len(row) > 2 && pystr.Strip(row[2]) != "" {
			it.Copies = parseCopies(row[2])
		}
		items = append(items, it)
	}
	return items, nil
}

// sniff ports csv.Sniffer._guess_delimiter restricted to the delimiters ",;\t". On
// failure it returns ',' (Python falls back to the excel dialect).
func sniff(sample string) (rune, bool) {
	var data []string
	for _, l := range strings.Split(sample, "\n") {
		if l != "" {
			data = append(data, l)
		}
	}
	cands := []rune{',', ';', '\t'}
	type fc struct{ freq, count int }
	meta := map[rune][]fc{}
	modes := map[rune]fc{}
	delims := map[rune]fc{}
	chunk := min(10, len(data))
	iteration := 0
	for start, end := 0, chunk; start < len(data); start, end = end, end+chunk {
		iteration++
		for _, line := range data[start:min(end, len(data))] {
			for _, c := range cands {
				f := strings.Count(line, string(c))
				items := meta[c]
				found := false
				for i := range items {
					if items[i].freq == f {
						items[i].count++
						found = true
					}
				}
				if !found {
					items = append(items, fc{f, 1})
				}
				meta[c] = items
			}
		}
		for _, c := range cands {
			items := meta[c]
			if len(items) == 1 && items[0].freq == 0 {
				continue
			}
			if len(items) > 1 {
				best := 0
				for i, it := range items {
					if it.count > items[best].count {
						best = i
					}
				}
				rest := 0
				for i, it := range items {
					if i != best {
						rest += it.count
					}
				}
				modes[c] = fc{items[best].freq, items[best].count - rest}
			} else {
				modes[c] = items[0]
			}
		}
		total := float64(min(chunk*iteration, len(data)))
		consistency := 1.0
		for len(delims) == 0 && consistency >= 0.9 {
			for _, c := range cands {
				if v, ok := modes[c]; ok && v.freq > 0 && v.count > 0 && float64(v.count)/total >= consistency {
					delims[c] = v
				}
			}
			consistency -= 0.01
		}
		if len(delims) == 1 {
			for d := range delims {
				return d, skipInitial(data[0], d)
			}
		}
	}
	for _, d := range []rune{',', '\t', ';'} { // Sniffer.preferred order
		if _, ok := delims[d]; ok {
			return d, skipInitial(data[0], d)
		}
	}
	return ',', false
}

func skipInitial(line string, d rune) bool {
	return strings.Count(line, string(d)) == strings.Count(line, string(d)+" ")
}
