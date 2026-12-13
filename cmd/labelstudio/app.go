package main

// App is the glue between the web UI and the core packages (p1, render, batch, scan,
// link). It holds no protocol or rendering logic of its own and does not import Wails,
// so it is tested without a window (see app_test.go). main.go supplies the UI.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/csv"
	"errors"
	"fmt"
	"image/png"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"

	"p1labelstudio/internal/batch"
	"p1labelstudio/internal/calib"
	"p1labelstudio/internal/cloud"
	"p1labelstudio/internal/labeltypes"
	"p1labelstudio/internal/link"
	"p1labelstudio/internal/p1"
	"p1labelstudio/internal/pystr"
	"p1labelstudio/internal/queue"
	"p1labelstudio/internal/scan"
	"p1labelstudio/internal/templates"
)

const appName = "P1 Label Studio"

// UI is what the App needs from the window: events and native dialogs.
type UI interface {
	Emit(event string, data any)
	// OpenCSV asks for a CSV/text file; "" means cancelled.
	OpenCSV() (string, error)
	// SaveCSV asks where to save a CSV; "" means cancelled.
	SaveCSV(defaultName string) (string, error)
	OpenBluetoothSettings() error
}

// Printer is the print side of link.Link.
type Printer interface {
	PrintJobs(s p1.Settings, jobs [][]byte, progress link.Progress) error
	Close()
}

// Scanner is the Bluetooth scan side of scan.Scanner.
type Scanner interface {
	Scan(ctx context.Context) ([]scan.FoundPrinter, error)
}

// Events sent to the UI.
const (
	EventQueue   = "queue:changed"   // queue.Snapshot
	EventHistory = "history:changed" // HistoryEvent
)

// HistoryEvent says that labels were added to the front of the history.
type HistoryEvent struct {
	Added   int               `json:"added"`
	History []p1.HistoryEntry `json:"history"`
}

// App holds the state shared with the UI. Wails binds its exported methods.
type App struct {
	ui      UI
	printer Printer
	scanner Scanner

	queue *queue.Queue

	mu       sync.Mutex
	settings p1.Settings
	history  *p1.History
	table    batch.Table // the CSV loaded in the batch tab
}

// NewApp loads settings and history from the shared data directory.
func NewApp(ui UI, printer Printer, scanner Scanner) *App {
	calib.Install() // printer tone curves for the image tunes
	a := &App{ui: ui, printer: printer, scanner: scanner,
		settings: labeltypes.Reconcile(p1.LoadSettings()), history: p1.LoadHistory()}
	a.queue = queue.New(queue.Options{Printer: &routePrinter{local: printer, cloud: &cloud.Printer{}, current: a.getSettings}, Settings: a.getSettings,
		Emit: func(s queue.Snapshot) { ui.Emit(EventQueue, s) }})
	return a
}

// Shutdown stops the print queue and drops the printer connection (called when the window closes).
func (a *App) Shutdown() {
	a.queue.Close()
	a.printer.Close()
}

// ---- state ------------------------------------------------------------------

type State struct {
	AppName      string            `json:"app_name"`
	Settings     p1.Settings       `json:"settings"`
	History      []p1.HistoryEntry `json:"history"`
	Printing     bool              `json:"printing"` // a label is being printed
	Queue        queue.Snapshot    `json:"queue"`
	NeedSettings bool              `json:"need_settings"` // no printer address yet: open the settings tab
}

func (a *App) historyCopy() []p1.HistoryEntry {
	return append([]p1.HistoryEntry{}, a.history.Entries...)
}

// GetState returns everything the UI needs at startup.
func (a *App) GetState() State {
	q := a.queue.State()
	a.mu.Lock()
	defer a.mu.Unlock()
	return State{AppName: appName, Settings: a.settings, History: a.historyCopy(), Printing: q.Printing, Queue: q,
		NeedSettings: a.settings.MAC == "" && a.settings.Connection == p1.DefaultSettings().Connection}
}

// ---- preview ----------------------------------------------------------------

type PreviewResult struct {
	Image string `json:"image"` // PNG data URL, one pixel per dot
	W     int    `json:"w"`
	H     int    `json:"h"`
	Error string `json:"error"`
	// label outline drawn around the bitmap
	Shape    string  `json:"shape"`
	CornerMM float64 `json:"corner_mm"`
	// cable label layout
	BodyMM    float64 `json:"body_mm"`
	FaceWMM   float64 `json:"face_w_mm"`
	TailMM    float64 `json:"tail_mm"`
	TailWMM   float64 `json:"tail_w_mm"`
	TailFirst bool    `json:"tail_first"`
	TailSide  string  `json:"tail_side"`
}

