package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"p1labelstudio/internal/batch"
	"p1labelstudio/internal/link"
	"p1labelstudio/internal/p1"
	"p1labelstudio/internal/scan"
)

type fakeUI struct {
	mu     sync.Mutex
	events []any
	done   chan DoneEvent
	csvIn  string
	csvOut string
	btOpen int
}

func newFakeUI() *fakeUI { return &fakeUI{done: make(chan DoneEvent, 4)} }

func (u *fakeUI) Emit(event string, data any) {
	u.mu.Lock()
	u.events = append(u.events, data)
	u.mu.Unlock()
	if d, ok := data.(DoneEvent); ok {
		u.done <- d
	}
}
func (u *fakeUI) OpenCSV() (string, error)       { return u.csvIn, nil }
func (u *fakeUI) SaveCSV(string) (string, error) { return u.csvOut, nil }
func (u *fakeUI) OpenBluetoothSettings() error   { u.btOpen++; return nil }
func (u *fakeUI) wait(t *testing.T) DoneEvent {
	t.Helper()
	select {
	case d := <-u.done:
		return d
	case <-time.After(5 * time.Second):
		t.Fatal("no done event")
		return DoneEvent{}
	}
}

type fakePrinter struct {
	mu     sync.Mutex
	jobs   [][]byte
	err    error
	block  chan struct{} // if set, PrintJobs waits for it
	closed int
}

func (p *fakePrinter) PrintJobs(_ p1.Settings, jobs [][]byte, progress link.Progress) error {
	if p.block != nil {
		<-p.block
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return p.err
	}
	for i, j := range jobs {
		p.jobs = append(p.jobs, j)
		progress(i+1, len(jobs))
	}
	return nil
}
func (p *fakePrinter) Close() { p.mu.Lock(); p.closed++; p.mu.Unlock() }

type fakeScanner struct {
	rows []scan.FoundPrinter
	err  error
}

func (s fakeScanner) Scan(context.Context) ([]scan.FoundPrinter, error) { return s.rows, s.err }

func newTestApp(t *testing.T) (*App, *fakeUI, *fakePrinter) {
	t.Helper()
	old := p1.DataDir
	p1.DataDir = t.TempDir()
	t.Cleanup(func() { p1.DataDir = old })
	ui, pr := newFakeUI(), &fakePrinter{}
	return NewApp(ui, pr, fakeScanner{}), ui, pr
}

func goodForm() SettingsForm {
	return SettingsForm{Connection: "bluetooth", MAC: "aa-bb-cc-dd-ee-ff", Channel: "1", ComPort: " COM7 ",
		LabelWMM: "50", LabelHMM: "60,5", GapMM: "3", Paper: "gap", Density: "20", Speed: "6", CaptionSize: "3"}
}

func TestPreview(t *testing.T) {
	a, _, _ := newTestApp(t)
	if r := a.Preview("   ", "x"); r != (PreviewResult{}) {
		t.Errorf("empty content: %+v", r)
	}
	r := a.Preview("https://example.com", "hello")
	if r.Error != "" || !strings.HasPrefix(r.Image, "data:image/png;base64,") {
		t.Fatalf("%+v", r)
	}
	raw, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(r.Image, "data:image/png;base64,"))
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	s := a.settings
	if img.Bounds().Dx() != s.PrintWDots() || img.Bounds().Dy() != s.PrintHDots() || r.W != s.PrintWDots() || r.H != s.PrintHDots() {
		t.Errorf("png %v result %dx%d, want %dx%d", img.Bounds(), r.W, r.H, s.PrintWDots(), s.PrintHDots())
	}
	if r := a.Preview(strings.Repeat("x", 5000), ""); r.Error == "" || r.Image != "" {
		t.Errorf("too long: %+v", r)
	}
}

