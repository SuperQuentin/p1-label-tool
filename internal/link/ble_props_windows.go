//go:build windows

package link

import "tinygo.org/x/bluetooth"

// propsKnown is true when the OS backend reports the real GATT properties.
const propsKnown = true

func charProps(c bluetooth.DeviceCharacteristic) uint32 { return c.Properties() }
