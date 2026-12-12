//go:build !windows

package link

import (
	"errors"
	"time"
)

func dialRFCOMM(mac string, channel int, timeout time.Duration) (Conn, error) {
	return nil, errors.New("Bluetooth RFCOMM sockets are only supported on Windows; use COM mode")
}
