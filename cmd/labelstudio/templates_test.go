package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"p1labelstudio/internal/batch"
	"p1labelstudio/internal/p1"
	"p1labelstudio/internal/templates"
)

func TestListTemplates(t *testing.T) {
	a, _, _ := newTestApp(t)
	os.MkdirAll(templates.UserDir(), 0o755)
	os.WriteFile(filepath.Join(templates.UserDir(), "mine.json"), []byte(`{"name":"mine","elements":[{"type":"text","text":"{who} {date}"}]}`), 0o644)
	os.WriteFile(filepath.Join(templates.UserDir(), "bad.json"), []byte(`{"name":"bad","elements":[{"type":"text","text":"{"}]}`), 0o644)
	l := a.ListTemplates()
	if len(l.Templates) != 9 || l.Templates[0].Name != "classic" || !l.Templates[0].Builtin {
		t.Fatalf("templates %+v", l.Templates)
	}
	mine := l.Templates[8]
	if mine.Name != "mine" || mine.Builtin || mine.File != "mine.json" || len(mine.Fields) != 1 || mine.Fields[0].Key != "who" {
		t.Errorf("user template %+v", mine)
	}
	if len(l.Errors) != 1 || l.Errors[0].File != "bad.json" || l.Errors[0].Error == "" {
		t.Errorf("errors %+v", l.Errors)
	}
	var tag TemplateInfo
	for _, ti := range l.Templates {
		if ti.Name == "asset tag" {
			tag = ti
		}
	}
	if !tag.UsesCounter || tag.NextCounter != 1 || len(tag.Fields) != 1 {
		t.Errorf("asset tag %+v", tag)
	}
	if len(l.Payloads) != 4 {
		t.Errorf("payloads %v", l.Payloads)
	}
}

