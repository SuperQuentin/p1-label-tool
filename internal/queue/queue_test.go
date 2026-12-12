package queue

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"p1labelstudio/internal/link"
	"p1labelstudio/internal/p1"
)

type fakePrinter struct {
	mu    sync.Mutex
	jobs  []string
	calls int
	// fail decides, for the call number n (1-based) and the job, whether it fails.
	fail func(n int, job string) error
	// gate, if set, is read before every job is written: the test releases jobs one by one.
	gate    chan struct{}
	started chan string
}

func (p *fakePrinter) PrintJobs(_ p1.Settings, jobs [][]byte, progress link.Progress) error {
	p.mu.Lock()
	p.calls++
	n, gate, started := p.calls, p.gate, p.started
	p.mu.Unlock()
	if started != nil {
		started <- string(jobs[0])
	}
	if gate != nil {
		<-gate
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fail != nil {
		if err := p.fail(n, string(jobs[0])); err != nil {
			return err
		}
	}
	for i, j := range jobs {
		p.jobs = append(p.jobs, string(j))
		progress(i+1, len(jobs))
	}
	return nil
}

func (p *fakePrinter) printed() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.jobs...)
}

func jobsOf(names ...string) func(p1.Settings) ([][]byte, error) {
	return func(p1.Settings) ([][]byte, error) {
		out := make([][]byte, len(names))
		for i, n := range names {
			out[i] = []byte(n)
		}
		return out, nil
	}
}

type recorder struct {
	mu      sync.Mutex
	results map[string]Result
	onJob   map[string][]int
	snaps   []Snapshot
}

func newRecorder() *recorder {
	return &recorder{results: map[string]Result{}, onJob: map[string][]int{}}
}

func (r *recorder) spec(label string, names ...string) Spec {
	return Spec{Label: label, Copies: 1, Prepare: jobsOf(names...),
		OnJob: func(done, total int) {
			r.mu.Lock()
			r.onJob[label] = append(r.onJob[label], done)
			r.mu.Unlock()
		},
		Finish: func(res Result) {
			r.mu.Lock()
			r.results[label] = res
			r.mu.Unlock()
		}}
}

func (r *recorder) result(label string) (Result, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	res, ok := r.results[label]
	return res, ok
}

func newQueue(p Printer, r *recorder) *Queue {
	return New(Options{Printer: p, Settings: p1.DefaultSettings,
		Now:  func() time.Time { return time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC) },
		Emit: func(s Snapshot) { r.mu.Lock(); r.snaps = append(r.snaps, s); r.mu.Unlock() }})
}

func wait(t *testing.T, q *Queue) {
	t.Helper()
	if !q.WaitIdle(5 * time.Second) {
		t.Fatalf("queue not idle: %+v", q.State())
	}
}

func statuses(q *Queue) []Status {
	var out []Status
	for _, it := range q.State().Items {
		out = append(out, it.Status)
	}
	return out
}

func TestPrintsInOrder(t *testing.T) {
	p, r := &fakePrinter{}, newRecorder()
	q := newQueue(p, r)
	defer q.Close()
	if _, err := q.Add(r.spec("a", "a1", "a2"), r.spec("b", "b1"), r.spec("c", "c1")); err != nil {
		t.Fatal(err)
	}
	wait(t, q)
	got := p.printed()
	want := []string{"a1", "a2", "b1", "c1"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("printed %v, want %v", got, want)
	}
	for _, l := range []string{"a", "b", "c"} {
		if res, ok := r.result(l); !ok || !res.OK || res.Printed != res.Total {
			t.Errorf("%s: %+v", l, res)
		}
	}
	if fmt.Sprint(r.onJob["a"]) != "[1 2]" {
		t.Errorf("OnJob calls %v", r.onJob["a"])
	}
	st := q.State()
	if st.Printing || st.Pending != 0 || st.Paused || st.Items[0].Added != "10:00:00" || st.Items[0].Done != 2 || st.Items[0].Total != 2 {
		t.Errorf("state %+v", st)
	}
	r.mu.Lock()
	last := r.snaps[len(r.snaps)-1]
	for i := 1; i < len(r.snaps); i++ {
		if r.snaps[i].Seq <= r.snaps[i-1].Seq {
			t.Errorf("seq not increasing: %d then %d", r.snaps[i-1].Seq, r.snaps[i].Seq)
		}
	}
	r.mu.Unlock()
	if last.Pending != 0 {
		t.Errorf("last emitted snapshot %+v", last)
	}
	q.ClearDone()
	if len(q.State().Items) != 0 {
		t.Error("ClearDone left items")
	}
}

