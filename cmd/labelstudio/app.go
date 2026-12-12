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
	"p1labelstudio/internal/link"
	"p1labelstudio/internal/p1"
	"p1labelstudio/internal/pystr"
	"p1labelstudio/internal/render"
	"p1labelstudio/internal/scan"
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
	EventProgress = "print:progress" // ProgressEvent
	EventDone     = "print:done"     // DoneEvent
)

type ProgressEvent struct {
	Done  int `json:"done"`
	Total int `json:"total"`
}

type DoneEvent struct {
	OK      bool              `json:"ok"`
	Error   string            `json:"error"`
	Count   int               `json:"count"` // number of labels (history entries) in the run
	History []p1.HistoryEntry `json:"history"`
}

// App holds the state shared with the UI. Wails binds its exported methods.
type App struct {
	ui      UI
	printer Printer
	scanner Scanner

	mu       sync.Mutex
	settings p1.Settings
	history  *p1.History
	printing bool
}

// NewApp loads settings and history from the shared data directory.
func NewApp(ui UI, printer Printer, scanner Scanner) *App {
	return &App{ui: ui, printer: printer, scanner: scanner,
		settings: p1.LoadSettings(), history: p1.LoadHistory()}
}

// Shutdown drops the printer connection (called when the window closes).
func (a *App) Shutdown() { a.printer.Close() }

// ---- state ------------------------------------------------------------------

type State struct {
	AppName      string            `json:"app_name"`
	Settings     p1.Settings       `json:"settings"`
	History      []p1.HistoryEntry `json:"history"`
	Printing     bool              `json:"printing"`
	NeedSettings bool              `json:"need_settings"` // no printer address yet: open the settings tab
}

func (a *App) historyCopy() []p1.HistoryEntry {
	return append([]p1.HistoryEntry{}, a.history.Entries...)
}

// GetState returns everything the UI needs at startup.
func (a *App) GetState() State {
	a.mu.Lock()
	defer a.mu.Unlock()
	return State{AppName: appName, Settings: a.settings, History: a.historyCopy(), Printing: a.printing,
		NeedSettings: a.settings.MAC == "" && a.settings.Connection == "bluetooth"}
}

// ---- preview ----------------------------------------------------------------

type PreviewResult struct {
	Image string `json:"image"` // PNG data URL, one pixel per dot
	W     int    `json:"w"`
	H     int    `json:"h"`
	Error string `json:"error"`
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
	bm, err := render.RenderLabel(qr, caption, s, nil)
	if err != nil {
		return PreviewResult{Error: err.Error()}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, bm.ToImage()); err != nil {
		return PreviewResult{Error: err.Error()}
	}
	return PreviewResult{Image: "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()),
		W: bm.W, H: bm.H}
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

// ErrBusy is returned when a print is already running.
var ErrBusy = errors.New("A print is already running.")

// Print renders and prints the items in the background. It returns as soon as the print
// has started; progress and the result arrive as EventProgress and EventDone.
func (a *App) Print(items []batch.Item) error {
	if len(items) == 0 {
		return errors.New("Enter the QR content first.")
	}
	a.mu.Lock()
	if a.printing {
		a.mu.Unlock()
		return ErrBusy
	}
	a.printing = true
	s := a.settings
	a.mu.Unlock()

	jobs, err := buildJobs(items, s)
	if err != nil {
		a.setPrinting(false)
		return fmt.Errorf("Could not build label: %w", err)
	}
	go a.run(items, jobs, s)
	return nil
}

func buildJobs(items []batch.Item, s p1.Settings) ([][]byte, error) {
	jobs := make([][]byte, len(items))
	for i, it := range items {
		bm, err := render.RenderLabel(pystr.Strip(it.QR), it.Caption, s, nil)
		if err != nil {
			return nil, err
		}
		jobs[i] = p1.BuildJob(bm, s, max(1, it.Copies))
	}
	return jobs, nil
}

func (a *App) setPrinting(b bool) {
	a.mu.Lock()
	a.printing = b
	a.mu.Unlock()
}

func (a *App) run(items []batch.Item, jobs [][]byte, s p1.Settings) {
	var err error
	func() {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("Unexpected error: %v", r)
			}
		}()
		err = a.printer.PrintJobs(s, jobs, func(done, total int) {
			a.ui.Emit(EventProgress, ProgressEvent{Done: done, Total: total})
		})
	}()
	msg := ""
	if err != nil {
		var pe *link.PrinterError
		if errors.As(err, &pe) || strings.HasPrefix(err.Error(), "Unexpected error") {
			msg = err.Error()
		} else {
			msg = "Unexpected error: " + err.Error()
		}
	}
	a.mu.Lock()
	for _, it := range items {
		e := p1.NewHistoryEntry(pystr.Strip(it.QR), it.Caption, max(1, it.Copies))
		e.OK = err == nil
		_ = a.history.Add(e) // a disk error must not hide the print result
	}
	hist := a.historyCopy()
	a.printing = false // before the event, so the UI can start the next print at once
	a.mu.Unlock()
	a.ui.Emit(EventDone, DoneEvent{OK: err == nil, Error: msg, Count: len(items), History: hist})
}

// Reprint prints the history entries at the given indexes again.
func (a *App) Reprint(indexes []int) error {
	a.mu.Lock()
	var items []batch.Item
	for _, i := range indexes {
		if i >= 0 && i < len(a.history.Entries) {
			e := a.history.Entries[i]
			items = append(items, batch.Item{QR: e.QR, Caption: e.Caption, Copies: e.Copies})
		}
	}
	a.mu.Unlock()
	if len(items) == 0 {
		return nil
	}
	return a.Print(items)
}

// DeleteHistory removes the history entries at the given indexes and returns the updated
// history. Indexes refer to the list the UI last received. It is refused while a print
// runs, because the print adds entries at the front and would shift the indexes.
func (a *App) DeleteHistory(indexes []int) ([]p1.HistoryEntry, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.printing {
		return a.historyCopy(), ErrBusy
	}
	if err := a.history.Remove(indexes); err != nil {
		return a.historyCopy(), fmt.Errorf("Could not delete history entries: %w", err)
	}
	return a.historyCopy(), nil
}

// ClearHistory removes every history entry and returns the (empty) history.
func (a *App) ClearHistory() ([]p1.HistoryEntry, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.printing {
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

// Parse validates the form and returns the settings (nothing is changed on error).
func (f SettingsForm) Parse() (p1.Settings, error) {
	s := p1.Settings{Connection: f.Connection, Paper: f.Paper, ComPort: pystr.Strip(f.ComPort),
		MAC: strings.ReplaceAll(strings.ToUpper(pystr.Strip(f.MAC)), "-", ":")}
	switch s.Connection {
	case "bluetooth", "ble", "com":
	default:
		return s, fmt.Errorf("Unknown connection type %q.", s.Connection)
	}
	switch s.Paper {
	case "gap", "continuous", "black_mark":
	default:
		return s, fmt.Errorf("Unknown paper type %q.", s.Paper)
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
	return s, nil
}

// SaveSettings validates, applies and saves the settings, and returns the cleaned values.
func (a *App) SaveSettings(f SettingsForm) (p1.Settings, error) {
	s, err := f.Parse()
	if err != nil {
		return s, err
	}
	a.mu.Lock()
	a.settings = s
	printing := a.printing
	a.mu.Unlock()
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

// OpenBluetoothSettings opens the Windows Bluetooth settings page (to pair a device).
func (a *App) OpenBluetoothSettings() error { return a.ui.OpenBluetoothSettings() }
