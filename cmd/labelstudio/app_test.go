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
	app    *App
	seen   int // history entries seen by wait
	csvIn  string
	csvOut string
	btOpen int
}

func newFakeUI() *fakeUI { return &fakeUI{} }

func (u *fakeUI) Emit(event string, data any) {
	u.mu.Lock()
	u.events = append(u.events, data)
	u.mu.Unlock()
}
func (u *fakeUI) OpenCSV() (string, error)       { return u.csvIn, nil }
func (u *fakeUI) SaveCSV(string) (string, error) { return u.csvOut, nil }
func (u *fakeUI) OpenBluetoothSettings() error   { u.btOpen++; return nil }

// done is what the tests look at after the print queue has settled.
type done struct {
	OK      bool // the queue is not paused
	Error   string
	Count   int // history entries added since the last wait
	History []p1.HistoryEntry
}

// wait blocks until the print queue is idle (everything printed, or paused on an error).
func (u *fakeUI) wait(t *testing.T) done {
	t.Helper()
	if !u.app.queue.WaitIdle(5 * time.Second) {
		t.Fatalf("print queue not idle: %+v", u.app.queue.State())
	}
	st := u.app.queue.State()
	u.app.mu.Lock()
	hist := u.app.historyCopy()
	u.app.mu.Unlock()
	d := done{OK: !st.Paused, Error: st.PauseReason, History: hist, Count: len(hist) - u.seen}
	u.seen = len(hist)
	return d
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

// printed is the number of jobs the printer received.
func (p *fakePrinter) printed() int { p.mu.Lock(); defer p.mu.Unlock(); return len(p.jobs) }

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
	a := NewApp(ui, pr, fakeScanner{})
	ui.app = a
	t.Cleanup(a.queue.Close)
	return a, ui, pr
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

func TestPrintFailurePausesQueueAndResumes(t *testing.T) {
	a, ui, pr := newTestApp(t)
	pr.err = &link.PrinterError{Msg: "Printer not ready: paper out"}
	if err := a.Print([]batch.Item{{QR: "x", Copies: 1}}); err != nil {
		t.Fatal(err)
	}
	d := ui.wait(t)
	if d.OK || d.Error != "Printer not ready: paper out" || len(d.History) != 0 {
		t.Fatalf("%+v", d)
	}
	st := a.GetState().Queue
	if !st.Paused || st.Items[0].Status != "failed" || st.Pending != 1 {
		t.Fatalf("queue %+v", st)
	}
	pr.mu.Lock()
	pr.err = nil
	pr.mu.Unlock()
	a.QueueResume()
	d = ui.wait(t)
	if !d.OK || len(d.History) != 1 || !d.History[0].OK || pr.printed() != 1 {
		t.Fatalf("after resume %+v jobs %d", d, pr.printed())
	}

	// a label that is given up after a failed attempt is recorded as failed
	pr.mu.Lock()
	pr.err = errors.New("boom")
	pr.mu.Unlock()
	a.Print([]batch.Item{{QR: "y", Copies: 1}})
	if d := ui.wait(t); d.Error != "Unexpected error: boom" || len(d.History) != 1 {
		t.Fatalf("%+v", d)
	}
	st = a.QueueState()
	if err := a.QueueCancel(st.Items[len(st.Items)-1].ID); err != nil {
		t.Fatal(err)
	}
	d = ui.wait(t)
	if !d.OK || len(d.History) != 2 || d.History[0].OK || d.History[0].QR != "y" {
		t.Errorf("%+v", d)
	}
}

// waitPrinting waits until a label is being written to the printer.
func waitPrinting(t *testing.T, a *App) {
	t.Helper()
	for i := 0; i < 500; i++ {
		if a.GetState().Printing {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("nothing is printing")
}

func TestPrintsAreQueuedWhileOneRuns(t *testing.T) {
	a, ui, pr := newTestApp(t)
	pr.block = make(chan struct{})
	if err := a.Print([]batch.Item{{QR: "x", Copies: 1}}); err != nil {
		t.Fatal(err)
	}
	waitPrinting(t, a)
	for _, q := range []string{"y", "z"} {
		if err := a.Print([]batch.Item{{QR: q, Copies: 1}}); err != nil {
			t.Fatalf("second print refused: %v", err)
		}
	}
	if st := a.GetState().Queue; st.Pending != 3 || st.Items[0].Status != "printing" || st.Items[1].Status != "pending" {
		t.Errorf("queue %+v", st)
	}
	close(pr.block)
	d := ui.wait(t)
	if len(d.History) != 3 || d.History[0].QR != "z" || d.History[2].QR != "x" || pr.printed() != 3 {
		t.Errorf("%+v", d)
	}
	a.QueueClearDone()
	if len(a.QueueState().Items) != 0 {
		t.Error("done items kept")
	}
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
	waitPrinting(t, a)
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

func decodePNGURL(t *testing.T, url string) (w, h int) {
	t.Helper()
	if !strings.HasPrefix(url, "data:image/png;base64,") {
		t.Fatalf("not a PNG data URL: %.40s", url)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(url, "data:image/png;base64,"))
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	return img.Bounds().Dx(), img.Bounds().Dy()
}

func TestListLabelTypes(t *testing.T) {
	a, _, _ := newTestApp(t)
	l, err := a.ListLabelTypes()
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Types) < 20 || len(l.Categories) != 7 || l.Current != "rect-50x60" || l.Orientation != "portrait" || l.TailSide != "left" {
		t.Errorf("%d types, %v, %s %s", len(l.Types), l.Categories, l.Current, l.Orientation)
	}
}

func TestSelectLabelType(t *testing.T) {
	a, _, pr := newTestApp(t)
	a.SaveSettings(goodForm())
	closed := pr.closed
	s, err := a.SelectLabelType("round-30", "landscape")
	if err != nil {
		t.Fatal(err)
	}
	if s.Shape != "round" || s.LabelWMM != 30 || s.LabelHMM != 30 || s.Orientation != "landscape" || s.LabelType != "round-30" || s.MAC != "AA:BB:CC:DD:EE:FF" {
		t.Errorf("%+v", s)
	}
	if got := p1.LoadSettings(); got != s || pr.closed != closed {
		t.Errorf("saved %+v, link closed %d times", got, pr.closed-closed)
	}
	if s, _ := a.SelectLabelType("rect-40x30", ""); s.Orientation != "landscape" || s.Shape != "rect" || s.LabelWMM != 40 {
		t.Errorf("empty orientation must keep landscape: %+v", s)
	}
	if _, err := a.SelectLabelType("nope", ""); err == nil {
		t.Error("unknown type accepted")
	}
	if _, err := a.SelectLabelType("rect-40x30", "diagonal"); err == nil {
		t.Error("unknown orientation accepted")
	}
	if s, err := a.SetOrientation("portrait"); err != nil || s.Orientation != "portrait" || a.GetState().Settings.Orientation != "portrait" {
		t.Errorf("%+v %v", s, err)
	}
	if _, err := a.SetOrientation("x"); err == nil {
		t.Error("bad orientation accepted")
	}
	s, err = a.SelectLabelType("cable-25x38+40", "")
	if err != nil || s.LabelWMM != 25 || s.LabelHMM != 78 || s.BodyMM != 38 || s.FaceWMM != 12.5 || s.TailMM != 40 || s.Shape != "cable_flag" {
		t.Errorf("%+v %v", s, err)
	}
	if s, err := a.SetCableLayout(true, "right"); err != nil || !s.TailFirst || s.TailSide != "right" {
		t.Errorf("%+v %v", s, err)
	}
	if _, err := a.SetCableLayout(false, "up"); err == nil {
		t.Error("bad tail side accepted")
	}
	// a cable label prints at its full length: 200 x 624 dots
	if r := a.Preview("https://a.ch", "x"); r.W != 200 || r.H != 624 || r.Shape != "cable_flag" || !r.TailFirst || r.TailSide != "right" || r.BodyMM != 38 {
		t.Errorf("%+v", r)
	}
}

func TestSaveCustomLabel(t *testing.T) {
	a, _, _ := newTestApp(t)
	s, err := a.SaveCustomLabel(CustomLabelForm{Shape: "rounded", WidthMM: "45,5", HeightMM: "32", GapMM: "2", CornerRadiusMM: "4", Paper: "gap", Orientation: "landscape"})
	if err != nil {
		t.Fatal(err)
	}
	if s.LabelType != "custom" || s.Shape != "rounded" || s.LabelWMM != 45.5 || s.CornerRadiusMM != 4 || s.GapMM != 2 || s.Orientation != "landscape" {
		t.Errorf("%+v", s)
	}
	l, _ := a.ListLabelTypes()
	for _, ty := range l.Types {
		if ty.ID == "custom" && (ty.WidthMM != 45.5 || ty.Shape != "rounded") {
			t.Errorf("custom entry not the saved one: %+v", ty)
		}
	}
	if s, _ := a.SelectLabelType("custom", ""); s.LabelWMM != 45.5 {
		t.Errorf("selecting custom lost the saved size: %+v", s)
	}
	round, err := a.SaveCustomLabel(CustomLabelForm{Shape: "round", WidthMM: "35", Paper: "gap"})
	if err != nil || round.LabelHMM != 35 {
		t.Errorf("%+v %v", round, err)
	}
	for _, bad := range []CustomLabelForm{
		{Shape: "rect", WidthMM: "5", HeightMM: "30", Paper: "gap"},
		{Shape: "rect", WidthMM: "60", HeightMM: "30", Paper: "gap"},
		{Shape: "rect", WidthMM: "30", HeightMM: "600", Paper: "gap"},
		{Shape: "rect", WidthMM: "30", HeightMM: "30", GapMM: "12", Paper: "gap"},
		{Shape: "round", WidthMM: "55", Paper: "gap"},
		{Shape: "rounded", WidthMM: "20", HeightMM: "20", CornerRadiusMM: "15", Paper: "gap"},
		{Shape: "rect", WidthMM: "x", HeightMM: "20", Paper: "gap"},
		{Shape: "star", WidthMM: "20", HeightMM: "20", Paper: "gap"},
		{Shape: "rect", WidthMM: "20", HeightMM: "20", Paper: "silk"},
	} {
		if _, err := a.SaveCustomLabel(bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	if a.settings.Shape != "round" || a.settings.LabelWMM != 35 {
		t.Errorf("a failed save changed the settings: %+v", a.settings)
	}
}

func TestSettingsFormKeepsAndConvertsLabelType(t *testing.T) {
	a, _, _ := newTestApp(t)
	a.SelectLabelType("rrect-40x30", "landscape")
	f := goodForm()
	f.LabelWMM, f.LabelHMM, f.GapMM = "40", "30", "3"
	s, err := a.SaveSettings(f)
	if err != nil || s.LabelType != "rrect-40x30" || s.Shape != "rounded" || s.CornerRadiusMM != 3 || s.Orientation != "landscape" {
		t.Fatalf("unchanged size must keep the type: %+v %v", s, err)
	}
	f.XOffsetMM = "-1,5"
	if s, err := a.SaveSettings(f); err != nil || s.XOffsetMM != -1.5 {
		t.Errorf("%+v %v", s, err)
	}
	f.XOffsetMM = "11"
	if _, err := a.SaveSettings(f); err == nil || !strings.Contains(err.Error(), "x offset") {
		t.Errorf("offset out of range: %v", err)
	}
	f.XOffsetMM = ""
	f.LabelWMM = "42"
	s, err = a.SaveSettings(f)
	if err != nil || s.LabelType != "custom" || s.Shape != "rect" || s.CornerRadiusMM != 0 || s.XOffsetMM != -1.5 {
		t.Errorf("editing a fixed size makes a custom rectangle: %+v %v", s, err)
	}
	f.LabelWMM = "60"
	if _, err := a.SaveSettings(f); err == nil || !strings.Contains(err.Error(), "width") {
		t.Errorf("too wide: %v", err)
	}
	// cable labels: size follows the face/body/tail fields, not the width/height fields
	a.SelectLabelType("cable-25x38+40", "")
	f = goodForm()
	f.LabelWMM, f.LabelHMM, f.GapMM = "25", "78", "3"
	f.BodyMM, f.TailMM = "40", "30"
	tf := true
	f.TailFirst, f.TailSide = &tf, "right"
	s, err = a.SaveSettings(f)
	if err != nil || s.LabelType != "cable-25x38+40" || s.LabelHMM != 70 || s.LabelWMM != 25 || !s.TailFirst || s.TailSide != "right" {
		t.Errorf("%+v %v", s, err)
	}
	f.TailWMM = "20"
	if _, err := a.SaveSettings(f); err == nil {
		t.Error("tail wider than a face accepted")
	}
}

func TestOldSettingsFileLoads(t *testing.T) {
	old := p1.DataDir
	p1.DataDir = t.TempDir()
	defer func() { p1.DataDir = old }()
	os.WriteFile(p1.SettingsPath(), []byte(`{"connection":"ble","mac":"AA:BB:CC:DD:EE:FF","label_w_mm":40,"label_h_mm":30,"gap_mm":3}`), 0o644)
	a := NewApp(newFakeUI(), &fakePrinter{}, fakeScanner{})
	s := a.settings
	if s.LabelType != "rect-40x30" || s.Shape != "rect" || s.Orientation != "portrait" || s.XOffsetMM != 0 || s.TailSide != "left" || s.Connection != "ble" {
		t.Errorf("%+v", s)
	}
	os.WriteFile(p1.SettingsPath(), []byte(`{"label_w_mm":41,"label_h_mm":33}`), 0o644)
	if s := NewApp(newFakeUI(), &fakePrinter{}, fakeScanner{}).settings; s.LabelType != "custom" || s.Shape != "rect" {
		t.Errorf("%+v", s)
	}
	os.WriteFile(p1.SettingsPath(), []byte(`{}`), 0o644)
	if s := NewApp(newFakeUI(), &fakePrinter{}, fakeScanner{}).settings; s != p1.DefaultSettings() {
		t.Errorf("%+v", s)
	}
}

func TestLabelTypeThumbnail(t *testing.T) {
	a, _, _ := newTestApp(t)
	url, err := a.LabelTypeThumbnail("round-30", "portrait", "classic", map[string]string{"qr": "https://example.com", "caption": "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if w, h := decodePNGURL(t, url); w != 220 && h != 220 || w > 220 || h > 220 {
		// 240 x 240 dots are scaled to 220
		t.Errorf("thumbnail %dx%d", w, h)
	}
	url, err = a.LabelTypeThumbnail("rect-20x10", "", "", nil) // sample content
	if err != nil {
		t.Fatal(err)
	}
	if w, h := decodePNGURL(t, url); w != 160 || h != 80 {
		t.Errorf("small label is not scaled: %dx%d", w, h)
	}
	url, err = a.LabelTypeThumbnail("cable-25x38+40", "portrait", "classic", map[string]string{"qr": "x"})
	if err != nil {
		t.Fatal(err)
	}
	if w, h := decodePNGURL(t, url); h != 220 || w != 70 {
		t.Errorf("cable thumbnail %dx%d", w, h)
	}
	// the user's settings are untouched
	if a.settings != p1.DefaultSettings() {
		t.Errorf("thumbnail changed the settings: %+v", a.settings)
	}
	if _, err := a.LabelTypeThumbnail("round-20", "portrait", "classic", map[string]string{"qr": strings.Repeat("https://example.com/", 20)}); err == nil || !strings.Contains(err.Error(), "too long") {
		t.Errorf("dense QR on a small label: %v", err)
	}
	if _, err := a.LabelTypeThumbnail("nope", "portrait", "classic", map[string]string{"qr": "x"}); err == nil {
		t.Error("unknown type")
	}
	if _, err := a.LabelTypeThumbnail("round-30", "up", "classic", map[string]string{"qr": "x"}); err == nil {
		t.Error("unknown orientation")
	}
}

func TestPreviewCarriesShapeAndLandscape(t *testing.T) {
	a, _, _ := newTestApp(t)
	a.SelectLabelType("rrect-50x30", "landscape")
	r := a.Preview("https://a.ch", "cap")
	if r.Error != "" || r.W != 384 || r.H != 240 || r.Shape != "rounded" || r.CornerMM != 3 {
		t.Errorf("%+v", r)
	}
	if c := a.PreviewCalibration(); c.Error != "" || c.W != 384 || c.H != 240 || c.Image == "" {
		t.Errorf("%+v", c)
	}
}

func TestPrintCalibration(t *testing.T) {
	a, ui, pr := newTestApp(t)
	a.SelectLabelType("round-30", "")
	if err := a.PrintCalibration(); err != nil {
		t.Fatal(err)
	}
	d := ui.wait(t)
	if !d.OK || len(pr.jobs) != 1 || len(d.History) != 0 || d.Count != 0 {
		t.Fatalf("%+v jobs %d", d, len(pr.jobs))
	}
	if !strings.Contains(string(pr.jobs[0]), "SIZE 30 mm,30 mm") {
		t.Errorf("job header %q", pr.jobs[0][:60])
	}
	pr.block = make(chan struct{})
	a.PrintCalibration()
	waitPrinting(t, a)
	if err := a.PrintCalibration(); err != nil {
		t.Errorf("a second calibration is queued: %v", err)
	}
	close(pr.block)
	ui.wait(t)
	if pr.printed() != 3 {
		t.Errorf("printed %d", pr.printed())
	}
}

func TestPrintUsesShapedRender(t *testing.T) {
	a, ui, pr := newTestApp(t)
	a.SelectLabelType("round-30", "")
	if err := a.Print([]batch.Item{{QR: "x", Copies: 1}}); err != nil {
		t.Fatal(err)
	}
	ui.wait(t)
	if !strings.Contains(string(pr.jobs[0]), "SIZE 30 mm,30 mm") {
		t.Error("job is not for the round label")
	}
	// content that does not fit the label is reported before anything is sent
	a.SelectLabelType("round-20", "")
	err := a.Print([]batch.Item{{QR: strings.Repeat("https://example.com/", 20), Copies: 1}})
	if err == nil || !strings.Contains(err.Error(), "round label") {
		t.Errorf("%v", err)
	}
}
