package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"p1labelstudio/internal/labeltypes"
	"p1labelstudio/internal/p1"
	"p1labelstudio/internal/templates"
)

const (
	tokA   = "printer-a-token-0123456789abcdef"
	tokB   = "printer-b-token-0123456789abcdef"
	tokCli = "client-web-token-0123456789abcdef"
)

type env struct {
	t   *testing.T
	srv *Server
	ts  *httptest.Server
	st  *Store
	mu  sync.Mutex
	now time.Time
}

func (e *env) clock() time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.now
}

func (e *env) advance(d time.Duration) {
	e.mu.Lock()
	e.now = e.now.Add(d)
	e.mu.Unlock()
}

func newEnv(t *testing.T) *env {
	t.Helper()
	cfg := Config{DataDir: t.TempDir(), Addr: ":0", AckTimeout: 10 * time.Minute, Retention: 30 * 24 * time.Hour,
		Location: time.UTC, MaxPendingJobs: 500,
		PrinterTokens: map[string]string{"p1-a": tokA, "p1-b": tokB},
		ClientTokens:  map[string]string{"web": tokCli}}
	st, err := OpenStore(filepath.Join(cfg.DataDir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	srv, err := New(cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, srv: srv, st: st, now: time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)}
	srv.Now = e.clock
	srv.Logf = func(string, ...any) {}
	e.ts = httptest.NewServer(srv.Handler())
	t.Cleanup(e.ts.Close)
	return e
}

func (e *env) do(method, path, token string, body any) (*http.Response, []byte) {
	e.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case []byte:
		rd = bytes.NewReader(b)
	case string:
		rd = strings.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			e.t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, e.ts.URL+path, rd)
	if err != nil {
		e.t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := e.ts.Client().Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp, out
}

func (e *env) want(resp *http.Response, body []byte, code int) {
	e.t.Helper()
	if resp.StatusCode != code {
		e.t.Fatalf("status %d, want %d: %s", resp.StatusCode, code, body)
	}
}

// post queues a label and returns the job ids.
func (e *env) post(printer string, tpl any, fields map[string]string, copies int) []int64 {
	e.t.Helper()
	resp, body := e.do("POST", "/jobs", tokCli, map[string]any{"printer": printer, "template": tpl, "fields": fields, "copies": copies})
	e.want(resp, body, 201)
	var c struct {
		IDs []int64 `json:"ids"`
	}
	if err := json.Unmarshal(body, &c); err != nil {
		e.t.Fatal(err)
	}
	return c.IDs
}

func (e *env) job(id int64) Job {
	e.t.Helper()
	j, err := e.st.GetJob(id)
	if err != nil {
		e.t.Fatal(err)
	}
	return *j
}

func (e *env) next(printer, token string) (int64, []byte) {
	e.t.Helper()
	resp, body := e.do("GET", "/printers/"+printer+"/next", token, nil)
	if resp.StatusCode == 204 {
		return 0, nil
	}
	e.want(resp, body, 200)
	if ct := resp.Header.Get("Content-Type"); ct != "application/octet-stream" {
		e.t.Errorf("content type %q", ct)
	}
	if resp.Header.Get("Content-Length") != strconv.Itoa(len(body)) {
		e.t.Errorf("Content-Length %q for %d bytes", resp.Header.Get("Content-Length"), len(body))
	}
	id, err := strconv.ParseInt(resp.Header.Get("X-Job-Id"), 10, 64)
	if err != nil {
		e.t.Fatalf("X-Job-Id %q", resp.Header.Get("X-Job-Id"))
	}
	return id, body
}

func (e *env) ack(id int64, token string, ok bool) (*http.Response, []byte) {
	errText := ""
	if !ok {
		errText = "paper out"
	}
	return e.do("POST", "/jobs/"+strconv.FormatInt(id, 10)+"/ack", token, map[string]any{"ok": ok, "status": []string{}, "error": errText})
}

func TestAuth(t *testing.T) {
	e := newEnv(t)
	resp, _ := e.do("GET", "/healthz", "", nil)
	if resp.StatusCode != 200 {
		t.Errorf("healthz: %d", resp.StatusCode)
	}
	for _, c := range []struct{ method, path string }{
		{"GET", "/jobs"}, {"POST", "/jobs"}, {"GET", "/templates"}, {"GET", "/printers/p1-a/pending"},
		{"GET", "/printers/p1-a/next"}, {"POST", "/jobs/1/ack"}, {"POST", "/jobs/1/requeue"}, {"DELETE", "/jobs/1"},
		{"PUT", "/printers/p1-a/settings"}, {"POST", "/preview"},
	} {
		for _, tok := range []string{"", "wrong-token-wrong-token-wrong-token", tokA[:len(tokA)-1]} {
			resp, _ := e.do(c.method, c.path, tok, "{}")
			if resp.StatusCode != 401 {
				t.Errorf("%s %s with token %q: %d, want 401", c.method, c.path, tok, resp.StatusCode)
			}
		}
	}
	// A printer token cannot use client endpoints, nor another printer's endpoints.
	for _, c := range []struct{ method, path string }{
		{"GET", "/jobs"}, {"POST", "/jobs"}, {"GET", "/templates"}, {"PUT", "/templates/x"}, {"DELETE", "/jobs/1"},
		{"GET", "/printers/p1-b/pending"}, {"GET", "/printers/p1-b/next"}, {"GET", "/printers/p1-a/settings"},
		{"PUT", "/printers/p1-a/settings"}, {"POST", "/preview"}, {"GET", "/printers"},
	} {
		if resp, _ := e.do(c.method, c.path, tokA, "{}"); resp.StatusCode != 403 {
			t.Errorf("printer token on %s %s: %d, want 403", c.method, c.path, resp.StatusCode)
		}
	}
	// A client token cannot act as a printer.
	for _, p := range []string{"/printers/p1-a/pending", "/printers/p1-a/next", "/jobs/1/ack"} {
		m := "GET"
		if strings.HasSuffix(p, "ack") {
			m = "POST"
		}
		if resp, _ := e.do(m, p, tokCli, "{}"); resp.StatusCode != 403 {
			t.Errorf("client token on %s: %d, want 403", p, resp.StatusCode)
		}
	}
	// A job of printer A cannot be acked or requeued by printer B.
	id := e.post("p1-a", "classic", map[string]string{"qr": "x"}, 1)[0]
	if jid, _ := e.next("p1-a", tokA); jid != id {
		t.Fatal("wrong job")
	}
	if resp, _ := e.ack(id, tokB, true); resp.StatusCode != 403 {
		t.Errorf("ack by another printer: %d", resp.StatusCode)
	}
	if resp, _ := e.do("POST", "/jobs/"+strconv.FormatInt(id, 10)+"/requeue", tokB, nil); resp.StatusCode != 403 {
		t.Errorf("requeue by another printer: %d", resp.StatusCode)
	}
}

func defaultSettings() p1.Settings { return sanitizeSettings(p1.DefaultSettings()) }

func TestPostJobRendersLikeBuildJob(t *testing.T) {
	e := newEnv(t)
	fields := map[string]string{"qr": "https://example.com/a", "caption": "Hello"}
	expect := func(set p1.Settings, copies int) []byte {
		bm, err := templates.RenderTemplate(templates.Classic(), templates.Values{Fields: fields}, set)
		if err != nil {
			t.Fatal(err)
		}
		return p1.BuildJob(bm, set, copies)
	}
	e.post("p1-a", "classic", fields, 3)
	_, got := e.next("p1-a", tokA)
	if !bytes.Equal(got, expect(defaultSettings(), 3)) {
		t.Error("job bytes differ from BuildJob of the same render (default settings)")
	}
	if !bytes.HasSuffix(got, []byte("PRINT 1,3\r\n")) {
		t.Errorf("copies not in the job: ...%q", got[len(got)-20:])
	}

	// Another label type, pushed by a client, is used for that printer only.
	typ, _ := labeltypes.ByID("rect-40x30")
	set := labeltypes.Apply(typ, "landscape", defaultSettings())
	set.Density, set.XOffsetMM = 12, 1.5
	resp, body := e.do("PUT", "/printers/p1-a/settings", tokCli, set)
	e.want(resp, body, 200)
	e.post("p1-a", "classic", fields, 1)
	e.post("p1-b", "classic", fields, 1)
	_, gotA := e.next("p1-a", tokA)
	_, gotB := e.next("p1-b", tokB)
	if !bytes.Equal(gotA, expect(set, 1)) {
		t.Error("printer A job does not use its pushed settings")
	}
	if !bytes.Equal(gotB, expect(defaultSettings(), 1)) {
		t.Error("printer B job does not use the default settings")
	}

	// An inline template renders the same as the named one.
	e.post("p1-b", templates.Classic(), fields, 1)
	_, gotInline := e.next("p1-b", tokB)
	if !bytes.Equal(gotInline, gotB) {
		t.Error("inline template differs from the named one")
	}
}

func TestPostJobErrors(t *testing.T) {
	e := newEnv(t)
	good := map[string]any{"printer": "p1-a", "template": "classic", "fields": map[string]string{"qr": "x"}, "copies": 1}
	with := func(k string, v any) map[string]any {
		m := map[string]any{}
		for a, b := range good {
			m[a] = b
		}
		m[k] = v
		return m
	}
	for name, body := range map[string]any{
		"unknown printer":  with("printer", "nope"),
		"unknown template": with("template", "nope"),
		"unknown field":    with("fields", map[string]string{"qr": "x", "zzz": "y"}),
		"empty content":    with("fields", map[string]string{"qr": "  "}),
		"too many copies":  with("copies", 100),
		"negative copies":  with("copies", -1),
		"no template":      with("template", nil),
		"too long":         with("fields", map[string]string{"qr": strings.Repeat("https://example.com/", 190)}),
		"unknown key":      with("bogus", 1),
		"not json":         "{",
		"bad inline":       with("template", map[string]any{"name": "x", "elements": []any{}}),
	} {
		resp, b := e.do("POST", "/jobs", tokCli, body)
		if resp.StatusCode != 400 {
			t.Errorf("%s: status %d, want 400 (%s)", name, resp.StatusCode, b)
			continue
		}
		var er struct{ Error string }
		if json.Unmarshal(b, &er) != nil || er.Error == "" {
			t.Errorf("%s: no error text: %s", name, b)
		}
	}
	if jobs, _ := e.st.ListJobs("", "", 10); len(jobs) != 0 {
		t.Errorf("%d jobs stored after failed requests", len(jobs))
	}
	// An image read by path is refused.
	tpl := map[string]any{"name": "img", "elements": []any{map[string]any{"type": "image", "path": "/etc/passwd"}}}
	resp, b := e.do("POST", "/jobs", tokCli, map[string]any{"printer": "p1-a", "template": tpl})
	if resp.StatusCode != 400 || !strings.Contains(string(b), "path") {
		t.Errorf("path image: %d %s", resp.StatusCode, b)
	}
}

func TestPendingDoesNotMarkSent(t *testing.T) {
	e := newEnv(t)
	if resp, _ := e.do("GET", "/printers/p1-a/pending", tokA, nil); resp.StatusCode != 204 {
		t.Fatalf("empty queue: %d", resp.StatusCode)
	}
	ids := e.post("p1-a", "classic", map[string]string{"qr": "x"}, 1)
	e.post("p1-b", "classic", map[string]string{"qr": "y"}, 1)
	for i := 0; i < 3; i++ {
		resp, body := e.do("GET", "/printers/p1-a/pending", tokA, nil)
		e.want(resp, body, 200)
		var c struct{ Count int }
		json.Unmarshal(body, &c)
		if c.Count != 1 {
			t.Fatalf("count %d (only printer A's job counts)", c.Count)
		}
	}
	if j := e.job(ids[0]); j.Status != StatusPending || j.Sent != "" {
		t.Errorf("pending changed the job: %+v", j)
	}
	if id, _ := e.next("p1-a", tokA); id != ids[0] {
		t.Error("next did not return the job")
	}
	if resp, _ := e.do("GET", "/printers/p1-a/pending", tokA, nil); resp.StatusCode != 204 {
		t.Errorf("after next: %d", resp.StatusCode)
	}
}

func TestNextMarksSentOnce(t *testing.T) {
	e := newEnv(t)
	a := e.post("p1-a", "classic", map[string]string{"qr": "1"}, 1)[0]
	b := e.post("p1-a", "classic", map[string]string{"qr": "2"}, 1)[0]
	id1, _ := e.next("p1-a", tokA)
	if id1 != a {
		t.Fatalf("first job %d, want %d (oldest first)", id1, a)
	}
	if j := e.job(a); j.Status != StatusSent || j.Sent == "" {
		t.Errorf("not marked sent: %+v", j)
	}
	if id2, _ := e.next("p1-a", tokA); id2 != b {
		t.Errorf("second next gave %d, want %d", id2, b)
	}
	if id, _ := e.next("p1-a", tokA); id != 0 {
		t.Errorf("third next gave job %d", id)
	}
}

func TestNextConcurrentNeverDuplicates(t *testing.T) {
	e := newEnv(t)
	const n = 30
	for i := 0; i < n; i++ {
		e.post("p1-a", "classic", map[string]string{"qr": strconv.Itoa(i)}, 1)
	}
	var mu sync.Mutex
	got := map[int64]int{}
	var wg sync.WaitGroup
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				req, err := http.NewRequest("GET", e.ts.URL+"/printers/p1-a/next", nil)
				if err != nil {
					t.Error(err)
					return
				}
				req.Header.Set("Authorization", "Bearer "+tokA)
				r, err := e.ts.Client().Do(req)
				if err != nil {
					t.Error(err)
					return
				}
				io.Copy(io.Discard, r.Body)
				r.Body.Close()
				if r.StatusCode == 204 {
					return
				}
				id, _ := strconv.ParseInt(r.Header.Get("X-Job-Id"), 10, 64)
				mu.Lock()
				got[id]++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(got) != n {
		t.Errorf("%d distinct jobs handed out, want %d", len(got), n)
	}
	for id, c := range got {
		if c != 1 {
			t.Errorf("job %d handed out %d times", id, c)
		}
	}
}

func TestAck(t *testing.T) {
	e := newEnv(t)
	ids := e.post("p1-a", "classic", map[string]string{"qr": "x"}, 1)
	ids = append(ids, e.post("p1-a", "classic", map[string]string{"qr": "y"}, 1)...)
	if resp, _ := e.ack(ids[0], tokA, true); resp.StatusCode != 409 {
		t.Errorf("ack of a pending job: %d, want 409", resp.StatusCode)
	}
	e.next("p1-a", tokA)
	e.next("p1-a", tokA)
	if resp, _ := e.do("POST", "/jobs/999/ack", tokA, `{"ok":true}`); resp.StatusCode != 404 {
		t.Errorf("unknown job: %d", resp.StatusCode)
	}
	resp, body := e.ack(ids[0], tokA, true)
	e.want(resp, body, 200)
	if j := e.job(ids[0]); j.Status != StatusDone || j.Finished == "" || j.Error != "" {
		t.Errorf("ok ack: %+v", j)
	}
	resp, body = e.do("POST", "/jobs/"+strconv.FormatInt(ids[1], 10)+"/ack", tokA, `{"ok":false,"status":["paper out","cover open"],"error":"printer not ready: paper out"}`)
	e.want(resp, body, 200)
	j := e.job(ids[1])
	if j.Status != StatusFailed || j.Error != "printer not ready: paper out" || strings.Join(j.PrinterStatus, ",") != "paper out,cover open" {
		t.Errorf("failed ack: %+v", j)
	}
	// The relay retries its ack: the same outcome is accepted, the opposite one is not.
	if resp, _ := e.ack(ids[0], tokA, true); resp.StatusCode != 200 {
		t.Errorf("repeated ack: %d", resp.StatusCode)
	}
	if resp, _ := e.ack(ids[0], tokA, false); resp.StatusCode != 409 {
		t.Errorf("contradicting ack: %d", resp.StatusCode)
	}
	// No automatic retry: a failed job is never handed out again.
	if id, _ := e.next("p1-a", tokA); id != 0 {
		t.Errorf("failed job handed out again: %d", id)
	}
}

func TestAckTimeout(t *testing.T) {
	e := newEnv(t)
	id := e.post("p1-a", "classic", map[string]string{"qr": "x"}, 1)[0]
	e.next("p1-a", tokA)
	e.advance(9 * time.Minute)
	e.srv.Maintain()
	if j := e.job(id); j.Status != StatusSent {
		t.Fatalf("after 9 minutes: %s", j.Status)
	}
	e.advance(2 * time.Minute)
	e.srv.Maintain()
	j := e.job(id)
	if j.Status != StatusFailed || j.Error != "no ack" {
		t.Fatalf("after 11 minutes: %+v", j)
	}
	if got, _ := e.next("p1-a", tokA); got != 0 {
		t.Error("a job without ack was sent again")
	}
	// A late ack tells the truth: the label was printed.
	if resp, _ := e.ack(id, tokA, true); resp.StatusCode != 200 {
		t.Errorf("late ack: %d", resp.StatusCode)
	}
	if j := e.job(id); j.Status != StatusDone || j.Error != "" {
		t.Errorf("after a late ack: %+v", j)
	}
}

func TestRequeue(t *testing.T) {
	e := newEnv(t)
	id := e.post("p1-a", "classic", map[string]string{"qr": "x", "caption": "c"}, 2)[0]
	idStr := strconv.FormatInt(id, 10)
	if resp, _ := e.do("POST", "/jobs/"+idStr+"/requeue", tokCli, nil); resp.StatusCode != 409 {
		t.Errorf("requeue of a pending job: %d", resp.StatusCode)
	}
	_, orig := e.next("p1-a", tokA)
	if resp, _ := e.do("POST", "/jobs/"+idStr+"/requeue", tokCli, nil); resp.StatusCode != 409 {
		t.Errorf("requeue of a sent job: %d", resp.StatusCode)
	}
	e.ack(id, tokA, true)
	resp, body := e.do("POST", "/jobs/"+idStr+"/requeue", tokA, nil) // the relay's "reprint last" button
	e.want(resp, body, 201)
	var nj Job
	json.Unmarshal(body, &nj)
	if nj.ID == id || nj.Status != StatusPending || nj.RequeueOf != id || nj.Printer != "p1-a" {
		t.Errorf("copy: %+v", nj)
	}
	gotID, again := e.next("p1-a", tokA)
	if gotID != nj.ID || !bytes.Equal(again, orig) {
		t.Error("the copy does not carry the same bytes")
	}
	e.ack(gotID, tokA, false)
	resp, body = e.do("POST", "/jobs/"+strconv.FormatInt(gotID, 10)+"/requeue", tokCli, nil) // a client, a failed job
	e.want(resp, body, 201)
	if e.job(id).Status != StatusDone {
		t.Error("the original changed")
	}
	if resp, _ := e.do("POST", "/jobs/12345/requeue", tokCli, nil); resp.StatusCode != 404 {
		t.Errorf("unknown job: %d", resp.StatusCode)
	}
}

func TestDeleteOnlyPending(t *testing.T) {
	e := newEnv(t)
	ids := e.post("p1-a", "classic", map[string]string{"qr": "x"}, 1)
	ids = append(ids, e.post("p1-a", "classic", map[string]string{"qr": "y"}, 1)...)
	path := func(i int) string { return "/jobs/" + strconv.FormatInt(ids[i], 10) }
	e.next("p1-a", tokA) // ids[0] is sent
	if resp, _ := e.do("DELETE", path(0), tokCli, nil); resp.StatusCode != 409 {
		t.Errorf("delete of a sent job: %d", resp.StatusCode)
	}
	if resp, _ := e.do("DELETE", path(1), tokCli, nil); resp.StatusCode != 204 {
		t.Errorf("delete of a pending job: %d", resp.StatusCode)
	}
	if _, err := e.st.GetJob(ids[1]); err != ErrNotFound {
		t.Errorf("job still there: %v", err)
	}
	if resp, _ := e.do("DELETE", path(1), tokCli, nil); resp.StatusCode != 404 {
		t.Errorf("second delete: %d", resp.StatusCode)
	}
	e.ack(ids[0], tokA, true)
	if resp, _ := e.do("DELETE", path(0), tokCli, nil); resp.StatusCode != 409 {
		t.Errorf("delete of a done job: %d", resp.StatusCode)
	}
}

func TestListJobs(t *testing.T) {
	e := newEnv(t)
	e.post("p1-a", "classic", map[string]string{"qr": "x"}, 1)
	e.post("p1-b", "classic", map[string]string{"qr": "y"}, 1)
	e.post("p1-b", "classic", map[string]string{"qr": "z"}, 1)
	e.next("p1-b", tokB)
	list := func(q string) []Job {
		resp, body := e.do("GET", "/jobs"+q, tokCli, nil)
		e.want(resp, body, 200)
		var r struct{ Jobs []Job }
		json.Unmarshal(body, &r)
		return r.Jobs
	}
	if n := len(list("")); n != 3 {
		t.Errorf("all: %d", n)
	}
	if n := len(list("?printer=p1-b")); n != 2 {
		t.Errorf("printer: %d", n)
	}
	if n := len(list("?status=sent")); n != 1 {
		t.Errorf("status: %d", n)
	}
	if n := len(list("?limit=1")); n != 1 {
		t.Errorf("limit: %d", n)
	}
	for _, q := range []string{"?status=bogus", "?printer=zzz", "?limit=0", "?limit=x"} {
		if resp, _ := e.do("GET", "/jobs"+q, tokCli, nil); resp.StatusCode != 400 {
			t.Errorf("%s: %d", q, resp.StatusCode)
		}
	}
	if l := list(""); len(l) == 0 || l[0].Description == "" || l[0].Fields["qr"] == "" {
		t.Errorf("job fields: %+v", l)
	}
}

func TestTemplatesCRUD(t *testing.T) {
	e := newEnv(t)
	tpl := `{"name":"my label","description":"d","labels":{"who":"Name"},"elements":[{"type":"text","x":0,"y":0,"w":"100%","h":"100%","text":"Hi {who}","size":40,"shrink":true}]}`
	put := func(name, body string) int {
		resp, _ := e.do("PUT", "/templates/"+strings.ReplaceAll(name, " ", "%20"), tokCli, body)
		return resp.StatusCode
	}
	if c := put("my label", tpl); c != 200 {
		t.Fatalf("PUT: %d", c)
	}
	resp, body := e.do("GET", "/templates", tokCli, nil)
	e.want(resp, body, 200)
	var list struct{ Templates []TemplateInfo }
	json.Unmarshal(body, &list)
	var found, builtin bool
	for _, ti := range list.Templates {
		found = found || (ti.Name == "my label" && !ti.Builtin && len(ti.Fields) == 1 && ti.Fields[0].Label == "Name")
		builtin = builtin || (ti.Name == "classic" && ti.Builtin)
	}
	if !found || !builtin {
		t.Errorf("list: user=%v builtin=%v: %s", found, builtin, body)
	}
	resp, body = e.do("GET", "/templates/my%20label/fields", tokCli, nil)
	e.want(resp, body, 200)
	if !strings.Contains(string(body), `"key":"who"`) {
		t.Errorf("fields: %s", body)
	}
	// It can be printed, and an update is used by the next job.
	e.post("p1-a", "my label", map[string]string{"who": "Anna"}, 1)
	if c := put("my label", strings.Replace(tpl, "Hi", "Yo", 1)); c != 200 {
		t.Errorf("update: %d", c)
	}
	// Validation.
	for name, c := range map[string]struct {
		url, body string
		want      int
	}{
		"bad placeholder": {"my label", strings.Replace(tpl, "{who}", "{who", 1), 400},
		"name mismatch":   {"other", tpl, 400},
		"no elements":     {"x", `{"name":"x","elements":[]}`, 400},
		"unknown key":     {"my label", strings.Replace(tpl, `"description"`, `"bogus":1,"description"`, 1), 400},
		"builtin":         {"classic", strings.Replace(tpl, "my label", "classic", 1), 409},
		"image path":      {"p", `{"name":"p","elements":[{"type":"image","path":"C:/x.png"}]}`, 400},
		"not json":        {"my label", "nope", 400},
	} {
		if got := put(c.url, c.body); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
	if resp, _ := e.do("DELETE", "/templates/classic", tokCli, nil); resp.StatusCode != 409 {
		t.Errorf("delete builtin: %d", resp.StatusCode)
	}
	if resp, _ := e.do("DELETE", "/templates/my%20label", tokCli, nil); resp.StatusCode != 204 {
		t.Errorf("delete: %d", resp.StatusCode)
	}
	if resp, _ := e.do("DELETE", "/templates/my%20label", tokCli, nil); resp.StatusCode != 404 {
		t.Errorf("delete again: %d", resp.StatusCode)
	}
	if resp, _ := e.do("GET", "/templates/my%20label/fields", tokCli, nil); resp.StatusCode != 404 {
		t.Errorf("fields of a deleted template: %d", resp.StatusCode)
	}
	resp, _ = e.do("POST", "/jobs", tokCli, map[string]any{"printer": "p1-a", "template": "my label", "fields": map[string]string{"who": "A"}})
	if resp.StatusCode != 400 {
		t.Errorf("job with a deleted template: %d", resp.StatusCode)
	}
}

func TestCountersCommittedOnOkAckOnly(t *testing.T) {
	e := newEnv(t)
	f := map[string]string{"id": "PC"}
	counters := func(ids []int64) []int {
		var out []int
		for _, id := range ids {
			out = append(out, e.job(id).Counter)
		}
		return out
	}
	eq := func(got []int, want ...int) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("got %v, want %v", got, want)
			}
		}
	}
	next := func(want int) {
		t.Helper()
		if n, _ := e.st.NextCounter("asset tag"); n != want {
			t.Fatalf("next counter %d, want %d", n, want)
		}
	}
	// Every copy is a job of its own, with its own number.
	a := e.post("p1-a", "asset tag", f, 3)
	eq(counters(a), 1, 2, 3)
	b := e.post("p1-b", "asset tag", f, 1) // numbers held by queued jobs are not given twice
	eq(counters(b), 4)
	next(5)
	_, b1 := e.next("p1-a", tokA)
	_, b2 := e.next("p1-a", tokA)
	if bytes.Equal(b1, b2) {
		t.Error("two numbered labels have the same bytes")
	}
	e.ack(a[0], tokA, false)
	e.ack(a[1], tokA, true)
	next(5) // committed up to 2, jobs 3 and 4 are still queued
	e.next("p1-a", tokA)
	e.ack(a[2], tokA, false)
	e.next("p1-b", tokB)
	e.ack(b[0], tokB, false)
	next(3) // only job 2 printed: a failed label does not use its number
	eq(counters(e.post("p1-a", "asset tag", f, 1)), 3)
	// A reprint keeps its number.
	resp, body := e.do("POST", "/jobs/"+strconv.FormatInt(a[1], 10)+"/requeue", tokCli, nil)
	e.want(resp, body, 201)
	var rq Job
	json.Unmarshal(body, &rq)
	if rq.Counter != 2 {
		t.Errorf("requeued counter %d", rq.Counter)
	}
	// Previews do not use a number.
	before, _ := e.st.NextCounter("asset tag")
	resp, body = e.do("POST", "/preview", tokCli, map[string]any{"printer": "p1-a", "template": "asset tag", "fields": f})
	e.want(resp, body, 200)
	if after, _ := e.st.NextCounter("asset tag"); after != before {
		t.Error("preview used a number")
	}
}

