package scan

import (
	"context"
	"sort"
	"strings"
	"time"

	"p1labelstudio/internal/link"
)

// PSScript is the PowerShell query of scan_printers, word for word. There is no
// -Class filter: a printer with "driver unavailable" is not in the Bluetooth class.
const PSScript = "Get-PnpDevice -ErrorAction SilentlyContinue | " +
	"Where-Object { $_.InstanceId -like 'BTH*' } | " +
	"Select-Object FriendlyName,InstanceId,Status | ConvertTo-Json -Compress"

// PSUTF8 is prepended to PSScript when it is run. PowerShell otherwise writes a pipe in
// the console's OEM code page, which turns accented device names into mojibake (Python
// decoded with the ANSI page and had the same problem). Output is then read as UTF-8.
const PSUTF8 = "[Console]::OutputEncoding = [System.Text.Encoding]::UTF8; "

// Timeouts from the Python app.
const (
	PowerShellTimeout = 30 * time.Second
	BLEScanTime       = 6 * time.Second
)

// ErrWindowsOnly is returned by the paired-device query on platforms without it.
const ErrWindowsOnly = "Listing paired Bluetooth devices works on Windows only."

// Scanner lists the Bluetooth devices paired with Windows plus nearby BLE devices. On
// Linux and macOS PowerShell is nil: only nearby BLE devices and serial ports are listed.
// The three sources are replaceable for tests.
type Scanner struct {
	// PowerShell runs a script and returns its stdout. An exit code other than 0 is not an
	// error (Python parsed stdout regardless); failing to start or timing out is.
	PowerShell func(ctx context.Context, script string) (string, error)
	// ComPorts lists serial ports as (device, hardware id). Errors are ignored.
	ComPorts func() ([]ComPort, error)
	// BLENearby scans for BLE devices for d. Errors give an empty list.
	BLENearby func(d time.Duration) []FoundPrinter
}

// New returns a Scanner using the real system.
func New() *Scanner {
	return &Scanner{PowerShell: platformPowerShell, ComPorts: listComPorts, BLENearby: scanBLENearby}
}

// Scan is scan_printers: P1-like names first, then Classic before BLE, then by name.
func (s *Scanner) Scan(ctx context.Context) ([]FoundPrinter, error) {
	var printers []FoundPrinter
	if s.PowerShell != nil {
		ctx, cancel := context.WithTimeout(ctx, PowerShellTimeout)
		defer cancel()
		out, err := s.PowerShell(ctx, PSUTF8+PSScript)
		if err != nil {
			if pe, ok := err.(*link.PrinterError); ok {
				return nil, pe
			}
			return nil, &link.PrinterError{Msg: "Could not list Bluetooth devices: " + err.Error(), Err: err}
		}
		printers = ParsePnpDevices(strings.TrimPrefix(out, bom))
	}

	var com map[string]string
	ports, err := s.ComPorts()
	if err == nil && s.PowerShell != nil {
		com = ParseBTComPorts(ports)
	}
	for i := range printers {
		if printers[i].Kind == "Classic" {
			printers[i].ComPort = com[printers[i].MAC]
		}
	}

	// Nearby BLE devices (paired or not)
	known := map[[2]string]bool{}
	for _, p := range printers {
		known[[2]string{p.MAC, p.Kind}] = true
	}
	for _, p := range s.BLENearby(BLEScanTime) {
		if !known[[2]string{p.MAC, "BLE"}] {
			printers = append(printers, p)
		}
	}
	if s.PowerShell == nil && err == nil { // Linux/macOS: plain serial ports (USB adapters, rfcomm binds)
		for _, p := range ports {
			printers = append(printers, FoundPrinter{Name: "Serial port " + p.Device, Kind: "COM", ComPort: p.Device})
		}
	}
	sort.SliceStable(printers, func(i, j int) bool { return less(printers[i], printers[j]) })
	return printers, nil
}

func less(a, b FoundPrinter) bool {
	if a.LooksLikeP1() != b.LooksLikeP1() {
		return a.LooksLikeP1() // not looks_like_p1 sorts False first
	}
	if (a.Kind != "Classic") != (b.Kind != "Classic") {
		return a.Kind == "Classic"
	}
	return strings.ToLower(a.Name) < strings.ToLower(b.Name)
}

const bom = "\xef\xbb\xbf"
