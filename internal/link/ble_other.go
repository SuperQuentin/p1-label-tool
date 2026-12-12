//go:build !windows

package link

import (
	"errors"
	"time"
)

func defaultBLEConnector(mac string, timeout time.Duration) (BLEPeer, error) {
	return nil, errors.New("Bluetooth LE printing is only supported on Windows in this build")
}
