//go:build !windows && !linux && !darwin

package link

import (
	"errors"
	"time"
)

func defaultBLEConnector(mac string, timeout time.Duration) (BLEPeer, error) {
	return nil, errors.New("Bluetooth LE printing is not supported on this operating system")
}
