package p1

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// HistoryEntry is one printed label; JSON names match the Python dataclass.
type HistoryEntry struct {
	QR      string `json:"qr"`
	Caption string `json:"caption"`
	Copies  int    `json:"copies"`
	When    string `json:"when"`
	OK      bool   `json:"ok"`

	// Set for labels printed from a template other than the classic QR + caption (QR and
	// Caption then hold a summary of the fields). Left out of the file when empty, so
	// classic entries stay as the Python app writes them.
	Template string            `json:"template,omitempty"`
	Fields   map[string]string `json:"fields,omitempty"`  // the values typed in the form, by field key
	Counter  int               `json:"counter,omitempty"` // first {counter} value used
}

// NewHistoryEntry fills the defaults Python uses (now, ok = true).
func NewHistoryEntry(qr, caption string, copies int) HistoryEntry {
	return HistoryEntry{QR: qr, Caption: caption, Copies: copies,
		When: time.Now().Format("2006-01-02 15:04:05"), OK: true}
}

// HistoryPath is the history file shared with the Python app.
func HistoryPath() string { return filepath.Join(DataDir, "history.json") }

const historyMax = 2000

// History is the print history, newest first.
type History struct{ Entries []HistoryEntry }

// LoadHistory reads the history file. Like Python, any unreadable or malformed file
// (including an entry with an unknown or missing "qr" key) yields an empty history.
func LoadHistory() *History {
	h := &History{}
	raw, err := os.ReadFile(HistoryPath())
	if err != nil {
		return h
	}
	var generic []map[string]json.RawMessage
	if json.Unmarshal(raw, &generic) != nil {
		return h
	}
	known := map[string]bool{"qr": true, "caption": true, "copies": true, "when": true, "ok": true,
		"template": true, "fields": true, "counter": true}
	for _, e := range generic {
		if _, ok := e["qr"]; !ok {
			return h
		}
		for k := range e {
			if !known[k] {
				return h
			}
		}
	}
	var rawEntries []json.RawMessage
	if json.Unmarshal(raw, &rawEntries) != nil {
		return h
	}
	entries := make([]HistoryEntry, len(rawEntries))
	for i, re := range rawEntries {
		// defaults for absent fields, as in the Python dataclass ("when" defaults to now)
		entries[i] = HistoryEntry{Copies: 1, OK: true, When: time.Now().Format("2006-01-02 15:04:05")}
		if json.Unmarshal(re, &entries[i]) != nil {
			return h
		}
	}
	h.Entries = entries
	return h
}

// Add puts the entry first, keeps at most 2000 entries and saves the file (indent 1).
func (h *History) Add(e HistoryEntry) error {
	h.Entries = append([]HistoryEntry{e}, h.Entries...)
	if len(h.Entries) > historyMax {
		h.Entries = h.Entries[:historyMax]
	}
	return h.save()
}

// Remove deletes the entries at the given indexes (duplicates ignored) and saves the file.
// If any index is out of range nothing is removed and an error is returned.
func (h *History) Remove(indexes []int) error {
	drop := make(map[int]bool, len(indexes))
	for _, i := range indexes {
		if i < 0 || i >= len(h.Entries) {
			return fmt.Errorf("history index %d out of range", i)
		}
		drop[i] = true
	}
	if len(drop) == 0 {
		return nil
	}
	kept := make([]HistoryEntry, 0, len(h.Entries)-len(drop))
	for i, e := range h.Entries {
		if !drop[i] {
			kept = append(kept, e)
		}
	}
	h.Entries = kept
	return h.save()
}

// Clear deletes every entry and saves the file.
func (h *History) Clear() error {
	h.Entries = nil
	return h.save()
}

func (h *History) save() error {
	if err := os.MkdirAll(DataDir, 0o755); err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	entries := h.Entries
	if entries == nil {
		entries = []HistoryEntry{} // "[]", not "null"
	}
	if err := enc.Encode(entries); err != nil {
		return err
	}
	return os.WriteFile(HistoryPath(), buf.Bytes(), 0o644)
}