func TestPreviewPNG(t *testing.T) {
	e := newEnv(t)
	resp, body := e.do("POST", "/preview", tokCli, map[string]any{"printer": "p1-a", "template": "classic", "fields": map[string]string{"qr": "x"}})
	e.want(resp, body, 200)
	if resp.Header.Get("Content-Type") != "image/png" || !bytes.HasPrefix(body, []byte("\x89PNG")) {
		t.Errorf("not a PNG: %q", resp.Header.Get("Content-Type"))
	}
	if jobs, _ := e.st.ListJobs("", "", 10); len(jobs) != 0 {
		t.Error("preview stored a job")
	}
	resp, _ = e.do("POST", "/preview", tokCli, map[string]any{"printer": "p1-a", "template": "classic", "fields": map[string]string{"qr": " "}})
	if resp.StatusCode != 400 {
		t.Errorf("empty preview: %d", resp.StatusCode)
	}
}

func TestSettings(t *testing.T) {
	e := newEnv(t)
	resp, body := e.do("GET", "/printers/p1-a/settings", tokCli, nil)
	e.want(resp, body, 200)
	var s p1.Settings
	json.Unmarshal(body, &s)
	if s.LabelWMM != 50 || s.LabelHMM != 60 {
		t.Errorf("defaults: %+v", s)
	}
	typ, _ := labeltypes.ByID("rect-40x30")
	set := labeltypes.Apply(typ, "landscape", p1.DefaultSettings())
	set.Connection, set.MAC, set.CloudToken, set.CloudURL = "cloud", "AA:BB", "secret-secret-secret-secret", "https://x"
	resp, body = e.do("PUT", "/printers/p1-a/settings", tokCli, set)
	e.want(resp, body, 200)
	resp, body = e.do("GET", "/printers/p1-a/settings", tokCli, nil)
	e.want(resp, body, 200)
	if strings.Contains(string(body), "secret-secret") || strings.Contains(string(body), "AA:BB") {
		t.Errorf("the desktop connection leaked into the server profile: %s", body)
	}
	json.Unmarshal(body, &s)
	if s.LabelType != "rect-40x30" || s.Orientation != "landscape" || s.LabelWMM != 40 {
		t.Errorf("stored: %+v", s)
	}
	resp, body = e.do("GET", "/printers/p1-b/settings", tokCli, nil)
	if resp.StatusCode != 200 || strings.Contains(string(body), "landscape") {
		t.Errorf("printer B profile changed: %s", body)
	}
	bad := set
	bad.Density = 99
	if resp, _ := e.do("PUT", "/printers/p1-a/settings", tokCli, bad); resp.StatusCode != 400 {
		t.Errorf("density 99: %d", resp.StatusCode)
	}
	bad = set
	bad.LabelWMM = 5000
	if resp, _ := e.do("PUT", "/printers/p1-a/settings", tokCli, bad); resp.StatusCode != 400 {
		t.Errorf("width 5000: %d", resp.StatusCode)
	}
	if resp, _ := e.do("PUT", "/printers/p1-a/settings", tokCli, `{"bogus":1}`); resp.StatusCode != 400 {
		t.Errorf("unknown key: %d", resp.StatusCode)
	}
	if resp, _ := e.do("PUT", "/printers/nope/settings", tokCli, set); resp.StatusCode != 404 {
		t.Errorf("unknown printer: %d", resp.StatusCode)
	}
	if resp, _ := e.do("GET", "/printers", tokCli, nil); resp.StatusCode != 200 {
		t.Errorf("printers: %d", resp.StatusCode)
	}
}

