package cloud

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"p1labelstudio/internal/link"
	"p1labelstudio/internal/p1"
)

const tok = "client-token-0123456789abcdef-xyz"

func TestValidateURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://labels.example.com":      "https://labels.example.com",
		" https://labels.example.com/ ":   "https://labels.example.com",
		"https://example.com/p1/":         "https://example.com/p1",
		"http://localhost:8080":           "http://localhost:8080",
		"http://127.0.0.1:8080/":          "http://127.0.0.1:8080",
		"http://[::1]:8080":               "http://[::1]:8080",
		"https://labels.example.com:8443": "https://labels.example.com:8443",
	} {
		got, err := ValidateURL(in)
		if err != nil || got != want {
			t.Errorf("%q: %q, %v (want %q)", in, got, err, want)
		}
	}
	for _, in := range []string{"", "labels.example.com", "http://labels.example.com", "http://192.168.1.5",
		"ftp://x.example", "https://", "https://user:pw@x.example", "https://x.example/?a=b", "https://x.example/#f", "http://localhost.evil.com"} {
		if got, err := ValidateURL(in); err == nil {
			t.Errorf("%q accepted as %q", in, got)
		}
	}
	if _, err := NewClient("https://x.example", "", "p1", nil); err == nil {
		t.Error("empty token accepted")
	}
	if _, err := NewClient("https://x.example", tok, "bad id", nil); err == nil {
		t.Error("bad printer id accepted")
	}
}

type recorded struct {
	method, path, auth, ctype string
	body                      []byte
}

func fake(t *testing.T, status int, reply string) (*httptest.Server, func() []recorded) {
	t.Helper()
	var mu sync.Mutex
	var got []recorded
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, recorded{r.Method, r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Content-Type"), b})
		mu.Unlock()
		w.WriteHeader(status)
		io.WriteString(w, reply)
	}))
	t.Cleanup(ts.Close)
	return ts, func() []recorded { mu.Lock(); defer mu.Unlock(); return append([]recorded(nil), got...) }
}

func settingsFor(url string) p1.Settings {
	s := p1.DefaultSettings()
	s.Connection, s.CloudURL, s.CloudToken, s.CloudPrinter = "cloud", url, tok, "p1-atelier"
	return s
}

func TestPrinterPostsEachJob(t *testing.T) {
	ts, calls := fake(t, 201, `{"ids":[1]}`)
	var p Printer
	var progress []int
	err := p.PrintJobs(settingsFor(ts.URL), [][]byte{[]byte(`{"a":1}`), []byte(`{"a":2}`)}, func(d, n int) { progress = append(progress, d*10+n) })
	if err != nil {
		t.Fatal(err)
	}
	got := calls()
	if len(got) != 2 || got[0].method != "POST" || got[0].path != "/jobs" || got[0].auth != "Bearer "+tok ||
		got[0].ctype != "application/json" || string(got[1].body) != `{"a":2}` {
		t.Errorf("calls: %+v", got)
	}
	if len(progress) != 2 || progress[1] != 22 {
		t.Errorf("progress %v", progress)
	}
}

func TestPutSettingsStripsLocalFields(t *testing.T) {
	ts, calls := fake(t, 200, `{}`)
	c, err := NewClient(ts.URL, tok, "p1-atelier", nil)
	if err != nil {
		t.Fatal(err)
	}
	s := settingsFor(ts.URL)
	s.MAC, s.LabelType, s.Density = "AA:BB:CC:DD:EE:FF", "rect-40x30", 11
	if err := c.PutSettings(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	got := calls()
	if len(got) != 1 || got[0].method != "PUT" || got[0].path != "/printers/p1-atelier/settings" {
		t.Fatalf("calls: %+v", got)
	}
	body := string(got[0].body)
	if strings.Contains(body, tok) || strings.Contains(body, "AA:BB") || strings.Contains(body, ts.URL) {
		t.Errorf("local connection data sent to the server: %s", body)
	}
	var back p1.Settings
	json.Unmarshal(got[0].body, &back)
	if back.LabelType != "rect-40x30" || back.Density != 11 {
		t.Errorf("label settings lost: %+v", back)
	}
}

func TestErrors(t *testing.T) {
	for name, c := range map[string]struct {
		status int
		reply  string
		want   string
	}{
		"token":    {401, `{"error":"missing or invalid token"}`, "refused the token"},
		"forbid":   {403, `{"error":"x"}`, "cannot do that"},
		"render":   {400, `{"error":"The text does not fit."}`, "The text does not fit."},
		"server":   {500, `oops`, "500"},
		"redirect": {301, ``, "redirected"},
	} {
		ts, _ := fake(t, c.status, c.reply)
		var p Printer
		err := p.PrintJobs(settingsFor(ts.URL), [][]byte{[]byte(`{}`)}, nil)
		var pe *link.PrinterError
		if err == nil || !errorsAs(err, &pe) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
		if err != nil && strings.Contains(err.Error(), tok) {
			t.Errorf("%s: the token is in the error: %v", name, err)
		}
	}
	// A server that is gone.
	ts, _ := fake(t, 201, "")
	s := settingsFor(ts.URL)
	ts.Close()
	var p Printer
	if err := p.PrintJobs(s, [][]byte{[]byte(`{}`)}, nil); err == nil || !strings.Contains(err.Error(), "Could not reach") {
		t.Errorf("unreachable: %v", err)
	}
	// Bad settings never reach the network.
	bad := settingsFor("http://example.com")
	if err := p.PrintJobs(bad, [][]byte{[]byte(`{}`)}, nil); err == nil || !strings.Contains(err.Error(), "https") {
		t.Errorf("plain http to a remote host: %v", err)
	}
}

func errorsAs(err error, target **link.PrinterError) bool {
	pe, ok := err.(*link.PrinterError)
	if ok {
		*target = pe
	}
	return ok
}
