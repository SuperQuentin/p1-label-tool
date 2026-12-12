package scan

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"p1labelstudio/internal/link"
)

const pnpJSON = `[
 {"FriendlyName":"Zed Headset","InstanceId":"BTHENUM\\DEV_AABBCCDDEE01\\7&1&0&BLUETOOTHDEVICE_AABBCCDDEE01","Status":"OK"},
 {"FriendlyName":"P1_0851","InstanceId":"BTHENUM\\DEV_112233445566\\7&2&0&BLUETOOTHDEVICE_112233445566","Status":"Unknown"},
 {"FriendlyName":"Alpha LE","InstanceId":"BTHLE\\DEV_AABBCCDDEE02\\8&1&0&AABBCCDDEE02","Status":"OK"},
 {"FriendlyName":"Radio","InstanceId":"BTH\\MS_BTHBRB\\1"}
]`

func fake() *Scanner {
	return &Scanner{
		PowerShell: func(ctx context.Context, script string) (string, error) { return "\xef\xbb\xbf" + pnpJSON, nil },
		ComPorts: func() ([]ComPort, error) {
			return []ComPort{
				{"COM7", `BTHENUM\{00001101-0000-1000-8000-00805F9B34FB}_LOCALMFG&0002\7&2A&0&112233445566_C00000000`},
				{"COM8", `BTHENUM\{00001101-0000-1000-8000-00805F9B34FB}_LOCALMFG&0000\7&2A&0&000000000000_C00000001`},
			}, nil
		},
		BLENearby: func(d time.Duration) []FoundPrinter {
			if d != 6*time.Second {
				panic("ble scan time")
			}
			return []FoundPrinter{
				{Name: "Alpha LE", MAC: "AA:BB:CC:DD:EE:02", Kind: "BLE"}, // already paired: dropped
				{Name: "Nearby P1_X", MAC: "99:99:99:99:99:99", Kind: "BLE"},
			}
		},
	}
}

func TestScanCombinesAndSorts(t *testing.T) {
	got, err := fake().Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range got {
		names = append(names, p.Name+"/"+p.Kind)
	}
	want := "P1_0851/Classic,Nearby P1_X/BLE,Zed Headset/Classic,Alpha LE/BLE"
	if strings.Join(names, ",") != want {
		t.Fatalf("order %v", names)
	}
	if got[0].ComPort != "COM7" || got[0].Connected {
		t.Errorf("%+v", got[0])
	}
	if got[2].ComPort != "" { // Zed has no BT COM port
		t.Errorf("%+v", got[2])
	}
	if got[1].Paired {
		t.Error("nearby device must be unpaired")
	}
}

func TestScanErrors(t *testing.T) {
	s := fake()
	s.PowerShell = func(context.Context, string) (string, error) { return "", errors.New("deadline exceeded") }
	_, err := s.Scan(context.Background())
	var pe *link.PrinterError
	if !errors.As(err, &pe) || err.Error() != "Could not list Bluetooth devices: deadline exceeded" {
		t.Errorf("got %v", err)
	}
	s.PowerShell = func(context.Context, string) (string, error) { return "", &link.PrinterError{Msg: ErrWindowsOnly} }
	if _, err := s.Scan(context.Background()); err == nil || err.Error() != ErrWindowsOnly {
		t.Errorf("got %v", err)
	}
	// COM port failure and bad JSON are tolerated
	s = fake()
	s.ComPorts = func() ([]ComPort, error) { return nil, errors.New("x") }
	s.PowerShell = func(context.Context, string) (string, error) { return "not json", nil }
	got, err := s.Scan(context.Background())
	if err != nil || len(got) != 2 { // only the two BLE devices
		t.Errorf("%v %v", got, err)
	}
}

func TestScriptMatchesPython(t *testing.T) {
	want := "Get-PnpDevice -ErrorAction SilentlyContinue | Where-Object { $_.InstanceId -like 'BTH*' } | Select-Object FriendlyName,InstanceId,Status | ConvertTo-Json -Compress"
	if PSScript != want {
		t.Errorf("script differs:\n%s", PSScript)
	}
}