func TestBodyLimits(t *testing.T) {
	e := newEnv(t)
	big := `{"printer":"p1-a","template":"classic","fields":{"qr":"` + strings.Repeat("a", maxJobBody) + `"}}`
	if resp, _ := e.do("POST", "/jobs", tokCli, big); resp.StatusCode != 413 {
		t.Errorf("POST /jobs: %d, want 413", resp.StatusCode)
	}
	if resp, _ := e.do("POST", "/preview", tokCli, big); resp.StatusCode != 413 {
		t.Errorf("POST /preview: %d, want 413", resp.StatusCode)
	}
	if resp, _ := e.do("PUT", "/templates/x", tokCli, strings.Repeat(" ", maxJobBody+1)); resp.StatusCode != 413 {
		t.Errorf("PUT /templates: %d, want 413", resp.StatusCode)
	}
	id := e.post("p1-a", "classic", map[string]string{"qr": "x"}, 1)[0]
	e.next("p1-a", tokA)
	pad := `{"ok":true,"error":"` + strings.Repeat("a", maxSmallBody) + `"}`
	if resp, _ := e.do("POST", "/jobs/"+strconv.FormatInt(id, 10)+"/ack", tokA, pad); resp.StatusCode != 413 {
		t.Errorf("ack: %d, want 413", resp.StatusCode)
	}
	if resp, _ := e.do("PUT", "/printers/p1-a/settings", tokCli, pad); resp.StatusCode != 413 {
		t.Errorf("settings: %d, want 413", resp.StatusCode)
	}
}

