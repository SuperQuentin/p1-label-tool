// Package scan parses Bluetooth device listings (port of parse_pnp_devices and
// parse_bt_com_ports from the original Python app, desktop/label_studio.py, removed
// after commit 3ca8fe5). Parsing only; no PowerShell here.
package scan

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"p1labelstudio/internal/pystr"
)

// FoundPrinter is a Bluetooth device that may be the printer.
type FoundPrinter struct {
	Name      string `json:"name"`
	MAC       string `json:"mac"`  // "AA:BB:CC:DD:EE:FF"
	Kind      string `json:"kind"` // "Classic" | "BLE"
	ComPort   string `json:"com_port"`
	Connected bool   `json:"connected"`
	Paired    bool   `json:"paired"`
}

// LooksLikeP1 is true when the name contains "P1".
func (p FoundPrinter) LooksLikeP1() bool { return strings.Contains(strings.ToUpper(p.Name), "P1") }

var macRE = regexp.MustCompile(`(?i)(?:DEV_|&)([0-9A-F]{12})(?:[\\_]|$)`)

const zeroMAC = "000000000000"

func fmtMAC(raw12 string) string {
	raw12 = strings.ToUpper(raw12)
	parts := make([]string, 6)
	for i := range parts {
		parts[i] = raw12[i*2 : i*2+2]
	}
	return strings.Join(parts, ":")
}

func str(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	default:
		return fmt.Sprint(t)
	}
}

// ParsePnpDevices parses `Get-PnpDevice ... | ConvertTo-Json` output. Invalid JSON gives nil.
func ParsePnpDevices(jsonText string) []FoundPrinter {
	if jsonText == "" {
		jsonText = "[]"
	}
	var data any
	if json.Unmarshal([]byte(jsonText), &data) != nil {
		return nil
	}
	var devs []any
	switch t := data.(type) {
	case []any:
		devs = t
	case map[string]any:
		devs = []any{t}
	default:
		return nil
	}
	var found []FoundPrinter
	seen := map[string]bool{}
	for _, d := range devs {
		dev, ok := d.(map[string]any)
		if !ok {
			continue
		}
		inst := str(dev["InstanceId"])
		name := pystr.Strip(str(dev["FriendlyName"]))
		up := strings.ToUpper(inst)
		if !(strings.HasPrefix(up, `BTHENUM\DEV_`) || strings.HasPrefix(up, `BTHLE\DEV_`)) {
			continue // skip radios, services, enumerators
		}
		m := macRE.FindStringSubmatch(up)
		if m == nil || m[1] == zeroMAC {
			continue
		}
		mac := fmtMAC(m[1])
		kind := "Classic"
		if strings.HasPrefix(up, "BTHLE") {
			kind = "BLE"
		}
		key := mac + "/" + kind
		if seen[key] {
			continue
		}
		seen[key] = true
		if name == "" {
			name = mac
		}
		found = append(found, FoundPrinter{Name: name, MAC: mac, Kind: kind,
			Connected: str(dev["Status"]) == "OK", Paired: true})
	}
	return found
}

// ComPort is one serial port as (device, hwid).
type ComPort struct{ Device, HWID string }

// ParseBTComPorts returns {MAC: "COMx"} for outgoing Bluetooth serial ports.
func ParseBTComPorts(ports []ComPort) map[string]string {
	out := map[string]string{}
	for _, p := range ports {
		up := strings.ToUpper(p.HWID)
		if !strings.Contains(up, "BTHENUM") {
			continue
		}
		m := macRE.FindStringSubmatch(up)
		if m != nil && m[1] != zeroMAC { // all zeros = incoming port
			out[fmtMAC(m[1])] = p.Device
		}
	}
	return out
}