func TestPreviewBatch(t *testing.T) {
	a, _, _ := newTestApp(t)
	if got := a.PreviewBatch("\n  ; cap\n"); got.Labels != 0 || got.Preview.Image != "" {
		t.Errorf("empty: %+v", got)
	}
	got := a.PreviewBatch("one ; first ; 3\ntwo\nthree ; ; x")
	if got.Labels != 3 || got.Prints != 5 || got.Preview.Image == "" {
		t.Errorf("%+v", got)
	}
}

func TestLoadCSV(t *testing.T) {
	a, ui, _ := newTestApp(t)
	if text, err := a.LoadCSV(); text != "" || err != nil {
		t.Errorf("cancelled: %q %v", text, err)
	}
	dir := t.TempDir()
	ui.csvIn = filepath.Join(dir, "b.csv")
	os.WriteFile(ui.csvIn, []byte("qr,caption,copies\nA,x,2\nB,,\n"), 0o644)
	text, err := a.LoadCSV()
	if err != nil || text != "A ; x ; 2\nB ;  ; 1" {
		t.Errorf("%q %v", text, err)
	}
	ui.csvIn = filepath.Join(dir, "missing.csv")
	if _, err := a.LoadCSV(); err == nil || !strings.HasPrefix(err.Error(), "Could not read file: ") {
		t.Errorf("missing: %v", err)
	}
	os.WriteFile(ui.csvIn, []byte{0xff, 0xfe, 'a'}, 0o644)
	if _, err := a.LoadCSV(); err == nil || !strings.Contains(err.Error(), "UTF-8") {
		t.Errorf("bad utf8: %v", err)
	}
}

func TestPrintSuccessAndHistory(t *testing.T) {
	a, ui, pr := newTestApp(t)
	err := a.PrintBatch("one ; cap ; 2\ntwo")
	if err != nil {
		t.Fatal(err)
	}
	d := ui.wait(t)
	if !d.OK || d.Count != 2 || len(d.History) != 2 || len(pr.jobs) != 2 {
		t.Fatalf("%+v jobs %d", d, len(pr.jobs))
	}
	if d.History[0].QR != "two" || d.History[1].QR != "one" || d.History[1].Copies != 2 || !d.History[1].OK {
		t.Errorf("history %+v", d.History)
	}
	if got := p1.LoadHistory().Entries; len(got) != 2 {
		t.Errorf("history file has %d entries", len(got))
	}
	if st := a.GetState(); st.Printing {
		t.Error("still printing")
	}
	// reprint the newest entry
	if err := a.Reprint([]int{0, 99, -1}); err != nil {
		t.Fatal(err)
	}
	if d := ui.wait(t); !d.OK || d.Count != 1 || len(d.History) != 3 {
		t.Errorf("reprint %+v", d)
	}
}

func TestPrintFailureIsRecorded(t *testing.T) {
	a, ui, pr := newTestApp(t)
	pr.err = &link.PrinterError{Msg: "Printer not ready: paper out"}
	if err := a.Print([]batch.Item{{QR: "x", Copies: 1}}); err != nil {
		t.Fatal(err)
	}
	d := ui.wait(t)
	if d.OK || d.Error != "Printer not ready: paper out" || d.History[0].OK {
		t.Errorf("%+v", d)
	}
	pr.err = errors.New("boom")
	a.Print([]batch.Item{{QR: "x", Copies: 1}})
	if d := ui.wait(t); d.Error != "Unexpected error: boom" {
		t.Errorf("%+v", d)
	}
}

func TestSecondPrintRejectedWhileRunning(t *testing.T) {
	a, ui, pr := newTestApp(t)
	pr.block = make(chan struct{})
	if err := a.Print([]batch.Item{{QR: "x", Copies: 1}}); err != nil {
		t.Fatal(err)
	}
	if !a.GetState().Printing {
		t.Error("state should say printing")
	}
	if err := a.Print([]batch.Item{{QR: "y", Copies: 1}}); !errors.Is(err, ErrBusy) {
		t.Errorf("got %v", err)
	}
	close(pr.block)
	ui.wait(t)
	if err := a.Print([]batch.Item{{QR: "z", Copies: 1}}); err != nil {
		t.Errorf("after done: %v", err)
	}
	ui.wait(t)
}

