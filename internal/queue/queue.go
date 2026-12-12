// Package queue is the print queue: labels wait in order and one worker prints them, one
// job at a time, with the printer link. The queue can be paused (the label being printed
// is finished first) and pauses itself when the printer reports an error or the connection
// is lost; resuming continues with the label that failed, without printing again what was
// already printed. The printer and the clock are injected, so the queue is tested without
// hardware.
package queue

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"p1labelstudio/internal/link"
	"p1labelstudio/internal/p1"
)

// Status of a queue item.
type Status string

const (
	Pending  Status = "pending"
	Printing Status = "printing"
	Done     Status = "done"
	Failed   Status = "failed"
	Canceled Status = "canceled"
)

// maxItems bounds the queue.
const maxItems = 5000

// Printer is the print side of link.Link.
type Printer interface {
	PrintJobs(s p1.Settings, jobs [][]byte, progress link.Progress) error
}

// Result is passed to Spec.Finish when an item ends: printed completely (OK), or canceled.
type Result struct {
	OK        bool
	Canceled  bool
	Attempted bool   // the printer was asked to print it at least once
	Error     string // the last printer error, if any
	Printed   int    // jobs written
	Total     int    // jobs in the item (0 if they were never built)
}

// Spec describes what to add: the label and how to build its jobs.
type Spec struct {
	Label  string // what the queue shows
	Copies int    // labels in the item, for display
	// Prepare builds the jobs (one per printer call) when the item gets its turn, with the
	// settings of that moment. A failure marks the item failed without pausing the queue.
	Prepare func(s p1.Settings) ([][]byte, error)
	// OnJob runs after each job was written, with the number of jobs written so far.
	OnJob func(done, total int)
	// Finish runs once when the item is done or canceled.
	Finish func(r Result)
}

// ItemView is an item as the UI sees it.
type ItemView struct {
	ID     int    `json:"id"`
	Label  string `json:"label"`
	Copies int    `json:"copies"`
	Status Status `json:"status"`
	Error  string `json:"error"`
	Done   int    `json:"done"`  // jobs written
	Total  int    `json:"total"` // jobs of the item (0 until it is prepared)
	Added  string `json:"added"`
}

// Snapshot is the state of the queue.
type Snapshot struct {
	Seq         int        `json:"seq"` // grows with every change, so a stale snapshot can be dropped
	Items       []ItemView `json:"items"`
	Paused      bool       `json:"paused"`
	PauseReason string     `json:"pause_reason"` // the error that paused the queue, "" if paused by the user
	Printing    bool       `json:"printing"`     // an item is being printed
	Pending     int        `json:"pending"`      // items still to print (pending, printing or failed)
}

// Options configure New.
type Options struct {
	Printer  Printer
	Settings func() p1.Settings
	Now      func() time.Time // nil = time.Now
	Emit     func(Snapshot)   // called after every change, never with the queue locked
}

type item struct {
	id       int
	spec     Spec
	status   Status
	err      string
	jobs     [][]byte
	settings p1.Settings
	done     int
	attempt  bool
	fatal    bool // failed for good (its jobs could not be built)
	cancel   bool
	added    time.Time
}

// Queue is the print queue. Create it with New; it starts its worker at once.
type Queue struct {
	opt Options

	mu         sync.Mutex
	wake       *sync.Cond
	items      []*item
	nextID     int
	paused     bool
	autoPaused bool
	reason     string
	closed     bool
	seq        int
	changed    chan struct{}

	emitMu  sync.Mutex
	stopped chan struct{}
}

// New starts a queue and its worker.
func New(o Options) *Queue {
	if o.Now == nil {
		o.Now = time.Now
	}
	q := &Queue{opt: o, changed: make(chan struct{}), stopped: make(chan struct{})}
	q.wake = sync.NewCond(&q.mu)
	go q.work()
	return q
}

// Close stops the worker after the job it is printing (it waits a little for that).
func (q *Queue) Close() {
	q.mu.Lock()
	q.closed = true
	q.wake.Broadcast()
	q.mu.Unlock()
	select {
	case <-q.stopped:
	case <-time.After(2 * time.Second):
	}
}

