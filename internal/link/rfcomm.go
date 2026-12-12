package link

import (
	"encoding/binary"
	"fmt"
	"strings"
)

// Winsock Bluetooth constants (ws2bth.h / winsock2.h).
const (
	afBTH            = 32 // AF_BTH
	btHProtoRFCOMM   = 3  // BTHPROTO_RFCOMM
	sockaddrBTHSize  = 30 // sizeof(SOCKADDR_BTH): the struct is declared under pshpack1.h
	maxRFCOMMChannel = 30
)

// ParseMAC turns "AA:BB:CC:DD:EE:FF" (":" or "-" separated, any case) into the
// BTH_ADDR value 0xAABBCCDDEEFF.
func ParseMAC(mac string) (uint64, error) {
	parts := strings.FieldsFunc(strings.TrimSpace(mac), func(r rune) bool { return r == ':' || r == '-' })
	if len(parts) != 6 {
		return 0, fmt.Errorf("invalid Bluetooth address %q", mac)
	}
	var v uint64
	for _, p := range parts {
		if len(p) != 2 {
			return 0, fmt.Errorf("invalid Bluetooth address %q", mac)
		}
		var b byte
		if _, err := fmt.Sscanf(p, "%02X", &b); err != nil {
			return 0, fmt.Errorf("invalid Bluetooth address %q", mac)
		}
		v = v<<8 | uint64(b)
	}
	return v, nil
}

// SockaddrBTH builds a SOCKADDR_BTH as the raw 30 bytes Windows expects:
//
//	offset 0  USHORT addressFamily (AF_BTH = 32)
//	offset 2  ULONGLONG btAddr
//	offset 10 GUID serviceClassId (zero: connect by channel, no SDP lookup)
//	offset 26 ULONG port (RFCOMM channel)
//
// ws2bth.h wraps the struct in pshpack1.h, so there is no padding; all fields are
// little-endian like the rest of Windows on x86/ARM.
func SockaddrBTH(btAddr uint64, channel int) ([sockaddrBTHSize]byte, error) {
	var sa [sockaddrBTHSize]byte
	if channel < 1 || channel > maxRFCOMMChannel {
		return sa, fmt.Errorf("RFCOMM channel %d out of range 1..%d", channel, maxRFCOMMChannel)
	}
	binary.LittleEndian.PutUint16(sa[0:], afBTH)
	binary.LittleEndian.PutUint64(sa[2:], btAddr)
	binary.LittleEndian.PutUint32(sa[26:], uint32(channel))
	return sa, nil
}