func TestPauseFinishesCurrentJobThenResume(t *testing.T) {
	p := &fakePrinter{gate: make(chan struct{}), started: make(chan string, 10)}
	r := newRecorder()
	q := newQueue(p, r)
	defer q.Close()
	q.Add(r.spec("a", "a1", "a2"), r.spec("b", "b1"))
	if first := <-p.started; first != "a1" {
		t.Fatalf("first job %q", first)
	}
	q.Pause() // a1 is being printed
	p.gate <- struct{}{}
	wait(t, q)
	if got := p.printed(); fmt.Sprint(got) != "[a1]" {
		t.Fatalf("after pause printed %v", got)
	}
	st := q.State()
	if !st.Paused || st.PauseReason != "" || st.Items[0].Status != Pending || st.Items[0].Done != 1 || st.Items[1].Status != Pending {
		t.Fatalf("state %+v", st)
	}
	q.Resume()
	for i := 0; i < 2; i++ {
		<-p.started
		p.gate <- struct{}{}
	}
	wait(t, q)
	if got := p.printed(); fmt.Sprint(got) != "[a1 a2 b1]" {
		t.Errorf("printed %v", got)
	}
	if fmt.Sprint(statuses(q)) != "[done done]" {
		t.Errorf("statuses %v", statuses(q))
	}
}

func TestCancel(t *testing.T) {
	p := &fakePrinter{gate: make(chan struct{}), started: make(chan string, 10)}
	r := newRecorder()
	q := newQueue(p, r)
	defer q.Close()
	ids, _ := q.Add(r.spec("a", "a1", "a2", "a3"), r.spec("b", "b1"), r.spec("c", "c1"))
	<-p.started
	if err := q.Cancel(ids[1]); err != nil { // pending: dropped at once
		t.Fatal(err)
	}
	if res, ok := r.result("b"); !ok || !res.Canceled || res.Attempted {
		t.Errorf("b: %+v", res)
	}
	if err := q.Cancel(ids[0]); err != nil { // printing: stops after the current job
		t.Fatal(err)
	}
	p.gate <- struct{}{}
	<-p.started // c1
	p.gate <- struct{}{}
	wait(t, q)
	if got := p.printed(); fmt.Sprint(got) != "[a1 c1]" {
		t.Errorf("printed %v", got)
	}
	if res, _ := r.result("a"); !res.Canceled || res.Printed != 1 || res.Total != 3 || !res.Attempted {
		t.Errorf("a: %+v", res)
	}
	if fmt.Sprint(statuses(q)) != "[canceled canceled done]" {
		t.Errorf("statuses %v", statuses(q))
	}
	if err := q.Cancel(999); err == nil {
		t.Error("unknown id accepted")
	}
	q.ClearDone()
	if len(q.State().Items) != 0 {
		t.Error("canceled items not cleared")
	}
}

func TestPrinterErrorPausesAndResumeContinuesFromFailedLabel(t *testing.T) {
	failures := 2
	p := &fakePrinter{fail: func(n int, job string) error {
		if job == "a2" && failures > 0 {
			failures--
			return &link.PrinterError{Msg: "Printer not ready: paper out"}
		}
		return nil
	}}
	r := newRecorder()
	q := newQueue(p, r)
	defer q.Close()
	q.Add(r.spec("a", "a1", "a2", "a3"), r.spec("b", "b1"))
	wait(t, q)
	st := q.State()
	if !st.Paused || st.PauseReason != "Printer not ready: paper out" || st.Items[0].Status != Failed ||
		st.Items[0].Error != "Printer not ready: paper out" || st.Items[0].Done != 1 || st.Items[1].Status != Pending {
		t.Fatalf("state %+v", st)
	}
	if st.Pending != 2 || st.Printing {
		t.Errorf("counts %+v", st)
	}
	if fmt.Sprint(p.printed()) != "[a1]" {
		t.Fatalf("printed %v", p.printed())
	}
	if _, done := r.result("a"); done {
		t.Error("a failed label must not be finished")
	}
	q.Resume() // fails again: pauses again, still nothing printed twice
	wait(t, q)
	if st := q.State(); !st.Paused || st.Items[0].Status != Failed || st.Items[0].Done != 1 {
		t.Fatalf("second failure: %+v", st)
	}
	q.Resume()
	wait(t, q)
	if got := p.printed(); fmt.Sprint(got) != "[a1 a2 a3 b1]" {
		t.Errorf("printed %v", got)
	}
	if fmt.Sprint(r.onJob["a"]) != "[1 2 3]" {
		t.Errorf("OnJob %v", r.onJob["a"])
	}
	if res, _ := r.result("a"); !res.OK {
		t.Errorf("a: %+v", res)
	}
}

