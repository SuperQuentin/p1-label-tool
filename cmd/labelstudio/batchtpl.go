package main

// Batch with templates: a CSV file with a header row fills the placeholders of a template.
// The placeholders ({csv:Column} and the typed {name} fields) are mapped to CSV columns,
// automatically by name and changeable in the UI; every row becomes one queued label.

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"p1labelstudio/internal/batch"
	"p1labelstudio/internal/p1"
	"p1labelstudio/internal/pystr"
	"p1labelstudio/internal/templates"
)

// TableInfo describes the CSV that was loaded.
type TableInfo struct {
	Loaded bool       `json:"loaded"`
	Header []string   `json:"header"`
	Rows   int        `json:"rows"`
	Sample [][]string `json:"sample"` // the first rows
}

func tableInfo(t batch.Table) TableInfo {
	n := min(5, len(t.Rows))
	return TableInfo{Loaded: true, Header: t.Header, Rows: len(t.Rows), Sample: t.Rows[:n]}
}

// LoadBatchTable asks for a CSV file with a header row and keeps it for the batch tab.
// Loaded is false when the dialog was cancelled.
func (a *App) LoadBatchTable() (TableInfo, error) {
	path, err := a.ui.OpenCSV()
	if err != nil || path == "" {
		return TableInfo{}, err
	}
	t, err := batch.ReadTable(path)
	if err != nil {
		if errors.Is(err, os.ErrInvalid) {
			err = errors.New("the file is not valid UTF-8 text")
		}
		return TableInfo{}, fmt.Errorf("Could not read file: %w", err)
	}
	a.mu.Lock()
	a.table = t
	a.mu.Unlock()
	return tableInfo(t), nil
}

// BatchPlan is what the UI needs to map a template to the loaded CSV.
type BatchPlan struct {
	Fields []templates.Field `json:"fields"` // the placeholders to map
	Auto   map[string]string `json:"auto"`   // field key -> CSV column, found by name
	Header []string          `json:"header"`
	Rows   int               `json:"rows"`
}

func (a *App) loadedTable() batch.Table {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.table
}

// fieldName is what a placeholder is called in a CSV header: the column of {csv:Column},
// the name of {name}.
func fieldName(f templates.Field) string { return f.Name }

// BatchPlanFor lists the placeholders of the template and the columns that match them by
// name (exactly, then ignoring case).
func (a *App) BatchPlanFor(template string) (BatchPlan, error) {
	tpl, err := findTemplate(template)
	if err != nil {
		return BatchPlan{}, err
	}
	t := a.loadedTable()
	plan := BatchPlan{Fields: templates.FormFields(tpl), Auto: map[string]string{}, Header: t.Header, Rows: len(t.Rows)}
	if plan.Fields == nil {
		plan.Fields = []templates.Field{}
	}
	if plan.Header == nil {
		plan.Header = []string{}
	}
	for _, f := range plan.Fields {
		if i := t.Column(fieldName(f)); i >= 0 {
			plan.Auto[f.Key] = t.Header[i]
		}
	}
	return plan, nil
}

// mapRow reads row n of the loaded table through the mapping. Fields of the {csv:...} kind
// must be mapped to an existing column.
func (a *App) mapRow(tpl templates.Template, mapping map[string]string, copiesCol string, n int) (batch.Row, []templates.Field, error) {
	t := a.loadedTable()
	if len(t.Header) == 0 {
		return batch.Row{}, nil, errors.New("Load a CSV file first.")
	}
	fields := templates.FormFields(tpl)
	keys := make([]string, len(fields))
	required := map[string]bool{}
	for i, f := range fields {
		keys[i] = f.Key
		required[f.Key] = f.Kind == templates.KindCSV
	}
	row, err := t.Map(n, keys, mapping, required, copiesCol)
	return row, fields, err
}

// BatchRowPreview is one row rendered with the template.
type BatchRowPreview struct {
	PreviewResult
	Values map[string]string `json:"values"`
	Copies int               `json:"copies"`
	Rows   int               `json:"rows"`
}

// PreviewBatchRow renders row n (0-based) of the loaded CSV with the template and mapping.
func (a *App) PreviewBatchRow(template string, mapping map[string]string, copiesCol string, n int) BatchRowPreview {
	out := BatchRowPreview{Rows: len(a.loadedTable().Rows)}
	tpl, err := findTemplate(template)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	row, _, err := a.mapRow(tpl, mapping, copiesCol, n)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	out.Values, out.Copies = row.Fields, min(row.Copies, maxCopies)
	v := templates.Values{Fields: row.Fields, Now: time.Now(), Counter: 1}
	if templates.UsesCounter(tpl) {
		if v.Counter, err = templates.NextCounter(tpl.Name); err != nil {
			out.Error = err.Error()
			return out
		}
	}
	s := a.getSettings()
	bm, err := templates.RenderTemplate(tpl, v, s)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	out.PreviewResult = previewOf(bm, s)
	return out
}

// PrintBatchTable queues one label per row of the loaded CSV. Rows whose mapped cells are
// all empty are skipped. Nothing is queued if any row cannot be drawn: the error names the row.
// It returns the number of queued labels.
func (a *App) PrintBatchTable(template string, mapping map[string]string, copiesCol string) (int, error) {
	tpl, err := findTemplate(template)
	if err != nil {
		return 0, err
	}
	t := a.loadedTable()
	var entries []p1.HistoryEntry
	for n := range t.Rows {
		row, _, err := a.mapRow(tpl, mapping, copiesCol, n)
		if err != nil {
			return 0, err
		}
		if len(row.Fields) > 0 && !anyContent(row.Fields) {
			continue
		}
		copies := max(1, min(row.Copies, maxCopies))
		if tpl.Name == templates.ClassicName {
			entries = append(entries, p1.HistoryEntry{QR: pystr.Strip(row.Fields["qr"]), Caption: pystr.Strip(row.Fields["caption"]), Copies: copies})
			continue
		}
		entries = append(entries, p1.HistoryEntry{QR: summary(tpl, row.Fields), Caption: tpl.Name, Copies: copies,
			Template: tpl.Name, Fields: row.Fields})
	}
	if len(entries) == 0 {
		return 0, errors.New("The CSV has no row with content for this template.")
	}
	s := a.getSettings()
	for i := range entries { // check every row before queueing any
		if _, err := buildJobs([]p1.HistoryEntry{entries[i]}, s, map[string]int{}); err != nil {
			return 0, fmt.Errorf("Row %d: %s", i+1, strings.TrimSpace(err.Error()))
		}
	}
	return len(entries), a.enqueueEntries(entries)
}
