//go:build !windows

package scan

import (
	"context"
	"strings"
	"sync"
	"time"

	"go.bug.st/serial"
	"tinygo.org/x/bluetooth"
)

// No PowerShell off Windows: the Scanner then skips the paired-device query.
var platformPowerShell func(context.Context, string) (string, error)

// listComPorts lists the serial ports of the system (Linux: /dev/ttyUSB*, ttyACM*, rfcomm*;
// macOS: /dev/cu.* and /dev/tty.*), without the macOS Bluetooth "incoming" pseudo port.
func listComPorts() ([]ComPort, error) {
	names, err := serial.GetPortsList()
	if err != nil {
		return nil, err
	}
	var out []ComPort
	for _, n := range names {
		if strings.Contains(n, "Bluetooth-Incoming-Port") {
			continue
		}
		out = append(out, ComPort{Device: n})
	}
	return out, nil
}

var bleOnce sync.Once
var bleErr error

// scanBLENearby lists named BLE devices seen during d, like the Windows scanner. The
// address is a MAC on Linux and a CoreBluetooth UUID on macOS. Bluetooth off, no adapter
// or missing permission gives an empty list.
func scanBLENearby(d time.Duration) []FoundPrinter {
	bleOnce.Do(func() { bleErr = bluetooth.DefaultAdapter.Enable() })
	if bleErr != nil {
		return nil
	}
	ad := bluetooth.DefaultAdapter
	var mu sync.Mutex
	names := map[string]string{}
	var order []string
	timer := time.AfterFunc(d, func() { _ = ad.StopScan() })
	defer timer.Stop()
	err := ad.Scan(func(_ *bluetooth.Adapter, r bluetooth.ScanResult) {
		addr := strings.ToUpper(r.Address.String())
		mu.Lock()
		defer mu.Unlock()
		if _, seen := names[addr]; !seen {
			order = append(order, addr)
			names[addr] = ""
		}
		if n := r.LocalName(); n != "" {
			names[addr] = n
		}
	})
	if err != nil {
		return nil
	}
	mu.Lock()
	defer mu.Unlock()
	var out []FoundPrinter
	for _, a := range order {
		if names[a] != "" {
			out = append(out, FoundPrinter{Name: names[a], MAC: a, Kind: "BLE"})
		}
	}
	return out
}