func TestWebPageAndHeaders(t *testing.T) {
	e := newEnv(t)
	resp, body := e.do("GET", "/", "", nil)
	e.want(resp, body, 200)
	h := resp.Header
	csp := h.Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'self'", "frame-ancestors 'none'", "script-src 'self'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP %q lacks %q", csp, want)
		}
	}
	if strings.Contains(csp, "unsafe") {
		t.Errorf("CSP allows unsafe content: %s", csp)
	}
	if h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Referrer-Policy") == "" || h.Get("X-Frame-Options") != "DENY" {
		t.Errorf("headers: %v", h)
	}
	page := string(body)
	if strings.Contains(page, "onclick") || strings.Contains(page, "style=") {
		t.Error("the page has an inline handler or style")
	}
	for rest := page; ; {
		i := strings.Index(rest, "<script")
		if i < 0 {
			break
		}
		end := strings.Index(rest[i:], ">")
		if !strings.Contains(rest[i:i+end], "src=") {
			t.Error("inline <script>")
		}
		rest = rest[i+end:]
	}
	if !strings.Contains(page, `<script src="/app.js">`) {
		t.Error("no script tag")
	}
	for _, p := range []string{"/app.js", "/style.css", "/healthz", "/nope"} {
		resp, _ := e.do("GET", p, "", nil)
		if resp.Header.Get("X-Content-Type-Options") != "nosniff" || resp.Header.Get("Content-Security-Policy") == "" {
			t.Errorf("%s lacks security headers", p)
		}
	}
	if resp, _ := e.do("GET", "/app.js", "", nil); !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/javascript") {
		t.Errorf("app.js type %q", resp.Header.Get("Content-Type"))
	}
	if resp, _ := e.do("GET", "/nope", "", nil); resp.StatusCode != 404 {
		t.Errorf("unknown path: %d", resp.StatusCode)
	}
}

