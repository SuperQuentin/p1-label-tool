// Package link sends print jobs to the P1 printer. Port of PrinterLink from the
// original Python app (desktop/label_studio.py, removed after commit 3ca8fe5): one
// open connection reused across prints, a status read before every job, chunked
// writes, and one reconnect on a stale link.
//
// The transport sits behind the small Conn interface so the print logic is tested
// with a fake connection (see link_test.go). Real transports: RFCOMM sockets
// (rfcomm_windows.go), a COM port (serial.go) and BLE (ble.go, ble_windows.go).
package link

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"p1labelstudio/internal/p1"
)

// Timings and sizes copied from the Python app.
const (
	WriteChunk       = 1024                   // _write splits data in 1024-byte parts
	StatusWait       = 300 * time.Millisecond // _read_available(0.3) before each job
	PostJobSleep     = 400 * time.Millisecond // time.sleep(0.4) after each job
	SocketReadSlice  = 100 * time.Millisecond // sock.settimeout(0.1) in _read_available
	SerialReadSlice  = 200 * time.Millisecond // serial.Serial(..., timeout=0.2)
	WriteTimeout     = 20 * time.Second       // sock.settimeout(20) / serial write_timeout=20
	ConnectTimeout   = 15 * time.Second       // sock.settimeout(15) before connect
	SerialBaud       = 115200
	readChunk        = 64 // recv(64) / read(64)
	attemptsPerPrint = 2  // one reconnect on a stale link
)

// ErrTimeout is returned by Conn.Read when no data arrived within the timeout.
var ErrTimeout = errors.New("read timeout")

// Conn is a byte stream to the printer.
type Conn interface {
	// Write sends all of p, failing after WriteTimeout.
	Write(p []byte) error
	// Read reads up to len(p) bytes. It returns ErrTimeout when nothing arrived
	// within timeout, and io.EOF when the peer closed the connection.
	Read(p []byte, timeout time.Duration) (int, error)
	Close() error
}

// PrinterError is a user-facing error (Python's PrinterError). Any other error coming
// from a Conn counts as an I/O error (Python's OSError).
type PrinterError struct {
	Msg string
	Err error
}

func (e *PrinterError) Error() string { return e.Msg }
func (e *PrinterError) Unwrap() error { return e.Err }

func perr(err error, format string, a ...any) *PrinterError {
	return &PrinterError{Msg: fmt.Sprintf(format, a...), Err: err}
}

// Progress is called after each job is written: (done, total).
type Progress func(done, total int)

type key struct {
	connection, mac string
	channel         int
	comPort         string
}

// Link is one printer connection, reused across prints. Safe for concurrent use.
type Link struct {
	// Dial opens a connection for Bluetooth Classic or COM settings.
	Dial func(p1.Settings) (Conn, error)
	// BLE connects to a BLE peripheral (nil = platform default).
	BLE BLEConnector
	// Sleep and Now are injectable for tests.
	Sleep func(time.Duration)
	Now   func() time.Time

	mu   sync.Mutex
	conn Conn
	key  key
}

// New returns a Link using the real transports.
func New() *Link {
	return &Link{Dial: dial, BLE: defaultBLEConnector, Sleep: time.Sleep, Now: time.Now}
}

func dial(s p1.Settings) (Conn, error) {
	if s.Connection == "com" {
		return dialSerial(s.ComPort)
	}
	if s.MAC == "" {
		return nil, perr(nil, "Set the printer's Bluetooth address in Settings.")
	}
	c, err := dialRFCOMM(s.MAC, s.Channel, ConnectTimeout)
	if err != nil {
		return nil, perr(err, "Could not connect to %s: %v", s.MAC, err)
	}
	return c, nil
}

func (l *Link) sleep(d time.Duration) {
	if l.Sleep != nil {
		l.Sleep(d)
	} else {
		time.Sleep(d)
	}
}

func (l *Link) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

// open connects, or keeps the current connection when the settings key is unchanged.
func (l *Link) open(s p1.Settings) error {
	k := key{s.Connection, s.MAC, s.Channel, s.ComPort}
	if l.conn != nil && k == l.key {
		return nil
	}
	l.closeLocked()
	c, err := l.Dial(s)
	if err != nil {
		return err
	}
	l.conn, l.key = c, k
	return nil
}

// readAvailable collects whatever the printer sends during wait (_read_available).
func (l *Link) readAvailable(s p1.Settings, wait time.Duration) ([]byte, error) {
	slice := SocketReadSlice
	if s.Connection == "com" {
		slice = SerialReadSlice
	}
	end := l.now().Add(wait)
	var out []byte
	buf := make([]byte, readChunk)
	for l.now().Before(end) {
		n, err := l.conn.Read(buf, slice)
		switch {
		case err == nil:
			out = append(out, buf[:n]...)
		case errors.Is(err, ErrTimeout):
		case errors.Is(err, io.EOF):
			return out, perr(err, "Printer closed the connection")
		default:
			return out, err
		}
	}
	return out, nil
}

// write sends data in WriteChunk parts (_write).
func (l *Link) write(data []byte) error {
	for i := 0; i < len(data); i += WriteChunk {
		if err := l.conn.Write(data[i:min(i+WriteChunk, len(data))]); err != nil {
			return err
		}
	}
	return nil
}

// PrintJobs sends the jobs in order. For each job it reads the printer's status first
// and refuses to print when paper is out, the cover is open, or the battery is low.
// An I/O error closes the link and retries once, resuming from the job that failed:
// jobs already written completely are not sent again (Python restarted the batch).
func (l *Link) PrintJobs(s p1.Settings, jobs [][]byte, progress Progress) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if s.Connection == "ble" {
		l.closeLocked()
		return l.printBLE(s, jobs, progress)
	}
	done := 0 // jobs fully written so far, kept across the retry
	for attempt := 1; ; attempt++ {
		err := l.printOnce(s, jobs, &done, progress)
		if err == nil {
			return nil
		}
		var pe *PrinterError
		if errors.As(err, &pe) {
			if errors.Is(err, io.EOF) {
				// Python keeps the dead socket here, so every later print failed the
				// same way. Closing makes the next print reconnect.
				l.closeLocked()
			}
			return err
		}
		l.closeLocked()
		if attempt == attemptsPerPrint {
			return perr(err, "Connection lost: %v", err)
		}
	}
}

func (l *Link) printOnce(s p1.Settings, jobs [][]byte, done *int, progress Progress) error {
	if err := l.open(s); err != nil {
		return err
	}
	for _, job := range jobs[*done:] {
		status, err := l.readAvailable(s, StatusWait)
		if err != nil {
			return err
		}
		if errs := p1.DecodeStatus(status); len(errs) > 0 {
			return perr(nil, "Printer not ready: %s", strings.Join(errs, ", "))
		}
		if err := l.write(job); err != nil {
			return err
		}
		*done++
		if progress != nil {
			progress(*done, len(jobs))
		}
		l.sleep(PostJobSleep)
	}
	return nil
}

// Close drops the current connection.
func (l *Link) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closeLocked()
}

func (l *Link) closeLocked() {
	if l.conn != nil {
		_ = l.conn.Close()
	}
	l.conn, l.key = nil, key{}
}