func TestPrintValidation(t *testing.T) {
	a, _, _ := newTestApp(t)
	if err := a.Print(nil); err == nil {
		t.Error("empty print accepted")
	}
	if err := a.PrintBatch("  \n ; x"); err == nil || err.Error() != "The batch is empty." {
		t.Errorf("%v", err)
	}
	err := a.Print([]batch.Item{{QR: strings.Repeat("x", 5000), Copies: 1}})
	if err == nil || !strings.HasPrefix(err.Error(), "Could not build label: ") {
		t.Errorf("%v", err)
	}
	if a.GetState().Printing {
		t.Error("build failure left the app busy")
	}
}

func TestSaveSettings(t *testing.T) {
	a, _, pr := newTestApp(t)
	s, err := a.SaveSettings(goodForm())
	if err != nil {
		t.Fatal(err)
	}
	if s.MAC != "AA:BB:CC:DD:EE:FF" || s.ComPort != "COM7" || s.LabelHMM != 60.5 || s.Density != 15 || s.CaptionSize != 10 {
		t.Errorf("%+v", s)
	}
	if pr.closed != 1 {
		t.Errorf("link closed %d times", pr.closed)
	}
	if got := p1.LoadSettings(); got != s {
		t.Errorf("file %+v, want %+v", got, s)
	}
	bad := goodForm()
	bad.Speed = "fast"
	if _, err := a.SaveSettings(bad); !errors.Is(err, ErrBadNumbers) {
		t.Errorf("got %v", err)
	}
	for _, mod := range []func(*SettingsForm){
		func(f *SettingsForm) { f.LabelWMM = "nan" },
		func(f *SettingsForm) { f.LabelHMM = "0" },
		func(f *SettingsForm) { f.LabelHMM = "100000" },
		func(f *SettingsForm) { f.Channel = "" },
	} {
		f := goodForm()
		mod(&f)
		if _, err := a.SaveSettings(f); !errors.Is(err, ErrBadNumbers) {
			t.Errorf("%+v: got %v", f, err)
		}
	}
	f := goodForm()
	f.Connection = "wifi"
	if _, err := a.SaveSettings(f); err == nil {
		t.Error("unknown connection accepted")
	}
	if a.settings != s {
		t.Error("a failed save changed the settings")
	}
}

func TestTestPrintSavesThenPrints(t *testing.T) {
	a, ui, pr := newTestApp(t)
	if _, err := a.TestPrint(goodForm()); err != nil {
		t.Fatal(err)
	}
	d := ui.wait(t)
	if !d.OK || len(pr.jobs) != 1 || d.History[0].QR != "P1 Label Studio test" || d.History[0].Caption != "Test print" {
		t.Errorf("%+v", d)
	}
	bad := goodForm()
	bad.Density = "x"
	if _, err := a.TestPrint(bad); err == nil || len(pr.jobs) != 1 {
		t.Errorf("bad form must not print: %v", err)
	}
}

