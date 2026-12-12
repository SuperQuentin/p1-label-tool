package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"p1labelstudio/internal/p1"
	"p1labelstudio/internal/render"
	"p1labelstudio/internal/server"
	"p1labelstudio/internal/templates"
)

const (
	cloudClientTok  = "client-token-0123456789abcdef-aaa"
	cloudPrinterTok = "printer-token-0123456789abcdef-bb"
)

// cloudApp is an App connected to a real p1server (in memory of the test) as a cloud printer.
func cloudApp(t *testing.T) (*App, *fakeUI, *fakePrinter, *server.Store, *httptest.Server) {
	t.Helper()
	a, ui, pr := newTestApp(t)
	cfg := server.Config{DataDir: t.TempDir(), AckTimeout: 10 * time.Minute, Retention: time.Hour, Location: time.UTC, MaxPendingJobs: 100,
		PrinterTokens: map[string]string{"p1-atelier": cloudPrinterTok}, ClientTokens: map[string]string{"desktop": cloudClientTok}}
	st, err := server.OpenStore(filepath.Join(cfg.DataDir, "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	srv, err := server.New(cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	srv.Logf = func(string, ...any) {}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	f := goodForm()
	f.Connection, f.CloudURL, f.CloudToken, f.CloudPrinter = "cloud", ts.URL, cloudClientTok, "p1-atelier"
	f.Density = "9"
	if _, err := a.SaveSettings(f); err != nil {
		t.Fatal(err)
	}
	return a, ui, pr, st, ts
}

func serverJobs(t *testing.T, st *server.Store) []*server.Job {
	t.Helper()
	jobs, err := st.ListJobs("", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	return jobs
}

func TestCloudSettingsValidation(t *testing.T) {
	a, _, _ := newTestApp(t)
	f := goodForm()
	f.Connection = "cloud"
	for name, mod := range map[string]func(*SettingsForm){
		"no url": func(f *SettingsForm) {},
		"plain http": func(f *SettingsForm) {
			f.CloudURL, f.CloudToken, f.CloudPrinter = "http://labels.example.com", "t", "p1"
		},
		"no token": func(f *SettingsForm) { f.CloudURL, f.CloudPrinter = "https://labels.example.com", "p1" },
		"bad printer": func(f *SettingsForm) {
			f.CloudURL, f.CloudToken, f.CloudPrinter = "https://labels.example.com", "t", "p 1"
		},
		"no printer":   func(f *SettingsForm) { f.CloudURL, f.CloudToken = "https://labels.example.com", "t" },
		"url with key": func(f *SettingsForm) { f.CloudURL, f.CloudToken, f.CloudPrinter = "https://a:b@x.example", "t", "p1" },
	} {
		g := f
		mod(&g)
		if _, err := a.SaveSettings(g); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	f.CloudURL, f.CloudToken, f.CloudPrinter = "https://labels.example.com/", "tok", "p1"
	s, err := a.SaveSettings(f)
	if err != nil || s.Connection != "cloud" || s.CloudURL != "https://labels.example.com" {
		t.Fatalf("%+v %v", s, err)
	}
	// The token lives in the settings file, like the other settings.
	if raw, _ := os.ReadFile(p1.SettingsPath()); !strings.Contains(string(raw), `"cloud_token": "tok"`) {
		t.Errorf("token not saved: %s", raw)
	}
	// The cloud fields are not checked for the other connections.
	f.Connection, f.CloudURL = "bluetooth", "not a url"
	if _, err := a.SaveSettings(f); err != nil {
		t.Errorf("bluetooth with a stale cloud url: %v", err)
	}
}

func TestCloudPrintGoesToTheServer(t *testing.T) {
	a, ui, pr, st, ts := cloudApp(t)
	// The label settings are pushed to the server, which renders with them.
	if _, err := a.SelectLabelType("rect-40x30", "landscape"); err != nil {
		t.Fatal(err)
	}
	if err := a.CloudPushSettings(); err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest("GET", ts.URL+"/printers/p1-atelier/settings", nil)
	req.Header.Set("Authorization", "Bearer "+cloudClientTok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var srvSet p1.Settings
	json.Unmarshal(body, &srvSet)
	if srvSet.LabelType != "rect-40x30" || srvSet.Orientation != "landscape" || strings.Contains(string(body), cloudClientTok) {
		t.Fatalf("server profile: %s", body)
	}

	if err := a.PrintTemplate("classic", map[string]string{"qr": "https://example.com", "caption": "Hi"}, 2); err != nil {
		t.Fatal(err)
	}
	if d := ui.wait(t); !d.OK || d.Count != 1 || !d.History[0].OK {
		t.Fatalf("queue: %+v", d)
	}
	if pr.printed() != 0 {
		t.Error("the Bluetooth printer was used")
	}
	jobs := serverJobs(t, st)
	if len(jobs) != 1 || jobs[0].Status != "pending" || jobs[0].Copies != 2 {
		t.Fatalf("server jobs: %+v", jobs)
	}
	// The server job is what the desktop would print itself with these settings.
	bm, err := templates.RenderTemplate(templates.Classic(), templates.Values{Fields: map[string]string{"qr": "https://example.com", "caption": "Hi"}}, sanitized(srvSet))
	if err != nil {
		t.Fatal(err)
	}
	j, got, err := st.ClaimNext("p1-atelier", time.Now())
	if err != nil || j == nil || !bytes.Equal(got, p1.BuildJob(bm, sanitized(srvSet), 2)) {
		t.Errorf("job bytes differ from the local render (%v)", err)
	}
}

func sanitized(s p1.Settings) p1.Settings {
	s.Connection, s.MAC, s.Channel, s.ComPort = "", "", 0, ""
	return s
}

func TestCloudTemplatesAndCounters(t *testing.T) {
	a, ui, _, st, _ := cloudApp(t)
	// A built-in template with a counter: the server numbers the copies.
	if err := a.PrintTemplate("asset tag", map[string]string{"id": "PC"}, 3); err != nil {
		t.Fatal(err)
	}
	if d := ui.wait(t); !d.OK {
		t.Fatalf("%+v", d)
	}
	jobs := serverJobs(t, st)
	if len(jobs) != 3 {
		t.Fatalf("%d jobs, want one per copy", len(jobs))
	}
	if n, _ := templates.NextCounter("asset tag"); n != 1 {
		t.Errorf("the local counter moved to %d: the server owns the numbers", n)
	}
	// A user template is sent whole: the server has none of the desktop's files.
	tpl := templates.Template{Name: "my own", Elements: []render.Element{{Type: render.ElText, Text: "Hello {who}", Size: 40, W: render.Dim{V: 100, Pct: true}, H: render.Dim{V: 100, Pct: true}}}}
	if _, err := templates.SaveUser(tpl, false); err != nil {
		t.Fatal(err)
	}
	if err := a.PrintTemplate("my own", map[string]string{"who": "Anna"}, 1); err != nil {
		t.Fatal(err)
	}
	if d := ui.wait(t); !d.OK {
		t.Fatalf("user template: %+v", d)
	}
	var found bool
	for _, j := range serverJobs(t, st) {
		found = found || (j.Template == "my own" && j.Fields["who"] == "Anna")
	}
	if !found {
		t.Error("the user template job is not on the server")
	}
	// A reprint from the history goes to the server too.
	n := len(serverJobs(t, st))
	if err := a.Reprint([]int{0}); err != nil {
		t.Fatal(err)
	}
	ui.wait(t)
	if len(serverJobs(t, st)) != n+1 {
		t.Error("reprint did not queue a job")
	}
}

func TestCloudErrorsPauseTheQueue(t *testing.T) {
	a, ui, _, st, _ := cloudApp(t)
	// Calibration and drawings are rendered on the PC only.
	if err := a.PrintCalibration(); err != nil {
		t.Fatal(err)
	}
	ui.wait(t)
	if items := a.queue.State().Items; len(items) != 1 || items[0].Status != "failed" || !strings.Contains(items[0].Error, "cloud printer") {
		t.Fatalf("calibration: %+v", items)
	}
	if n := len(serverJobs(t, st)); n != 0 {
		t.Errorf("%d jobs on the server", n)
	}
	// A wrong token pauses the queue with a clear message; resuming sends the label.
	a.queue.ClearDone()
	f := goodForm()
	s := a.getSettings()
	f.Connection, f.CloudURL, f.CloudPrinter, f.CloudToken = "cloud", s.CloudURL, s.CloudPrinter, "wrong-token-wrong-token-wrong"
	if _, err := a.SaveSettings(f); err != nil {
		t.Fatal(err)
	}
	a.queue.Resume()
	if err := a.PrintTemplate("classic", map[string]string{"qr": "x"}, 1); err != nil {
		t.Fatal(err)
	}
	d := ui.wait(t)
	if d.OK || !strings.Contains(d.Error, "refused the token") {
		t.Fatalf("wrong token: %+v", d)
	}
	f.CloudToken = cloudClientTok
	if _, err := a.SaveSettings(f); err != nil {
		t.Fatal(err)
	}
	a.queue.Resume()
	if d := ui.wait(t); !d.OK {
		t.Fatalf("after the fix: %+v", d)
	}
	if n := len(serverJobs(t, st)); n != 1 {
		t.Errorf("%d jobs on the server, want 1 (no duplicate)", n)
	}
}
