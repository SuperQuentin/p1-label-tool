package scan_test

import (
	"reflect"
	"testing"

	"p1labelstudio/internal/golden"
	"p1labelstudio/internal/scan"
)

func TestParsePnpDevicesGolden(t *testing.T) {
	var cases []struct {
		Input  string              `json:"input"`
		Output []scan.FoundPrinter `json:"output"`
	}
	golden.JSON(t, &cases, "pnp.json")
	for i, c := range cases {
		got := scan.ParsePnpDevices(c.Input)
		if len(got) == 0 && len(c.Output) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, c.Output) {
			t.Errorf("case %d (%.40q):\n got %+v\nwant %+v", i, c.Input, got, c.Output)
		}
	}
}

func TestParseBTComPortsGolden(t *testing.T) {
	var cases []struct {
		Input  [][2]string       `json:"input"`
		Output map[string]string `json:"output"`
	}
	golden.JSON(t, &cases, "com_ports.json")
	for i, c := range cases {
		var ports []scan.ComPort
		for _, p := range c.Input {
			ports = append(ports, scan.ComPort{Device: p[0], HWID: p[1]})
		}
		if got := scan.ParseBTComPorts(ports); !reflect.DeepEqual(got, c.Output) {
			t.Errorf("case %d: got %v want %v", i, got, c.Output)
		}
	}
}