func TestScanAndSelectPrinter(t *testing.T) {
	a, _, _ := newTestApp(t)
	a.scanner = fakeScanner{rows: []scan.FoundPrinter{
		{Name: "P1_0851", MAC: "11:22:33:44:55:66", Kind: "Classic", ComPort: "COM9", Paired: true},
		{Name: "Other", MAC: "AA:AA:AA:AA:AA:AA", Kind: "BLE", Connected: true},
		{Name: "Nearby", MAC: "BB:BB:BB:BB:BB:BB", Kind: "BLE"},
	}}
	rows, err := a.Scan()
	if err != nil || len(rows) != 3 {
		t.Fatal(rows, err)
	}
	if !rows[0].P1 || rows[0].State != "Paired" || rows[1].P1 || rows[1].State != "Connected" || rows[2].State != "Nearby" {
		t.Errorf("%+v", rows)
	}
	f := goodForm()
	f.Connection = "ble"
	s, err := a.SelectPrinter(f, rows[0]) // Classic device while in BLE mode -> bluetooth
	if err != nil || s.Connection != "bluetooth" || s.MAC != "11:22:33:44:55:66" || s.ComPort != "COM9" {
		t.Errorf("%+v %v", s, err)
	}
	f.Connection = "com"
	if s, _ := a.SelectPrinter(f, rows[0]); s.Connection != "com" {
		t.Errorf("com mode kept: %+v", s)
	}
	if s, _ := a.SelectPrinter(f, rows[1]); s.Connection != "ble" || s.ComPort != "COM7" {
		t.Errorf("BLE pick: %+v", s)
	}
	a.scanner = fakeScanner{err: &link.PrinterError{Msg: "Could not list Bluetooth devices: x"}}
	if _, err := a.Scan(); err == nil {
		t.Error("scan error lost")
	}
}

func TestExportHistory(t *testing.T) {
	a, ui, _ := newTestApp(t)
	if p, err := a.ExportHistory(); p != "" || err != nil {
		t.Errorf("cancelled: %q %v", p, err)
	}
	a.history.Add(p1.HistoryEntry{QR: "a,b", Caption: "c", Copies: 2, When: "2026-01-02 03:04:05", OK: false})
	ui.csvOut = filepath.Join(t.TempDir(), "h.csv")
	if _, err := a.ExportHistory(); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(ui.csvOut)
	want := "\xef\xbb\xbfwhen,qr,caption,copies,ok\r\n2026-01-02 03:04:05,\"a,b\",c,2,False\r\n"
	if string(raw) != want {
		t.Errorf("%q", raw)
	}
}

func TestGetStateNeedsSettings(t *testing.T) {
	a, _, _ := newTestApp(t)
	st := a.GetState()
	if !st.NeedSettings || st.History == nil || st.AppName != "P1 Label Studio" {
		t.Errorf("%+v", st)
	}
	a.settings.MAC = "AA:BB:CC:DD:EE:FF"
	if a.GetState().NeedSettings {
		t.Error("MAC set")
	}
}

func TestDeleteAndClearHistory(t *testing.T) {
	a, ui, pr := newTestApp(t)
	if err := a.PrintBatch("one\ntwo\nthree\nfour"); err != nil {
		t.Fatal(err)
	}
	ui.wait(t) // history, newest first: four three two one
	got, err := a.DeleteHistory([]int{0, 2})
	if err != nil || len(got) != 2 || got[0].QR != "three" || got[1].QR != "one" {
		t.Fatalf("%v %+v", err, got)
	}
	if f := p1.LoadHistory().Entries; len(f) != 2 || f[0].QR != "three" {
		t.Errorf("file %+v", f)
	}
	if got, err := a.DeleteHistory([]int{0, 7}); err == nil || len(got) != 2 {
		t.Errorf("out of range: %v %+v", err, got)
	}
	got, err = a.ClearHistory()
	if err != nil || len(got) != 0 || len(p1.LoadHistory().Entries) != 0 || len(a.GetState().History) != 0 {
		t.Fatalf("clear: %v %+v", err, got)
	}

	// refused while a print runs; the print still records its entry afterwards
	pr.block = make(chan struct{})
	if err := a.Print([]batch.Item{{QR: "x", Copies: 1}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DeleteHistory([]int{0}); !errors.Is(err, ErrBusy) {
		t.Errorf("delete while printing: %v", err)
	}
	if _, err := a.ClearHistory(); !errors.Is(err, ErrBusy) {
		t.Errorf("clear while printing: %v", err)
	}
	close(pr.block)
	if d := ui.wait(t); len(d.History) != 1 || d.History[0].QR != "x" {
		t.Errorf("%+v", d)
	}
}