func TestPendingLimitAndRetention(t *testing.T) {
	e := newEnv(t)
	e.srv.cfg.MaxPendingJobs = 2
	e.post("p1-a", "classic", map[string]string{"qr": "1"}, 1)
	e.post("p1-a", "classic", map[string]string{"qr": "2"}, 1)
	resp, _ := e.do("POST", "/jobs", tokCli, map[string]any{"printer": "p1-a", "template": "classic", "fields": map[string]string{"qr": "3"}})
	if resp.StatusCode != 429 {
		t.Errorf("over the limit: %d", resp.StatusCode)
	}
	e.srv.cfg.MaxPendingJobs = 500
	id, _ := e.next("p1-a", tokA)
	e.ack(id, tokA, true)
	e.advance(31 * 24 * time.Hour)
	e.srv.Maintain()
	if _, err := e.st.GetJob(id); err != ErrNotFound {
		t.Errorf("old finished job kept: %v", err)
	}
}

func TestMigrationsReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.db")
	st, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	st.EnsurePrinter("p", []byte("{}"), time.Now())
	st.Close()
	st, err = OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.PrinterSettings("p"); err != nil {
		t.Errorf("data lost after reopening: %v", err)
	}
}

func TestParseConfig(t *testing.T) {
	good := map[string]string{
		"P1_PRINTER_TOKENS": "p1-a:" + tokA + ",p1-b:" + tokB,
		"P1_CLIENT_TOKENS":  "web:" + tokCli,
	}
	get := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	with := func(k, v string) map[string]string {
		m := map[string]string{}
		for a, b := range good {
			m[a] = b
		}
		m[k] = v
		return m
	}
	c, err := ParseConfig(get(good))
	if err != nil {
		t.Fatal(err)
	}
	if c.DataDir != "/data" || c.Addr != ":8080" || c.AckTimeout != 10*time.Minute || len(c.PrinterTokens) != 2 || c.PrinterTokens["p1-b"] != tokB {
		t.Errorf("defaults: %+v", c)
	}
	c, err = ParseConfig(get(with("P1_ACK_TIMEOUT_MIN", "3")))
	if err != nil || c.AckTimeout != 3*time.Minute {
		t.Errorf("ack timeout: %v %v", c.AckTimeout, err)
	}
	for name, m := range map[string]map[string]string{
		"no tokens":          {},
		"no printer tokens":  with("P1_PRINTER_TOKENS", ""),
		"no client tokens":   with("P1_CLIENT_TOKENS", ""),
		"short printer":      with("P1_PRINTER_TOKENS", "p1-a:short-token"),
		"short client":       with("P1_CLIENT_TOKENS", "web:"+tokCli[:23]),
		"no colon":           with("P1_PRINTER_TOKENS", "p1-a"+tokA),
		"bad id":             with("P1_PRINTER_TOKENS", "p 1:"+tokA),
		"duplicate id":       with("P1_PRINTER_TOKENS", "p:"+tokA+",p:"+tokB),
		"shared token":       with("P1_CLIENT_TOKENS", "web:"+tokA),
		"bad timeout":        with("P1_ACK_TIMEOUT_MIN", "0"),
		"bad domain":         with("P1_DOMAIN", "https://x.example"),
		"bad timezone":       with("P1_TIMEZONE", "Mars/Olympus"),
		"bad retention days": with("P1_RETENTION_DAYS", "x"),
	} {
		_, err := ParseConfig(get(m))
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		for _, tok := range []string{tokA, tokB, tokCli} {
			if strings.Contains(err.Error(), tok) {
				t.Errorf("%s: the error message contains a token: %v", name, err)
			}
		}
	}
	if _, err := ParseConfig(get(with("P1_TIMEZONE", "Europe/Zurich"))); err != nil {
		t.Errorf("timezone: %v", err)
	}
}

func TestLogDoesNotContainTokens(t *testing.T) {
	e := newEnv(t)
	var mu sync.Mutex
	var lines []string
	e.srv.Logf = func(f string, a ...any) {
		mu.Lock()
		lines = append(lines, f)
		for _, x := range a {
			if s, ok := x.(string); ok {
				lines = append(lines, s)
			}
		}
		mu.Unlock()
	}
	e.do("GET", "/jobs", tokCli, nil)
	e.do("GET", "/jobs", "bad-token-bad-token-bad-token-bad", nil)
	mu.Lock()
	defer mu.Unlock()
	all := strings.Join(lines, "\n")
	if all == "" {
		t.Fatal("nothing logged")
	}
	for _, tok := range []string{tokCli, "bad-token-bad-token-bad-token-bad"} {
		if strings.Contains(all, tok) {
			t.Error("a token was logged")
		}
	}
}