// Add appends items and returns their ids.
func (q *Queue) Add(specs ...Spec) ([]int, error) {
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return nil, errors.New("The print queue is closed.")
	}
	if len(q.items)+len(specs) > maxItems {
		q.mu.Unlock()
		return nil, fmt.Errorf("The queue is full (%d labels). Clear the finished ones first.", maxItems)
	}
	ids := make([]int, len(specs))
	for i, sp := range specs {
		q.nextID++
		ids[i] = q.nextID
		q.items = append(q.items, &item{id: q.nextID, spec: sp, status: Pending, added: q.opt.Now()})
	}
	q.wake.Broadcast()
	q.mu.Unlock()
	q.notify()
	return ids, nil
}

// Pause stops after the job being printed. Items stay in the queue.
func (q *Queue) Pause() {
	q.mu.Lock()
	q.paused, q.autoPaused, q.reason = true, false, ""
	q.mu.Unlock()
	q.notify()
}

// Resume starts printing again, beginning with the label that failed, if any.
func (q *Queue) Resume() {
	q.mu.Lock()
	q.paused, q.autoPaused, q.reason = false, false, ""
	for _, it := range q.items {
		if it.status == Failed && !it.fatal {
			it.status, it.err = Pending, ""
		}
	}
	q.wake.Broadcast()
	q.mu.Unlock()
	q.notify()
}

// Cancel drops an item that has not finished. The item being printed stops after its
// current job.
func (q *Queue) Cancel(id int) error {
	q.mu.Lock()
	var it *item
	for _, x := range q.items {
		if x.id == id {
			it = x
		}
	}
	if it == nil {
		q.mu.Unlock()
		return fmt.Errorf("There is no queue item %d.", id)
	}
	var res *Result
	switch it.status {
	case Printing:
		it.cancel = true
	case Pending, Failed:
		wasFailed := it.status == Failed && !it.fatal
		it.status = Canceled
		r := q.resultLocked(it, Canceled)
		res = &r
		if wasFailed && q.autoPaused && !q.anyRetryableFailedLocked() {
			q.paused, q.autoPaused, q.reason = false, false, ""
			q.wake.Broadcast()
		}
	}
	q.mu.Unlock()
	q.notify()
	if res != nil && it.spec.Finish != nil {
		it.spec.Finish(*res)
	}
	return nil
}

// ClearDone removes the items that are finished: done, canceled or failed for good.
func (q *Queue) ClearDone() {
	q.mu.Lock()
	kept := q.items[:0]
	for _, it := range q.items {
		if it.status == Done || it.status == Canceled || (it.status == Failed && it.fatal) {
			continue
		}
		kept = append(kept, it)
	}
	for i := len(kept); i < len(q.items); i++ {
		q.items[i] = nil
	}
	q.items = kept
	q.mu.Unlock()
	q.notify()
}

// State returns the current state.
func (q *Queue) State() Snapshot {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.snapshotLocked()
}

// WaitIdle waits until nothing is printing and nothing is waiting to be printed (or the
// queue is paused with nothing printing). It reports whether that happened within d.
func (q *Queue) WaitIdle(d time.Duration) bool {
	deadline := time.After(d)
	for {
		q.mu.Lock()
		if q.idleLocked() {
			q.mu.Unlock()
			return true
		}
		ch := q.changed
		q.mu.Unlock()
		select {
		case <-ch:
		case <-deadline:
			return false
		}
	}
}

func (q *Queue) idleLocked() bool {
	for _, it := range q.items {
		switch it.status {
		case Printing:
			return false
		case Pending:
			if !q.paused {
				return false
			}
		}
	}
	return true
}

func (q *Queue) anyRetryableFailedLocked() bool {
	for _, it := range q.items {
		if it.status == Failed && !it.fatal {
			return true
		}
	}
	return false
}

func (q *Queue) resultLocked(it *item, final Status) Result {
	return Result{Canceled: final == Canceled, OK: final == Done, Attempted: it.attempt,
		Error: it.err, Printed: it.done, Total: len(it.jobs)}
}

