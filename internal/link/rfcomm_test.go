package link

import (
	"bytes"
	"testing"
)

func TestParseMAC(t *testing.T) {
	v, err := ParseMAC("AA:BB:CC:DD:EE:FF")
	if err != nil || v != 0xAABBCCDDEEFF {
		t.Fatalf("%x %v", v, err)
	}
	v, err = ParseMAC("01:23:45:67:89:ab")
	if err != nil || v != 0x0123456789AB {
		t.Fatalf("%x %v", v, err)
	}
	v, err = ParseMAC(" 00-11-22-33-44-55 ")
	if err != nil || v != 0x001122334455 {
		t.Fatalf("%x %v", v, err)
	}
	for _, bad := range []string{"", "AA:BB:CC:DD:EE", "AA:BB:CC:DD:EE:FF:00", "GG:BB:CC:DD:EE:FF", "A:BB:CC:DD:EE:FF", "AABBCCDDEEFF", "AA:BB:CC:DD:EE:+1"} {
		if _, err := ParseMAC(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// Layout verified against the Windows SDK ws2bth.h (SOCKADDR_BTH declared between
// pshpack1.h and poppack.h) by compiling sizeof/offsetof with gcc: size 30,
// addressFamily 0, btAddr 2, serviceClassId 10, port 26, AF_BTH 32, BTHPROTO_RFCOMM 3.
func TestSockaddrBTH(t *testing.T) {
	if afBTH != 32 || btHProtoRFCOMM != 3 {
		t.Fatal("constants")
	}
	sa, err := SockaddrBTH(0xAABBCCDDEEFF, 1)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{
		0x20, 0x00, // AF_BTH = 32
		0xFF, 0xEE, 0xDD, 0xCC, 0xBB, 0xAA, 0x00, 0x00, // btAddr little-endian
		0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, // serviceClassId
		0x01, 0x00, 0x00, 0x00, // port
	}
	if len(sa) != 30 || !bytes.Equal(sa[:], want) {
		t.Errorf("got % x", sa)
	}
	sa, _ = SockaddrBTH(1, 30)
	if sa[26] != 30 {
		t.Error("channel 30")
	}
	for _, ch := range []int{0, -1, 31, 256} {
		if _, err := SockaddrBTH(1, ch); err == nil {
			t.Errorf("channel %d accepted", ch)
		}
	}
}