// Preview renders the exact bitmap that would be printed. Empty content gives an empty result.
func (a *App) Preview(qr, caption string) PreviewResult {
	qr = pystr.Strip(qr)
	if qr == "" {
		return PreviewResult{}
	}
	a.mu.Lock()
	s := a.settings
	a.mu.Unlock()
	bm, err := renderClassic(qr, caption, s)
	if err != nil {
		return PreviewResult{Error: err.Error()}
	}
	return previewOf(bm, s)
}

// previewOf encodes the bitmap as the preview result, with the label outline of s.
func previewOf(bm *p1.Bitmap, s p1.Settings) PreviewResult {
	var buf bytes.Buffer
	if err := png.Encode(&buf, bm.ToImage()); err != nil {
		return PreviewResult{Error: err.Error()}
	}
	return PreviewResult{Image: "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()),
		W: bm.W, H: bm.H, Shape: shapeOf(s), CornerMM: s.CornerRadiusMM, BodyMM: s.BodyMM, FaceWMM: s.FaceWMM,
		TailMM: s.TailMM, TailWMM: s.TailWMM, TailFirst: s.TailFirst, TailSide: s.TailSide}
}

// ---- batch ------------------------------------------------------------------

type BatchInfo struct {
	Labels  int           `json:"labels"`
	Prints  int           `json:"prints"`
	Preview PreviewResult `json:"preview"` // first label
}

// PreviewBatch parses the batch text ("content ; caption ; copies" per line).
func (a *App) PreviewBatch(text string) BatchInfo {
	items := batch.ParseText(text)
	if len(items) == 0 {
		return BatchInfo{}
	}
	return BatchInfo{Labels: len(items), Prints: totalCopies(items), Preview: a.Preview(items[0].QR, items[0].Caption)}
}

func totalCopies(items []batch.Item) int {
	n := 0
	for _, it := range items {
		n += it.Copies
	}
	return n
}

// LoadCSV asks for a file and returns its rows as batch text. "" means cancelled.
func (a *App) LoadCSV() (string, error) {
	path, err := a.ui.OpenCSV()
	if err != nil {
		return "", err
	}
	if path == "" {
		return "", nil
	}
	items, err := batch.ReadCSV(path)
	if err != nil {
		if errors.Is(err, os.ErrInvalid) {
			err = errors.New("the file is not valid UTF-8 text")
		}
		return "", fmt.Errorf("Could not read file: %w", err)
	}
	lines := make([]string, len(items))
	for i, it := range items {
		lines[i] = fmt.Sprintf("%s ; %s ; %d", it.QR, it.Caption, it.Copies)
	}
	return strings.Join(lines, "\n"), nil
}

// PrintBatch prints every line of the batch text.
func (a *App) PrintBatch(text string) error {
	items := batch.ParseText(text)
	if len(items) == 0 {
		return errors.New("The batch is empty.")
	}
	return a.Print(items)
}

// ---- printing ---------------------------------------------------------------

// ErrBusy is returned when a change is refused because a label is being printed.
var ErrBusy = errors.New("A print is running.")

// Print adds the items (classic QR + caption labels) to the print queue. It returns as
// soon as they are queued; the queue prints them and tells the UI (EventQueue).
func (a *App) Print(items []batch.Item) error {
	if len(items) == 0 {
		return errors.New("Enter the QR content first.")
	}
	entries := make([]p1.HistoryEntry, len(items))
	for i, it := range items {
		entries[i] = p1.HistoryEntry{QR: pystr.Strip(it.QR), Caption: it.Caption, Copies: max(1, it.Copies)}
	}
	return a.printEntries(entries)
}

// printEntries queues the labels the history entries describe: a classic label when the
// entry has no template, otherwise the template filled with the entry's fields. Every entry
// is rendered once now, so that a label that cannot be drawn is refused at once.
func (a *App) printEntries(entries []p1.HistoryEntry) error {
	if s := a.getSettings(); s.Connection == "cloud" { // the server renders: it refuses a label that does not fit
		if _, err := buildCloudRequests(entries, s); err != nil {
			return fmt.Errorf("Could not build label: %w", err)
		}
		return a.enqueueEntries(entries)
	}
	if _, err := buildJobs(append([]p1.HistoryEntry(nil), entries...), a.getSettings(), map[string]int{}); err != nil {
		return fmt.Errorf("Could not build label: %w", err)
	}
	return a.enqueueEntries(entries)
}

