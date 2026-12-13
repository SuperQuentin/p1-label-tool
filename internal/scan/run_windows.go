//go:build windows

package scan

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"tinygo.org/x/bluetooth"
)

const createNoWindow = 0x08000000 // CREATE_NO_WINDOW

// runPowerShell runs `powershell -NoProfile -NonInteractive -Command script` without a
// console window and returns stdout.
func runPowerShell(ctx context.Context, script string) (string, error) {
	cmd := exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", err
	}
	return stdout.String(), nil // a non-zero exit still has parseable stdout
}

// listComPorts returns (PortName, device instance id) for every present port of the
// "Ports" device class, like pyserial's list_ports.comports() (its hwid for a Bluetooth
// port is the instance id, which carries the MAC).
func listComPorts() ([]ComPort, error) {
	guid, err := windows.GUIDFromString("{4D36E978-E325-11CE-BFC1-08002BE10318}") // GUID_DEVCLASS_PORTS
	if err != nil {
		return nil, err
	}
	set, err := windows.SetupDiGetClassDevsEx(&guid, "", 0, windows.DIGCF_PRESENT, 0, "")
	if err != nil {
		return nil, err
	}
	defer windows.SetupDiDestroyDeviceInfoList(set)
	var out []ComPort
	for i := 0; ; i++ {
		info, err := windows.SetupDiEnumDeviceInfo(set, i)
		if err != nil {
			break // ERROR_NO_MORE_ITEMS
		}
		id, err := windows.SetupDiGetDeviceInstanceId(set, info)
		if err != nil {
			continue
		}
		h, err := windows.SetupDiOpenDevRegKey(set, info, windows.DICS_FLAG_GLOBAL, 0, windows.DIREG_DEV, windows.KEY_READ)
		if err != nil {
			continue
		}
		name, _, err := registry.Key(h).GetStringValue("PortName")
		registry.Key(h).Close()
		if err != nil || name == "" {
			continue
		}
		out = append(out, ComPort{Device: name, HWID: id})
	}
	return out, nil
}

var bleOnce sync.Once
var bleErr error

// scanBLENearby lists named BLE devices seen during d (bleak's BleakScanner.discover).
// Bluetooth off or no adapter gives an empty list.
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
		mac := r.Address.String()
		mu.Lock()
		defer mu.Unlock()
		if _, seen := names[mac]; !seen {
			order = append(order, mac)
			names[mac] = ""
		}
		if n := r.LocalName(); n != "" {
			names[mac] = n
		}
	})
	if err != nil {
		return nil
	}
	mu.Lock()
	defer mu.Unlock()
	var out []FoundPrinter
	for _, mac := range order {
		if names[mac] != "" {
			out = append(out, FoundPrinter{Name: names[mac], MAC: mac, Kind: "BLE", Paired: false})
		}
	}
	return out
}

var platformPowerShell = runPowerShell