func counterOf(t *testing.T, name string) int {
	t.Helper()
	n, err := templates.NextCounter(name)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPreviewDoesNotIncrementCounter(t *testing.T) {
	a, _, _ := newTestApp(t)
	if r := a.PreviewTemplate("asset tag", map[string]string{"id": "  "}); r != (PreviewResult{}) {
		t.Errorf("blank form: %+v", r)
	}
	for i := 0; i < 3; i++ {
		r := a.PreviewTemplate("asset tag", map[string]string{"id": "PC"})
		if r.Error != "" || r.Image == "" || r.W != 384 || r.H != 480 {
			t.Fatalf("%+v", r)
		}
	}
	if _, err := os.Stat(templates.CountersPath()); err == nil {
		t.Error("a preview wrote counters.json")
	}
	if n := counterOf(t, "asset tag"); n != 1 {
		t.Errorf("next counter %d after previews", n)
	}
	if _, err := a.LabelTypeThumbnail("rect-50x60", "portrait", "asset tag", nil); err != nil {
		t.Error(err)
	}
	if n := counterOf(t, "asset tag"); n != 1 {
		t.Errorf("next counter %d after a thumbnail", n)
	}
	if r := a.PreviewTemplate("nope", nil); r.Error == "" || !strings.Contains(r.Error, "not available") {
		t.Errorf("unknown template: %+v", r)
	}
	if r := a.PreviewTemplate("gray calibration", nil); r.Error != "" || r.Image == "" {
		t.Errorf("template without fields: %+v", r)
	}
	if r := a.PreviewTemplate("barcode product (EAN-13)", map[string]string{"name": "x", "code": "123"}); !strings.Contains(r.Error, "EAN-13") {
		t.Errorf("bad ean: %+v", r)
	}
}

func TestPrintTemplateCountsAndReprints(t *testing.T) {
	a, ui, pr := newTestApp(t)
	fields := map[string]string{"id": "PC"}
	if err := a.PrintTemplate("asset tag", fields, 2); err != nil {
		t.Fatal(err)
	}
	d := ui.wait(t)
	if !d.OK || d.Count != 1 || len(pr.jobs) != 2 {
		t.Fatalf("%+v jobs %d", d, len(pr.jobs))
	}
	if bytes.Equal(pr.jobs[0], pr.jobs[1]) {
		t.Error("two copies of a counted label are identical: each needs its own number")
	}
	e := d.History[0]
	if e.Template != "asset tag" || e.Fields["id"] != "PC" || e.Counter != 1 || e.Copies != 2 || e.QR != "PC" || !e.OK {
		t.Errorf("history entry %+v", e)
	}
	if n := counterOf(t, "asset tag"); n != 3 {
		t.Errorf("next counter %d, want 3", n)
	}
	// the entry survives a restart
	if got := p1.LoadHistory().Entries[0]; got.Template != "asset tag" || got.Fields["id"] != "PC" || got.Counter != 1 {
		t.Errorf("saved entry %+v", got)
	}

	// a reprint recreates the same labels and does not use new numbers
	if err := a.Reprint([]int{0}); err != nil {
		t.Fatal(err)
	}
	ui.wait(t)
	if len(pr.jobs) != 4 || !bytes.Equal(pr.jobs[2], pr.jobs[0]) || !bytes.Equal(pr.jobs[3], pr.jobs[1]) {
		t.Error("the reprint is not the same labels")
	}
	if n := counterOf(t, "asset tag"); n != 3 {
		t.Errorf("next counter %d after reprint, want 3", n)
	}

	// a failed print pauses the queue and leaves the counter alone
	pr.err = errors.New("boom")
	if err := a.PrintTemplate("asset tag", fields, 1); err != nil {
		t.Fatal(err)
	}
	if d := ui.wait(t); d.OK || len(d.History) != 2 {
		t.Fatalf("failed print %+v", d)
	}
	if n := counterOf(t, "asset tag"); n != 3 {
		t.Errorf("next counter %d after failed print, want 3", n)
	}
	// the label keeps its number when the queue resumes, and the counter moves on
	pr.err = nil
	a.QueueResume()
	d = ui.wait(t)
	if !d.OK || len(d.History) != 3 || d.History[0].Counter != 3 || !d.History[0].OK {
		t.Fatalf("after resume %+v", d.History[0])
	}
	if n := counterOf(t, "asset tag"); n != 4 {
		t.Errorf("next counter %d, want 4", n)
	}
}

// Only the labels that were printed use up their numbers.
func TestCounterCommitsOnlyPrintedLabels(t *testing.T) {
	a, ui, pr := newTestApp(t)
	fields := map[string]string{"id": "PC"}
	pr.block = make(chan struct{}, 1)
	if err := a.PrintTemplate("asset tag", fields, 3); err != nil {
		t.Fatal(err)
	}
	pr.block <- struct{}{} // the first copy is printed, the second one waits
	waitPrinting(t, a)
	for i := 0; i < 200 && counterOf(t, "asset tag") != 2; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if n := counterOf(t, "asset tag"); n != 2 {
		t.Fatalf("after one label the next number is %d, want 2", n)
	}
	st := a.QueueState()
	if err := a.QueueCancel(st.Items[0].ID); err != nil { // stops after the copy in progress
		t.Fatal(err)
	}
	pr.block <- struct{}{}
	d := ui.wait(t)
	if n := counterOf(t, "asset tag"); n != 3 {
		t.Errorf("next number %d, want 3 (two copies printed)", n)
	}
	if pr.printed() != 2 || len(d.History) != 1 || d.History[0].OK || d.History[0].Copies != 2 || d.History[0].Counter != 1 {
		t.Errorf("jobs %d history %+v", pr.printed(), d.History)
	}
}

func TestPrintTemplateValidation(t *testing.T) {
	a, _, _ := newTestApp(t)
	for name, f := range map[string]map[string]string{"asset tag": {"id": " "}, "classic": {"qr": "", "caption": "x"}} {
		if err := a.PrintTemplate(name, f, 1); err == nil {
			t.Errorf("%s: blank form printed", name)
		}
	}
	if err := a.PrintTemplate("nope", nil, 1); err == nil || !strings.Contains(err.Error(), "not available") {
		t.Errorf("unknown template: %v", err)
	}
	err := a.PrintTemplate("barcode product (Code 128)", map[string]string{"name": "x", "code": strings.Repeat("A", 60)}, 1)
	if err == nil || !strings.Contains(err.Error(), "barcode too long for its box") {
		t.Errorf("long barcode: %v", err)
	}
	if a.GetState().Printing {
		t.Error("a failed build left the app busy")
	}
	if n := counterOf(t, "asset tag"); n != 1 {
		t.Errorf("counter %d", n)
	}
}

func TestClassicTemplateIsAPlainHistoryEntry(t *testing.T) {
	a, ui, pr := newTestApp(t)
	if err := a.PrintTemplate("classic", map[string]string{"qr": " https://a.ch ", "caption": " hi "}, 3); err != nil {
		t.Fatal(err)
	}
	d := ui.wait(t)
	e := d.History[0]
	if e.Template != "" || e.Fields != nil || e.QR != "https://a.ch" || e.Caption != "hi" || e.Copies != 3 {
		t.Errorf("%+v", e)
	}
	raw, _ := os.ReadFile(p1.HistoryPath())
	if strings.Contains(string(raw), "template") || strings.Contains(string(raw), "fields") {
		t.Errorf("classic entry carries template keys: %s", raw)
	}
	// and it prints the same bytes as the batch path
	if err := a.Print([]batch.Item{{QR: "https://a.ch", Caption: "hi", Copies: 3}}); err != nil {
		t.Fatal(err)
	}
	ui.wait(t)
	if !bytes.Equal(pr.jobs[0], pr.jobs[1]) {
		t.Error("classic template and batch print differ")
	}
}

func TestOldHistoryReprintsAsClassic(t *testing.T) {
	old := p1.DataDir
	p1.DataDir = t.TempDir()
	defer func() { p1.DataDir = old }()
	os.WriteFile(p1.HistoryPath(), []byte(`[{"qr":"https://old.example","caption":"old","copies":2,"when":"2026-01-01 10:00:00","ok":true}]`), 0o644)
	ui, pr := newFakeUI(), &fakePrinter{}
	a := NewApp(ui, pr, fakeScanner{})
	ui.app = a
	defer a.queue.Close()
	if err := a.Reprint([]int{0}); err != nil {
		t.Fatal(err)
	}
	d := ui.wait(t)
	if !d.OK || len(pr.jobs) != 1 || len(d.History) != 2 || d.History[0].Template != "" {
		t.Fatalf("%+v", d)
	}
	want, err := buildJobs([]p1.HistoryEntry{{QR: "https://old.example", Caption: "old", Copies: 2}}, a.settings, map[string]int{})
	if err != nil || !bytes.Equal(pr.jobs[0], want[0]) {
		t.Errorf("old entry does not reprint as the classic label (%v)", err)
	}
}

func TestReprintOfMissingTemplate(t *testing.T) {
	a, ui, _ := newTestApp(t)
	os.MkdirAll(templates.UserDir(), 0o755)
	file := filepath.Join(templates.UserDir(), "t.json")
	os.WriteFile(file, []byte(`{"name":"temp","elements":[{"type":"text","text":"{x}"}]}`), 0o644)
	if err := a.PrintTemplate("temp", map[string]string{"x": "1"}, 1); err != nil {
		t.Fatal(err)
	}
	ui.wait(t)
	os.Remove(file)
	if err := a.Reprint([]int{0}); err == nil || !strings.Contains(err.Error(), "not available") {
		t.Errorf("%v", err)
	}
}

func TestQRPayloadMethod(t *testing.T) {
	a, _, _ := newTestApp(t)
	got, err := a.QRPayload("wifi", map[string]string{"ssid": "Net", "password": "p;w", "security": "WPA"})
	if err != nil || got != `WIFI:T:WPA;S:Net;P:p\;w;H:false;;` {
		t.Errorf("%q %v", got, err)
	}
	if _, err := a.QRPayload("wifi", map[string]string{}); err == nil {
		t.Error("empty ssid accepted")
	}
}

func TestThumbnailOfTemplates(t *testing.T) {
	a, _, _ := newTestApp(t)
	for _, name := range []string{"Wi-Fi", "QR left + text right", "box contents", "gray calibration", "barcode product (Code 128)"} {
		url, err := a.LabelTypeThumbnail("round-50", "portrait", name, nil)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		decodePNGURL(t, url)
	}
	if _, err := a.LabelTypeThumbnail("round-20", "portrait", "Wi-Fi", map[string]string{"ssid": strings.Repeat("long network name ", 8), "password": "x"}); err == nil {
		t.Error("an oversized Wi-Fi code fits a 20 mm label?")
	}
}