// enqueueEntries adds the labels to the queue without rendering them first.
func (a *App) enqueueEntries(entries []p1.HistoryEntry) error {
	specs := make([]queue.Spec, len(entries))
	for i, e := range entries {
		specs[i] = a.labelSpec(e)
	}
	_, err := a.queue.Add(specs...)
	return err
}

// queueLabel is the text the queue shows for a label.
func queueLabel(e p1.HistoryEntry) string {
	text := e.QR
	switch {
	case strings.HasPrefix(e.Template, templates.DrawingPrefix):
		text = "Drawing " + strings.TrimSuffix(strings.TrimPrefix(e.Template, templates.DrawingPrefix), ".png")
	case e.Template != "":
		text = e.Template + ": " + e.QR
	case e.Caption != "":
		text += " | " + e.Caption
	}
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > 80 {
		text = string(r[:80]) + "..."
	}
	return text + heatNote(e)
}

// heatNote tells which own density and speed a label is printed with ("" if none).
func heatNote(e p1.HistoryEntry) string {
	var d, sp *int
	if strings.HasPrefix(e.Template, templates.DrawingPrefix) {
		if v, err := strconv.Atoi(e.Fields["density"]); err == nil {
			d = &v
		}
		if v, err := strconv.Atoi(e.Fields["speed"]); err == nil {
			sp = &v
		}
	} else if e.Template != "" {
		if t, err := findTemplate(e.Template); err == nil {
			d, sp = t.Density, t.Speed
		}
	}
	var parts []string
	if d != nil {
		parts = append(parts, fmt.Sprintf("density %d", *d))
	}
	if sp != nil {
		parts = append(parts, fmt.Sprintf("speed %d", *sp))
	}
	if len(parts) == 0 {
		return ""
	}
	return " [" + strings.Join(parts, ", ") + "]"
}

// labelSpec makes the queue item of one label. The jobs are built when the label gets its
// turn (with the settings and the counter value of that moment); a counter is saved after
// each label that was printed; the history records the label when it is finished.
func (a *App) labelSpec(e p1.HistoryEntry) queue.Spec {
	e.Copies = max(1, e.Copies)
	used := map[string]int{}
	entry := e
	counted := false
	return queue.Spec{
		Label:  queueLabel(e),
		Copies: e.Copies,
		Prepare: func(s p1.Settings) ([][]byte, error) {
			list := []p1.HistoryEntry{e}
			if s.Connection == "cloud" {
				return buildCloudRequests(list, s)
			}
			jobs, err := buildJobs(list, s, used)
			entry, counted = list[0], len(used) > 0
			return jobs, err
		},
		OnJob: func(done, _ int) {
			if counted { // one job per copy: the numbers up to this copy are used
				for name := range used {
					_ = templates.CommitCounter(name, entry.Counter+done-1) // a disk error must not stop the print
				}
			}
		},
		Finish: func(r queue.Result) {
			if !r.OK && !r.Attempted {
				return // never printed: nothing to record
			}
			h := entry
			h.OK = r.OK
			if !r.OK && counted && r.Printed > 0 {
				h.Copies = r.Printed
			}
			a.record(h)
		},
	}
}

// record adds a finished label to the history and tells the UI.
func (a *App) record(it p1.HistoryEntry) {
	e := p1.NewHistoryEntry(it.QR, it.Caption, it.Copies)
	e.Template, e.Fields, e.Counter = it.Template, it.Fields, it.Counter
	e.OK = it.OK
	a.mu.Lock()
	_ = a.history.Add(e) // a disk error must not hide the print result
	hist := a.historyCopy()
	a.mu.Unlock()
	a.ui.Emit(EventHistory, HistoryEvent{Added: 1, History: hist})
}

// enqueueJob queues a label that is not recorded in the history (the calibration label).
func (a *App) enqueueJob(label string, build func(p1.Settings) ([][]byte, error)) error {
	_, err := a.queue.Add(queue.Spec{Label: label, Copies: 1, Prepare: build})
	return err
}

