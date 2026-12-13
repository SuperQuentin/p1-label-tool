//go:build linux || darwin

package link

import "tinygo.org/x/bluetooth"

// propsKnown is false: tinygo.org/x/bluetooth exposes the GATT properties on Windows only.
const propsKnown = false

// charProps guesses: every characteristic may be written (with or without response) and
// may notify. PickBLEChannels still prefers the known printer channels, a failed
// notification setup is ignored (status is optional) and a failed write without response
// falls back to a write with response.
func charProps(bluetooth.DeviceCharacteristic) uint32 {
	return propWriteNoResp | propWrite | propNotify
}
