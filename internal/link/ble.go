package link

import (
	"strings"
	"sync"
	"time"

	"p1labelstudio/internal/p1"
)

// Generic BLE "UART" channels used by these printers (from TiMini-Print's
// devices/bluetooth_channels.py). ToPrint TSPL over BLE: 180-byte chunks, 10 ms apart.
var bleWriters = setOf(
	"0000ae01-0000-1000-8000-00805f9b34fb", "0000ae3b-0000-1000-8000-00805f9b34fb",
	"0000ae81-0000-1000-8000-00805f9b34fb", "0000ff02-0000-1000-8000-00805f9b34fb",
	"0000ff02-c243-40b9-ac41-a10ba3ad5d1a", "0000ab01-0000-1000-8000-00805f9b34fb",
	"49535343-8841-43f4-a8d4-ecbe34729bb3",
)

var bleReaders = setOf(
	"0000ae02-0000-1000-8000-00805f9b34fb", "0000ff01-0000-1000-8000-00805f9b34fb",
	"0000ff01-c243-40b9-ac41-a10ba3ad5d1a", "0000ff03-0000-1000-8000-00805f9b34fb",
	"0000ff03-c243-40b9-ac41-a10ba3ad5d1a", "0000ae04-0000-1000-8000-00805f9b34fb",
	"0000ae3c-0000-1000-8000-00805f9b34fb", "0000ab03-0000-1000-8000-00805f9b34fb",
	"49535343-1e4d-4bd9-ba61-23c647249616",
)

var stdServices = []string{"00001800-", "00001801-", "0000180a-", "0000180f-"}

func setOf(v ...string) map[string]bool {
	m := make(map[string]bool, len(v))
	for _, s := range v {
		m[s] = true
	}
	return m
}

// BLE timings and sizes copied from _ble_print.
const (
	BLEConnectTimeout = 20 * time.Second
	BLEMaxChunk       = 180
	BLEMinChunk       = 20
	BLEDefaultMTU     = 23
	BLEChunkGap       = 10 * time.Millisecond
	BLEStatusWait     = 300 * time.Millisecond // sleep before reading notifications
	BLEPostJobSleep   = 500 * time.Millisecond
)

// BLEChar is one GATT characteristic with the properties pick_ble_channels looks at.
// UUIDs are lowercase 128-bit strings ("0000ff02-0000-1000-8000-00805f9b34fb").
type BLEChar struct {
	Service, UUID string
	Write         bool // "write"
	WriteNoResp   bool // "write-without-response"
	Notify        bool // "notify"
	Indicate      bool // "indicate"
}

// BLEService is a GATT service and its characteristics.
type BLEService struct {
	UUID  string
	Chars []BLEChar
}

// BLEPeer is a connected BLE peripheral (bleak's BleakClient).
type BLEPeer interface {
	Services() ([]BLEService, error)
	// MTU is the negotiated ATT MTU, 0 when unknown (Python: mtu_size or 23).
	MTU() int
	StartNotify(c BLEChar, fn func([]byte)) error
	// Write writes one chunk; withResponse selects write-with-response.
	Write(c BLEChar, data []byte, withResponse bool) error
	Close() error
}

// BLEConnector connects to the peripheral with the given MAC (BleakClient(mac, timeout=20)).
type BLEConnector func(mac string, timeout time.Duration) (BLEPeer, error)

// PickBLEChannels returns the write characteristic, the notify characteristic (nil if
// none) and whether to write without response. Known printer channels win, otherwise
// the first writable/notifiable one outside the standard GATT services is used.
func PickBLEChannels(services []BLEService) (w BLEChar, n *BLEChar, noResp bool, err error) {
	type cand struct {
		unknown bool
		c       BLEChar
	}
	var writers, notifiers []cand
	for _, svc := range services {
		skip := false
		for _, p := range stdServices {
			if strings.HasPrefix(strings.ToLower(svc.UUID), p) {
				skip = true
			}
		}
		if skip {
			continue
		}
		for _, ch := range svc.Chars {
			ch.Service = svc.UUID
			uid := strings.ToLower(ch.UUID)
			if ch.Write || ch.WriteNoResp {
				writers = append(writers, cand{!bleWriters[uid], ch})
			}
			if ch.Notify || ch.Indicate {
				notifiers = append(notifiers, cand{!bleReaders[uid], ch})
			}
		}
	}
	if len(writers) == 0 {
		return w, nil, false, perr(nil, "No writable Bluetooth LE channel found on this printer.")
	}
	best := func(cs []cand) BLEChar { // stable: known channels first, discovery order kept
		for _, c := range cs {
			if !c.unknown {
				return c.c
			}
		}
		return cs[0].c
	}
	w = best(writers)
	if len(notifiers) > 0 {
		nc := best(notifiers)
		n = &nc
	}
	return w, n, w.WriteNoResp, nil
}

// BLEChunkSize is max(20, min(180, mtu-3)) with the default MTU 23 when unknown.
func BLEChunkSize(mtu int) int {
	if mtu == 0 {
		mtu = BLEDefaultMTU
	}
	return max(BLEMinChunk, min(BLEMaxChunk, mtu-3))
}

type notifyBuf struct {
	mu sync.Mutex
	b  []byte
}

func (n *notifyBuf) add(d []byte) {
	n.mu.Lock()
	n.b = append(n.b, d...)
	n.mu.Unlock()
}

func (n *notifyBuf) take() []byte {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := n.b
	n.b = nil
	return out
}

func (l *Link) printBLE(s p1.Settings, jobs [][]byte, progress Progress) (err error) {
	if l.BLE == nil {
		return perr(nil, "Bluetooth LE is not available in this build")
	}
	if s.MAC == "" {
		return perr(nil, "Select the printer first (Printer & label > Scan...).")
	}
	defer func() {
		if err != nil {
			if _, ok := err.(*PrinterError); !ok {
				err = perr(err, "Bluetooth LE error: %v", err)
			}
		}
	}()
	peer, err := l.BLE(s.MAC, BLEConnectTimeout)
	if err != nil {
		return err
	}
	defer peer.Close()
	services, err := peer.Services()
	if err != nil {
		return err
	}
	writer, notifier, noResp, err := PickBLEChannels(services)
	if err != nil {
		return err
	}
	var received notifyBuf
	if notifier != nil {
		if err := peer.StartNotify(*notifier, received.add); err != nil {
			notifier = nil // status is optional
		}
	}
	chunk := BLEChunkSize(peer.MTU())
	for i, job := range jobs {
		l.sleep(BLEStatusWait)
		if errs := p1.DecodeStatus(received.take()); len(errs) > 0 {
			return perr(nil, "Printer not ready: %s", strings.Join(errs, ", "))
		}
		for off := 0; off < len(job); off += chunk {
			if err := peer.Write(writer, job[off:min(off+chunk, len(job))], !noResp); err != nil {
				return err
			}
			l.sleep(BLEChunkGap)
		}
		if progress != nil {
			progress(i+1, len(jobs))
		}
		l.sleep(BLEPostJobSleep)
	}
	return nil
}