// Reprint prints the history entries at the given indexes again.
func (a *App) Reprint(indexes []int) error {
	a.mu.Lock()
	var entries []p1.HistoryEntry
	for _, i := range indexes {
		if i >= 0 && i < len(a.history.Entries) {
			e := a.history.Entries[i]
			e.Copies = max(1, e.Copies)
			entries = append(entries, e)
		}
	}
	a.mu.Unlock()
	if len(entries) == 0 {
		return nil
	}
	return a.printEntries(entries)
}

// DeleteHistory removes the history entries at the given indexes and returns the updated
// history. Indexes refer to the list the UI last received. It is refused while a print
// runs, because the print adds entries at the front and would shift the indexes.
func (a *App) DeleteHistory(indexes []int) ([]p1.HistoryEntry, error) {
	busy := a.queue.State().Printing
	a.mu.Lock()
	defer a.mu.Unlock()
	if busy {
		return a.historyCopy(), ErrBusy
	}
	if err := a.history.Remove(indexes); err != nil {
		return a.historyCopy(), fmt.Errorf("Could not delete history entries: %w", err)
	}
	return a.historyCopy(), nil
}

// ClearHistory removes every history entry and returns the (empty) history.
func (a *App) ClearHistory() ([]p1.HistoryEntry, error) {
	busy := a.queue.State().Printing
	a.mu.Lock()
	defer a.mu.Unlock()
	if busy {
		return a.historyCopy(), ErrBusy
	}
	if err := a.history.Clear(); err != nil {
		return a.historyCopy(), fmt.Errorf("Could not clear history: %w", err)
	}
	return a.historyCopy(), nil
}

