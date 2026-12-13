package link

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"p1labelstudio/internal/p1"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time        { return c.t }
func (c *clock) sleep(d time.Duration) { c.t = c.t.Add(d) }

// fakeConn replays scripted reads (one entry per Read call, then timeouts) and records writes.
type fakeConn struct {
	clk      *clock
	reads    []any // []byte, or error
	writes   [][]byte
	writeErr error
	closed   bool
	readN    int
}

func (f *fakeConn) Read(p []byte, timeout time.Duration) (int, error) {
	f.readN++
	if len(f.reads) == 0 {
		f.clk.sleep(timeout)
		return 0, ErrTimeout
	}
	r := f.reads[0]
	f.reads = f.reads[1:]
	switch v := r.(type) {
	case error:
		return 0, v
	case []byte:
		return copy(p, v), nil
	}
	panic("bad script")
}
func (f *fakeConn) Write(p []byte) error {
	if f.writeErr != nil {
		return f.writeErr
	}
	f.writes = append(f.writes, append([]byte(nil), p...))
	return nil
}
func (f *fakeConn) Close() error { f.closed = true; return nil }

type rig struct {
	clk    *clock
	conns  []*fakeConn
	dials  int
	sleeps []time.Duration
	link   *Link
}

func newRig(conns ...*fakeConn) *rig {
	r := &rig{clk: &clock{t: time.Unix(1000, 0)}, conns: conns}
	for _, c := range conns {
		c.clk = r.clk
	}
	r.link = &Link{
		Now: r.clk.now,
		Sleep: func(d time.Duration) {
			r.sleeps = append(r.sleeps, d)
			r.clk.sleep(d)
		},
		Dial: func(p1.Settings) (Conn, error) {
			if r.dials >= len(r.conns) {
				return nil, errors.New("no more conns")
			}
			r.dials++
			return r.conns[r.dials-1], nil
		},
	}
	return r
}

func btSettings() p1.Settings {
	s := p1.DefaultSettings()
	s.Connection = "bluetooth"
	s.MAC = "AA:BB:CC:DD:EE:FF"
	return s
}

func TestPrintChunksAndPacing(t *testing.T) {
	c := &fakeConn{}
	r := newRig(c)
	job1 := bytes.Repeat([]byte{1}, 2500) // 1024 + 1024 + 452
	job2 := bytes.Repeat([]byte{2}, 1024) // exactly one chunk
	var prog [][2]int
	err := r.link.PrintJobs(btSettings(), [][]byte{job1, job2}, func(d, n int) { prog = append(prog, [2]int{d, n}) })
	if err != nil {
		t.Fatal(err)
	}
	var sizes []int
	for _, w := range c.writes {
		sizes = append(sizes, len(w))
	}
	want := []int{1024, 1024, 452, 1024}
	if len(sizes) != len(want) {
		t.Fatalf("chunks %v, want %v", sizes, want)
	}
	for i := range want {
		if sizes[i] != want[i] {
			t.Fatalf("chunks %v, want %v", sizes, want)
		}
	}
	if !bytes.Equal(bytes.Join(c.writes[:3], nil), job1) {
		t.Error("job1 bytes differ")
	}
	if len(prog) != 2 || prog[0] != [2]int{1, 2} || prog[1] != [2]int{2, 2} {
		t.Errorf("progress %v", prog)
	}
	if len(r.sleeps) != 2 || r.sleeps[0] != 400*time.Millisecond {
		t.Errorf("sleeps %v, want two of 400ms", r.sleeps)
	}
	// each job waits 0.3 s of status reads in 100 ms slices on the fake clock
	if got := r.clk.t.Sub(time.Unix(1000, 0)); got != 2*(300+400)*time.Millisecond {
		t.Errorf("elapsed %v", got)
	}
	if c.closed {
		t.Error("connection must stay open for reuse")
	}
}