func TestCancelFailedItemUnpausesTheQueue(t *testing.T) {
	p := &fakePrinter{fail: func(n int, job string) error {
		if job == "a1" {
			return errors.New("boom") // not a PrinterError
		}
		return nil
	}}
	r := newRecorder()
	q := newQueue(p, r)
	defer q.Close()
	ids, _ := q.Add(r.spec("a", "a1"), r.spec("b", "b1"))
	wait(t, q)
	st := q.State()
	if !st.Paused || st.PauseReason != "Unexpected error: boom" {
		t.Fatalf("state %+v", st)
	}
	q.Cancel(ids[0])
	wait(t, q)
	if res, _ := r.result("a"); !res.Canceled || !res.Attempted || res.Error != "Unexpected error: boom" || res.Printed != 0 {
		t.Errorf("a: %+v", res)
	}
	if fmt.Sprint(p.printed()) != "[b1]" || q.State().Paused {
		t.Errorf("printed %v state %+v", p.printed(), q.State())
	}
}

func TestUserPauseIsKeptWhenAFailedItemIsCanceled(t *testing.T) {
	p := &fakePrinter{fail: func(int, string) error { return errors.New("x") }}
	r := newRecorder()
	q := newQueue(p, r)
	defer q.Close()
	ids, _ := q.Add(r.spec("a", "a1"))
	wait(t, q)
	q.Pause() // the user pauses too
	q.Cancel(ids[0])
	if !q.State().Paused {
		t.Error("a pause chosen by the user was lifted")
	}
}

func TestPrepareFailureDoesNotPause(t *testing.T) {
	p, r := &fakePrinter{}, newRecorder()
	q := newQueue(p, r)
	defer q.Close()
	bad := r.spec("bad")
	bad.Prepare = func(p1.Settings) ([][]byte, error) { return nil, errors.New("template gone") }
	panicky := r.spec("panic")
	panicky.Prepare = func(p1.Settings) ([][]byte, error) { panic("oops") }
	q.Add(bad, panicky, r.spec("ok", "o1"))
	wait(t, q)
	st := q.State()
	if st.Paused || fmt.Sprint(statuses(q)) != "[failed failed done]" || st.Items[0].Error != "template gone" ||
		st.Items[1].Error != "Unexpected error: oops" {
		t.Fatalf("state %+v", st)
	}
	if st.Pending != 0 {
		t.Errorf("a dead item counts as pending: %+v", st)
	}
	if res, ok := r.result("bad"); !ok || res.OK || res.Attempted || res.Error != "template gone" {
		t.Errorf("bad: %+v", res)
	}
	q.ClearDone()
	if len(q.State().Items) != 0 {
		t.Errorf("items left: %+v", q.State().Items)
	}
}

func TestPreparedWithSettingsOfItsTurn(t *testing.T) {
	cur := p1.DefaultSettings()
	var seen []float64
	p := &fakePrinter{}
	q := New(Options{Printer: p, Settings: func() p1.Settings { return cur }})
	defer q.Close()
	q.Pause()
	q.Add(Spec{Label: "x", Prepare: func(s p1.Settings) ([][]byte, error) {
		seen = append(seen, s.LabelWMM)
		return [][]byte{[]byte("x")}, nil
	}})
	cur.LabelWMM = 33
	q.Resume()
	wait(t, q)
	if len(seen) != 1 || seen[0] != 33 {
		t.Errorf("prepared with %v", seen)
	}
}

func TestConcurrentUse(t *testing.T) {
	p, r := &fakePrinter{}, newRecorder()
	q := newQueue(p, r)
	defer q.Close()
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				ids, err := q.Add(r.spec(fmt.Sprintf("l%d-%d", g, i), fmt.Sprintf("j%d-%d", g, i)))
				if err != nil {
					t.Error(err)
					return
				}
				_ = q.State()
				if i%3 == 0 {
					q.Pause()
					q.Resume()
				}
				if i%5 == 4 {
					q.Cancel(ids[0])
				}
				q.ClearDone()
			}
		}(g)
	}
	wg.Wait()
	q.Resume()
	wait(t, q)
	seen := map[string]bool{}
	for _, j := range p.printed() {
		if seen[j] {
			t.Errorf("job %s printed twice", j)
		}
		seen[j] = true
	}
}

func TestClosedQueueRefusesItems(t *testing.T) {
	q := newQueue(&fakePrinter{}, newRecorder())
	q.Close()
	if _, err := q.Add(Spec{Label: "x", Prepare: jobsOf("x")}); err == nil {
		t.Error("Add after Close accepted")
	}
}