// ExportHistory writes the history as CSV (UTF-8 with BOM, like Python). It returns the
// file path, or "" if cancelled.
func (a *App) ExportHistory() (string, error) {
	path, err := a.ui.SaveCSV("history.csv")
	if err != nil || path == "" {
		return "", err
	}
	a.mu.Lock()
	entries := a.historyCopy()
	a.mu.Unlock()
	var buf bytes.Buffer
	buf.WriteString("\xef\xbb\xbf")
	w := csv.NewWriter(&buf)
	w.UseCRLF = true
	_ = w.Write([]string{"when", "qr", "caption", "copies", "ok"})
	for _, e := range entries {
		ok := "False"
		if e.OK {
			ok = "True"
		}
		_ = w.Write([]string{e.When, e.QR, e.Caption, strconv.Itoa(e.Copies), ok})
	}
	w.Flush()
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// ---- settings ---------------------------------------------------------------

// SettingsForm is the settings as typed in the form: numbers are still text.
type SettingsForm struct {
	Connection  string `json:"connection"`
	MAC         string `json:"mac"`
	Channel     string `json:"channel"`
	ComPort     string `json:"com_port"`
	LabelWMM    string `json:"label_w_mm"`
	LabelHMM    string `json:"label_h_mm"`
	GapMM       string `json:"gap_mm"`
	Paper       string `json:"paper"`
	Density     string `json:"density"`
	Speed       string `json:"speed"`
	CaptionSize string `json:"caption_size"`

	// Cloud printer: only used (and checked) with the "cloud" connection.
	CloudURL     string `json:"cloud_url"`
	CloudToken   string `json:"cloud_token"`
	CloudPrinter string `json:"cloud_printer"`

	// Label type fields: empty keeps the current value.
	Orientation    string `json:"orientation"`
	XOffsetMM      string `json:"x_offset_mm"`
	BodyMM         string `json:"body_mm"`
	FaceWMM        string `json:"face_w_mm"`
	TailMM         string `json:"tail_mm"`
	TailWMM        string `json:"tail_w_mm"`
	TailFirst      *bool  `json:"tail_first"`
	TailSide       string `json:"tail_side"`
	CornerRadiusMM string `json:"corner_radius_mm"`
	FoldLine       *bool  `json:"fold_line"`
}

// ErrBadNumbers is shown when a number in the settings form does not parse.
var ErrBadNumbers = errors.New("Please check the numbers in the settings.")

func parseFloat(s string) (float64, error) {
	v, err := strconv.ParseFloat(strings.ReplaceAll(pystr.Strip(s), ",", "."), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, ErrBadNumbers
	}
	return v, nil
}

func parseInt(s string) (int, error) {
	v, err := strconv.Atoi(pystr.Strip(s))
	if err != nil {
		return 0, ErrBadNumbers
	}
	return v, nil
}

// maxLabelMM bounds the label size so a typo cannot ask for a gigantic bitmap.
const maxLabelMM = 1000

// optFloat parses a form number; an empty text keeps def.
func optFloat(text string, def float64) (float64, error) {
	if pystr.Strip(text) == "" {
		return def, nil
	}
	return parseFloat(text)
}

// maxXOffsetMM bounds the horizontal calibration.
const maxXOffsetMM = 10

// normalizeAddress upper-cases a Bluetooth address and turns "-" into ":" for a MAC. A
// macOS CoreBluetooth device UUID (36 characters, dashes at 8/13/18/23) keeps its dashes.
func normalizeAddress(a string) string {
	a = strings.ToUpper(a)
	if len(a) == 36 && a[8] == '-' && a[13] == '-' && a[18] == '-' && a[23] == '-' {
		return a
	}
	return strings.ReplaceAll(a, "-", ":")
}

// Parse validates the form on top of the current settings base (the fields the form does
// not carry are kept) and returns the new settings. Nothing is changed on error.
//
// Editing the size of a fixed label type (a rectangle, round label...) turns it into a
// custom rectangle; editable types (cable flags, continuous paper, custom) keep their type.
func (f SettingsForm) Parse(base p1.Settings) (p1.Settings, error) {
	s := base
	s.Connection, s.Paper = f.Connection, f.Paper
	s.ComPort = pystr.Strip(f.ComPort)
	s.MAC = normalizeAddress(pystr.Strip(f.MAC))
	switch s.Connection {
	case "bluetooth", "ble", "com", "cloud":
	default:
		return s, fmt.Errorf("Unknown connection type %q.", s.Connection)
	}
	switch s.Paper {
	case "gap", "continuous", "black_mark":
	default:
		return s, fmt.Errorf("Unknown paper type %q.", s.Paper)
	}
	s.CloudURL, s.CloudToken, s.CloudPrinter = pystr.Strip(f.CloudURL), pystr.Strip(f.CloudToken), pystr.Strip(f.CloudPrinter)
	if s.Connection == "cloud" {
		u, err := cloud.ValidateURL(s.CloudURL)
		if err != nil {
			return s, err
		}
		s.CloudURL = u
		if s.CloudToken == "" {
			return s, errors.New("Enter the client token of the cloud server.")
		}
		if err := cloud.ValidatePrinter(s.CloudPrinter); err != nil {
			return s, err
		}
	}
	var err error
	if s.Channel, err = parseInt(f.Channel); err != nil {
		return s, err
	}
	if s.LabelWMM, err = parseFloat(f.LabelWMM); err != nil {
		return s, err
	}
	if s.LabelHMM, err = parseFloat(f.LabelHMM); err != nil {
		return s, err
	}
	if s.GapMM, err = parseFloat(f.GapMM); err != nil {
		return s, err
	}
	if s.LabelWMM <= 0 || s.LabelHMM <= 0 || s.LabelWMM > maxLabelMM || s.LabelHMM > maxLabelMM ||
		s.GapMM < 0 || s.GapMM > maxLabelMM {
		return s, ErrBadNumbers
	}
	d, err := parseInt(f.Density)
	if err != nil {
		return s, err
	}
	s.Density = max(0, min(15, d))
	if s.Speed, err = parseInt(f.Speed); err != nil {
		return s, err
	}
	c, err := parseInt(f.CaptionSize)
	if err != nil {
		return s, err
	}
	s.CaptionSize = max(10, c)

	// label type fields
	if s.XOffsetMM, err = optFloat(f.XOffsetMM, base.XOffsetMM); err != nil {
		return s, err
	}
	if s.XOffsetMM < -maxXOffsetMM || s.XOffsetMM > maxXOffsetMM {
		return s, fmt.Errorf("The x offset must be between -%d and %d mm.", maxXOffsetMM, maxXOffsetMM)
	}
	if s.BodyMM, err = optFloat(f.BodyMM, base.BodyMM); err != nil {
		return s, err
	}
	if s.FaceWMM, err = optFloat(f.FaceWMM, base.FaceWMM); err != nil {
		return s, err
	}
	if s.TailMM, err = optFloat(f.TailMM, base.TailMM); err != nil {
		return s, err
	}
	if s.TailWMM, err = optFloat(f.TailWMM, base.TailWMM); err != nil {
		return s, err
	}
	if f.TailFirst != nil {
		s.TailFirst = *f.TailFirst
	}
	if f.TailSide != "" {
		if f.TailSide != "left" && f.TailSide != "right" {
			return s, fmt.Errorf("The tail side must be left or right, not %q.", f.TailSide)
		}
		s.TailSide = f.TailSide
	}
	if s.CornerRadiusMM, err = optFloat(f.CornerRadiusMM, base.CornerRadiusMM); err != nil {
		return s, err
	}
	if f.FoldLine != nil {
		s.FoldLine = *f.FoldLine
	}
	if f.Orientation != "" {
		if !labeltypes.ValidOrientation(f.Orientation) {
			return s, fmt.Errorf("Unknown orientation %q.", f.Orientation)
		}
		s.Orientation = f.Orientation
	}

	t := labeltypes.OfSettings(s)
	baseT := labeltypes.OfSettings(base)
	sizeEdited := s.LabelWMM != base.LabelWMM || s.LabelHMM != base.LabelHMM || s.GapMM != base.GapMM ||
		s.Paper != base.Paper
	if sizeEdited && !baseT.Editable {
		t.ID, t.Shape, t.CornerRadiusMM = labeltypes.Custom, labeltypes.ShapeRect, 0
		t.BodyMM, t.FaceWMM, t.TailMM, t.TailWMM = 0, 0, 0, 0
	}
	labeltypes.Normalize(&t)
	if err := labeltypes.Validate(t); err != nil {
		return s, err
	}
	return labeltypes.Apply(t, "", s), nil
}

// SaveSettings validates, applies and saves the settings, and returns the cleaned values.
func (a *App) SaveSettings(f SettingsForm) (p1.Settings, error) {
	a.mu.Lock()
	base := a.settings
	a.mu.Unlock()
	s, err := f.Parse(base)
	if err != nil {
		return s, err
	}
	a.mu.Lock()
	a.settings = s
	a.mu.Unlock()
	printing := a.queue.State().Printing
	if err := s.Save(); err != nil {
		return s, fmt.Errorf("Could not save settings: %w", err)
	}
	if !printing { // a running print keeps its connection; the next one reconnects if the key changed
		a.printer.Close()
	}
	return s, nil
}

// TestPrint saves the settings and prints the test label.
func (a *App) TestPrint(f SettingsForm) (p1.Settings, error) {
	s, err := a.SaveSettings(f)
	if err != nil {
		return s, err
	}
	return s, a.Print([]batch.Item{{QR: "P1 Label Studio test", Caption: "Test print", Copies: 1}})
}

// ---- Bluetooth scanner ------------------------------------------------------

// ScanRow is a scan result with the display state computed.
type ScanRow struct {
	scan.FoundPrinter
	P1    bool   `json:"looks_like_p1"`
	State string `json:"state"` // Connected, Paired or Nearby
}

// Scan lists Bluetooth devices (takes about 10 s; the UI keeps running meanwhile).
func (a *App) Scan() ([]ScanRow, error) {
	found, err := a.scanner.Scan(context.Background())
	if err != nil {
		return nil, err
	}
	rows := make([]ScanRow, len(found))
	for i, p := range found {
		state := "Nearby"
		if p.Connected {
			state = "Connected"
		} else if p.Paired {
			state = "Paired"
		}
		rows[i] = ScanRow{FoundPrinter: p, P1: p.LooksLikeP1(), State: state}
	}
	return rows, nil
}

// SelectPrinter puts the chosen device into the form values and saves the settings.
func (a *App) SelectPrinter(f SettingsForm, p ScanRow) (p1.Settings, error) {
	if p.Kind == "COM" { // serial port row: nothing Bluetooth to set
		f.Connection, f.ComPort = "com", p.ComPort
		return a.SaveSettings(f)
	}
	if p.Kind == "BLE" {
		f.Connection = "ble"
	} else if f.Connection == "ble" {
		f.Connection = "bluetooth"
	}
	f.MAC = p.MAC
	if p.ComPort != "" {
		f.ComPort = p.ComPort
	}
	return a.SaveSettings(f)
}

// OpenBluetoothSettings opens the system Bluetooth settings (to pair a device).
func (a *App) OpenBluetoothSettings() error { return a.ui.OpenBluetoothSettings() }
