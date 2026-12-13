//go:build windows || linux

package link

import (
	"fmt"
	"strings"

	"tinygo.org/x/bluetooth"
)

// parseBLEAddress reads "AA:BB:CC:DD:EE:FF" (the address is a MAC on Windows and Linux).
func parseBLEAddress(s string) (bluetooth.Address, error) {
	m, err := bluetooth.ParseMAC(strings.ToUpper(s))
	if err != nil {
		return bluetooth.Address{}, fmt.Errorf("invalid Bluetooth address %q", s)
	}
	return bluetooth.Address{MACAddress: bluetooth.MACAddress{MAC: m}}, nil
}