func TestConnectionReusedByKey(t *testing.T) {
	c1, c2 := &fakeConn{}, &fakeConn{}
	r := newRig(c1, c2)
	s := btSettings()
	for i := 0; i < 2; i++ {
		if err := r.link.PrintJobs(s, [][]byte{{1}}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if r.dials != 1 || len(c1.writes) != 2 {
		t.Fatalf("dials %d writes %d", r.dials, len(c1.writes))
	}
	s.Channel = 2 // different key: reconnect
	if err := r.link.PrintJobs(s, [][]byte{{1}}, nil); err != nil {
		t.Fatal(err)
	}
	if r.dials != 2 || !c1.closed || len(c2.writes) != 1 {
		t.Fatalf("dials %d closed %v", r.dials, c1.closed)
	}
}

func TestStatusErrors(t *testing.T) {
	cases := []struct {
		reply []byte
		want  string
	}{
		{[]byte{0x01}, "Printer not ready: paper out"},
		{[]byte{0x03}, "Printer not ready: cover open, paper out"},
		{[]byte{0xAA, 0x01, 0x05}, "Printer not ready: low battery, paper out"},
	}
	for _, tc := range cases {
		c := &fakeConn{reads: []any{tc.reply}}
		r := newRig(c)
		err := r.link.PrintJobs(btSettings(), [][]byte{{1}}, nil)
		var pe *PrinterError
		if !errors.As(err, &pe) || err.Error() != tc.want {
			t.Errorf("%x: got %v want %q", tc.reply, err, tc.want)
		}
		if len(c.writes) != 0 {
			t.Errorf("%x: wrote despite error", tc.reply)
		}
		if r.dials != 1 || c.closed {
			t.Errorf("not-ready must not retry or close")
		}
	}
	// 0xAA mode reply alone is not an error
	c := &fakeConn{reads: []any{[]byte{0xAA, 0x01}}}
	if err := newRig(c).link.PrintJobs(btSettings(), [][]byte{{1}}, nil); err != nil {
		t.Errorf("mode reply: %v", err)
	}
}

func TestStatusOnSecondJobStopsPrinting(t *testing.T) {
	// first job: no status. second job: paper out.
	c := &fakeConn{}
	r := newRig(c)
	// script: 3 reads of 100 ms for job 1 time out; then data for job 2.
	c.reads = nil
	n := 0
	r.link.Dial = func(p1.Settings) (Conn, error) {
		return &scripted{fakeConn: c, onRead: func() any {
			n++
			if n == 4 {
				return []byte{0x01}
			}
			return nil
		}}, nil
	}
	var done int
	err := r.link.PrintJobs(btSettings(), [][]byte{{1}, {2}}, func(d, _ int) { done = d })
	if err == nil || !strings.Contains(err.Error(), "paper out") {
		t.Fatalf("err %v", err)
	}
	if done != 1 || len(c.writes) != 1 {
		t.Errorf("done %d writes %d", done, len(c.writes))
	}
}

type scripted struct {
	*fakeConn
	onRead func() any
}

func (s *scripted) Read(p []byte, timeout time.Duration) (int, error) {
	if v := s.onRead(); v != nil {
		return copy(p, v.([]byte)), nil
	}
	return s.fakeConn.Read(p, timeout)
}

func TestIOErrorRetriesOnce(t *testing.T) {
	bad := &fakeConn{writeErr: errors.New("broken pipe")}
	good := &fakeConn{}
	r := newRig(bad, good)
	if err := r.link.PrintJobs(btSettings(), [][]byte{{9}}, nil); err != nil {
		t.Fatal(err)
	}
	if !bad.closed || r.dials != 2 || len(good.writes) != 1 {
		t.Errorf("closed %v dials %d", bad.closed, r.dials)
	}

	b1 := &fakeConn{writeErr: errors.New("e1")}
	b2 := &fakeConn{writeErr: errors.New("e2")}
	err := newRig(b1, b2).link.PrintJobs(btSettings(), [][]byte{{9}}, nil)
	if err == nil || err.Error() != "Connection lost: e2" {
		t.Errorf("got %v", err)
	}
}

// failAfterConn fails every Write after the first n succeeded.
type failAfterConn struct {
	*fakeConn
	n int
}

func (f *failAfterConn) Write(p []byte) error {
	if len(f.writes) >= f.n {
		return errors.New("broken pipe")
	}
	return f.fakeConn.Write(p)
}

func TestRetryResumesFromFailedJob(t *testing.T) {
	bad := &fakeConn{}
	good := &fakeConn{}
	r := newRig(bad, good)
	r.conns[0] = bad
	conns := []Conn{&failAfterConn{fakeConn: bad, n: 2}, good}
	i := 0
	r.link.Dial = func(p1.Settings) (Conn, error) { c := conns[i]; i++; return c, nil }
	good.clk, bad.clk = r.clk, r.clk
	var prog [][2]int
	jobs := [][]byte{{1}, {2}, {3}, {4}}
	err := r.link.PrintJobs(btSettings(), jobs, func(d, n int) { prog = append(prog, [2]int{d, n}) })
	if err != nil {
		t.Fatal(err)
	}
	if len(bad.writes) != 2 || len(good.writes) != 2 || good.writes[0][0] != 3 || good.writes[1][0] != 4 {
		t.Errorf("bad %v good %v", bad.writes, good.writes)
	}
	if len(prog) != 4 || prog[3] != [2]int{4, 4} {
		t.Errorf("progress %v", prog)
	}
}

func TestReadIOErrorRetries(t *testing.T) {
	bad := &fakeConn{reads: []any{errors.New("wsa reset")}}
	good := &fakeConn{}
	r := newRig(bad, good)
	if err := r.link.PrintJobs(btSettings(), [][]byte{{9}}, nil); err != nil || r.dials != 2 {
		t.Fatalf("err %v dials %d", err, r.dials)
	}
}

func TestPeerClosedIsPrinterErrorAndNextPrintReconnects(t *testing.T) {
	c1 := &fakeConn{reads: []any{io.EOF}}
	c2 := &fakeConn{}
	r := newRig(c1, c2)
	err := r.link.PrintJobs(btSettings(), [][]byte{{1}}, nil)
	if err == nil || err.Error() != "Printer closed the connection" || r.dials != 1 {
		t.Fatalf("err %v dials %d", err, r.dials)
	}
	if err := r.link.PrintJobs(btSettings(), [][]byte{{1}}, nil); err != nil || r.dials != 2 {
		t.Fatalf("second print: %v dials %d", err, r.dials)
	}
}

func TestDialPrinterErrorNotRetried(t *testing.T) {
	r := newRig()
	r.link.Dial = func(p1.Settings) (Conn, error) { r.dials++; return nil, perr(nil, "Could not connect to x: boom") }
	err := r.link.PrintJobs(btSettings(), [][]byte{{1}}, nil)
	if err == nil || r.dials != 1 || !strings.HasPrefix(err.Error(), "Could not connect") {
		t.Fatalf("err %v dials %d", err, r.dials)
	}
}

func TestSerialReadSlice(t *testing.T) {
	var slices []time.Duration
	c := &sliceConn{fakeConn: &fakeConn{}, slices: &slices}
	r := newRig()
	c.clk = r.clk
	r.link.Dial = func(p1.Settings) (Conn, error) { return c, nil }
	s := p1.DefaultSettings()
	s.Connection = "com"
	if err := r.link.PrintJobs(s, [][]byte{{1}}, nil); err != nil {
		t.Fatal(err)
	}
	if len(slices) != 2 || slices[0] != 200*time.Millisecond { // 0.3 s in 0.2 s slices
		t.Errorf("slices %v", slices)
	}
}

type sliceConn struct {
	*fakeConn
	slices *[]time.Duration
}

func (s *sliceConn) Read(p []byte, d time.Duration) (int, error) {
	*s.slices = append(*s.slices, d)
	return s.fakeConn.Read(p, d)
}

// ---- BLE ----

type fakePeer struct {
	services []BLEService
	mtu      int
	notifyFn func([]byte)
	writes   [][]byte
	resp     []bool
	onWrite  func()
	notifErr error
	closed   bool
}

func (p *fakePeer) Services() ([]BLEService, error) { return p.services, nil }
func (p *fakePeer) MTU() int                        { return p.mtu }
func (p *fakePeer) StartNotify(c BLEChar, fn func([]byte)) error {
	p.notifyFn = fn
	return p.notifErr
}
func (p *fakePeer) Write(c BLEChar, d []byte, resp bool) error {
	p.writes = append(p.writes, append([]byte(nil), d...))
	p.resp = append(p.resp, resp)
	return nil
}
func (p *fakePeer) Close() error { p.closed = true; return nil }

func uartServices() []BLEService {
	return []BLEService{
		{UUID: "00001800-0000-1000-8000-00805f9b34fb", Chars: []BLEChar{{UUID: "00002a00-0000-1000-8000-00805f9b34fb", Write: true}}},
		{UUID: "0000ff00-0000-1000-8000-00805f9b34fb", Chars: []BLEChar{
			{UUID: "0000abcd-0000-1000-8000-00805f9b34fb", Write: true},
			{UUID: "0000ff02-0000-1000-8000-00805f9b34fb", WriteNoResp: true},
			{UUID: "0000ff01-0000-1000-8000-00805f9b34fb", Notify: true},
		}},
	}
}

func TestPickBLEChannels(t *testing.T) {
	w, n, noResp, err := PickBLEChannels(uartServices())
	if err != nil || w.UUID != "0000ff02-0000-1000-8000-00805f9b34fb" || !noResp || n == nil || n.UUID != "0000ff01-0000-1000-8000-00805f9b34fb" {
		t.Fatalf("%+v %+v %v %v", w, n, noResp, err)
	}
	// only standard services -> error
	_, _, _, err = PickBLEChannels(uartServices()[:1])
	if err == nil || err.Error() != "No writable Bluetooth LE channel found on this printer." {
		t.Errorf("err %v", err)
	}
	// unknown writer, no notifier, write with response
	w, n, noResp, err = PickBLEChannels([]BLEService{{UUID: "1234", Chars: []BLEChar{{UUID: "AAAA", Write: true}}}})
	if err != nil || n != nil || noResp || w.UUID != "AAAA" {
		t.Errorf("%+v %v %v %v", w, n, noResp, err)
	}
}

func TestBLEChunkSize(t *testing.T) {
	for mtu, want := range map[int]int{0: 20, 23: 20, 24: 21, 100: 97, 183: 180, 247: 180, 512: 180, 5: 20} {
		if got := BLEChunkSize(mtu); got != want {
			t.Errorf("mtu %d: %d want %d", mtu, got, want)
		}
	}
}

func bleRig(p *fakePeer) (*rig, *Link) {
	r := newRig()
	r.link.BLE = func(mac string, timeout time.Duration) (BLEPeer, error) {
		if timeout != 20*time.Second || mac != "AA:BB:CC:DD:EE:FF" {
			panic("bad connect args")
		}
		return p, nil
	}
	return r, r.link
}

func TestBLEPrintChunksAndPacing(t *testing.T) {
	p := &fakePeer{services: uartServices(), mtu: 247}
	r, l := bleRig(p)
	s := btSettings()
	s.Connection = "ble"
	job := bytes.Repeat([]byte{7}, 400) // 180 + 180 + 40
	var done int
	if err := l.PrintJobs(s, [][]byte{job}, func(d, _ int) { done = d }); err != nil {
		t.Fatal(err)
	}
	if len(p.writes) != 3 || len(p.writes[0]) != 180 || len(p.writes[2]) != 40 {
		t.Fatalf("writes %d", len(p.writes))
	}
	for _, resp := range p.resp {
		if resp {
			t.Error("write-without-response expected")
		}
	}
	// 300 ms, then 3 x 10 ms, then 500 ms
	want := []time.Duration{300 * time.Millisecond, 10 * time.Millisecond, 10 * time.Millisecond, 10 * time.Millisecond, 500 * time.Millisecond}
	if len(r.sleeps) != len(want) {
		t.Fatalf("sleeps %v", r.sleeps)
	}
	for i := range want {
		if r.sleeps[i] != want[i] {
			t.Fatalf("sleeps %v want %v", r.sleeps, want)
		}
	}
	if done != 1 || !p.closed {
		t.Errorf("done %d closed %v", done, p.closed)
	}
}

func TestBLEDefaultMTUChunk(t *testing.T) {
	p := &fakePeer{services: uartServices()} // mtu unknown -> 20-byte chunks
	_, l := bleRig(p)
	s := btSettings()
	s.Connection = "ble"
	if err := l.PrintJobs(s, [][]byte{make([]byte, 45)}, nil); err != nil {
		t.Fatal(err)
	}
	if len(p.writes) != 3 || len(p.writes[0]) != 20 || len(p.writes[2]) != 5 {
		t.Errorf("writes %d", len(p.writes))
	}
}

func TestBLEStatusFromNotification(t *testing.T) {
	p := &fakePeer{services: uartServices(), mtu: 247}
	r, l := bleRig(p)
	_ = r
	s := btSettings()
	s.Connection = "ble"
	// Printer reports paper out before the first job: deliver it from the connector.
	l.BLE = func(string, time.Duration) (BLEPeer, error) { return &notifyOnStart{fakePeer: p}, nil }
	err := l.PrintJobs(s, [][]byte{{1}}, nil)
	if err == nil || err.Error() != "Printer not ready: paper out" || len(p.writes) != 0 {
		t.Errorf("err %v writes %d", err, len(p.writes))
	}
	if !p.closed {
		t.Error("peer not closed")
	}
}

type notifyOnStart struct{ *fakePeer }

func (n *notifyOnStart) StartNotify(c BLEChar, fn func([]byte)) error {
	fn([]byte{0x01})
	return nil
}

func TestBLEErrors(t *testing.T) {
	s := btSettings()
	s.Connection = "ble"
	l := &Link{Sleep: func(time.Duration) {}, Now: time.Now}
	l.BLE = func(string, time.Duration) (BLEPeer, error) { return nil, errors.New("radio off") }
	if err := l.PrintJobs(s, [][]byte{{1}}, nil); err == nil || err.Error() != "Bluetooth LE error: radio off" {
		t.Errorf("got %v", err)
	}
	s.MAC = ""
	if err := l.PrintJobs(s, [][]byte{{1}}, nil); err == nil || !strings.HasPrefix(err.Error(), "Select the printer first") {
		t.Errorf("got %v", err)
	}
	// notification setup failure is ignored
	p := &fakePeer{services: uartServices(), notifErr: errors.New("no cccd")}
	_, l2 := bleRig(p)
	s.MAC = "AA:BB:CC:DD:EE:FF"
	if err := l2.PrintJobs(s, [][]byte{{1}}, nil); err != nil {
		t.Errorf("got %v", err)
	}
}
