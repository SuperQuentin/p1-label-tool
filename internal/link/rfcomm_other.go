//go:build !windows

package link

import (
	"errors"
	"time"
)

func dialRFCOMM(mac string, channel int, timeout time.Duration) (Conn, error) {
	return nil, errors.New("Bluetooth Classic (RFCOMM) is only supported on Windows; choose Bluetooth LE for this printer")
}
