//go:build darwin

package link

import (
	"fmt"

	"tinygo.org/x/bluetooth"
)

// parseBLEAddress reads a CoreBluetooth device UUID: macOS hides MAC addresses, so the
// "address" setting holds the UUID shown by the scanner ("XXXXXXXX-XXXX-XXXX-XXXX-XXXXXXXXXXXX").
func parseBLEAddress(s string) (bluetooth.Address, error) {
	u, err := bluetooth.ParseUUID(s)
	if err != nil {
		return bluetooth.Address{}, fmt.Errorf("invalid Bluetooth device UUID %q (on macOS, use the UUID from the scanner)", s)
	}
	return bluetooth.Address{UUID: u}, nil
}