func (q *Queue) snapshotLocked() Snapshot {
	s := Snapshot{Seq: q.seq, Items: make([]ItemView, 0, len(q.items)), Paused: q.paused, PauseReason: q.reason}
	for _, it := range q.items {
		s.Items = append(s.Items, ItemView{ID: it.id, Label: it.spec.Label, Copies: it.spec.Copies, Status: it.status,
			Error: it.err, Done: it.done, Total: len(it.jobs), Added: it.added.Format("15:04:05")})
		switch it.status {
		case Printing:
			s.Printing = true
			s.Pending++
		case Pending:
			s.Pending++
		case Failed:
			if !it.fatal {
				s.Pending++
			}
		}
	}
	return s
}

// notify wakes the waiters and tells the UI.
func (q *Queue) notify() {
	q.mu.Lock()
	q.seq++
	snap := q.snapshotLocked()
	ch := q.changed
	q.changed = make(chan struct{})
	q.mu.Unlock()
	close(ch)
	if q.opt.Emit != nil {
		q.emitMu.Lock()
		q.opt.Emit(snap)
		q.emitMu.Unlock()
	}
}

func (q *Queue) nextLocked() *item {
	for _, it := range q.items {
		if it.status == Pending {
			return it
		}
	}
	return nil
}

func (q *Queue) work() {
	defer close(q.stopped)
	for {
		q.mu.Lock()
		var it *item
		for {
			if q.closed {
				q.mu.Unlock()
				return
			}
			if !q.paused {
				if it = q.nextLocked(); it != nil {
					break
				}
			}
			q.wake.Wait()
		}
		it.status = Printing
		q.mu.Unlock()
		q.notify()
		q.process(it)
	}
}

// finish ends an item the worker was printing: its owner is told first, and only then does the
// item show its final status, so that "idle" also means that every record was made.
func (q *Queue) finish(it *item, final Status) {
	q.mu.Lock()
	r := q.resultLocked(it, final)
	q.mu.Unlock()
	if it.spec.Finish != nil {
		it.spec.Finish(r)
	}
	q.mu.Lock()
	it.status = final
	q.mu.Unlock()
	q.notify()
}

// process prints the jobs of the item one by one, from the first one not written yet.
func (q *Queue) process(it *item) {
	if it.jobs == nil {
		s := q.opt.Settings()
		jobs, err := prepare(it.spec.Prepare, s)
		if err == nil && len(jobs) == 0 {
			err = errors.New("There is nothing to print.")
		}
		q.mu.Lock()
		if err != nil {
			it.err, it.fatal = err.Error(), true
			q.mu.Unlock()
			q.finish(it, Failed)
			return
		}
		it.jobs, it.settings = jobs, s
		q.mu.Unlock()
		q.notify()
	}
	for {
		q.mu.Lock()
		switch {
		case it.cancel:
			q.mu.Unlock()
			q.finish(it, Canceled)
			return
		case it.done >= len(it.jobs):
			it.err = ""
			q.mu.Unlock()
			q.finish(it, Done)
			return
		case q.paused || q.closed: // the label in progress is finished: wait here
			it.status = Pending
			q.mu.Unlock()
			q.notify()
			return
		}
		job, s := it.jobs[it.done], it.settings
		it.attempt = true
		q.mu.Unlock()

		err := q.print(s, job)

		q.mu.Lock()
		if err != nil {
			it.status, it.err = Failed, err.Error()
			q.paused, q.autoPaused, q.reason = true, true, err.Error()
			q.mu.Unlock()
			q.notify()
			return
		}
		it.done++
		done, total := it.done, len(it.jobs)
		q.mu.Unlock()
		if it.spec.OnJob != nil {
			it.spec.OnJob(done, total)
		}
		q.notify()
	}
}

func prepare(f func(p1.Settings) ([][]byte, error), s p1.Settings) (jobs [][]byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("Unexpected error: %v", r)
		}
	}()
	if f == nil {
		return nil, errors.New("There is nothing to print.")
	}
	return f(s)
}

// print writes one job; the printer's own messages are kept, anything else is labelled.
func (q *Queue) print(s p1.Settings, job []byte) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("Unexpected error: %v", r)
		}
	}()
	err = q.opt.Printer.PrintJobs(s, [][]byte{job}, func(int, int) {})
	var pe *link.PrinterError
	if err != nil && !errors.As(err, &pe) {
		err = errors.New("Unexpected error: " + err.Error())
	}
	return err
}
