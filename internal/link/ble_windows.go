//go:build windows

package link

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"tinygo.org/x/bluetooth"
)

// GattCharacteristicProperties bit values (Windows.Devices.Bluetooth.GenericAttributeProfile).
const (
	propWriteNoResp = 0x04
	propWrite       = 0x08
	propNotify      = 0x10
	propIndicate    = 0x20
)

var bleEnableOnce sync.Once
var bleEnableErr error

func defaultBLEConnector(mac string, timeout time.Duration) (BLEPeer, error) {
	bleEnableOnce.Do(func() { bleEnableErr = bluetooth.DefaultAdapter.Enable() })
	if bleEnableErr != nil {
		return nil, bleEnableErr
	}
	m, err := bluetooth.ParseMAC(strings.ToUpper(mac))
	if err != nil {
		return nil, fmt.Errorf("invalid Bluetooth address %q", mac)
	}
	dev, err := bluetooth.DefaultAdapter.Connect(
		bluetooth.Address{MACAddress: bluetooth.MACAddress{MAC: m}},
		bluetooth.ConnectionParams{ConnectionTimeout: bluetooth.NewDuration(timeout)})
	if err != nil {
		return nil, err
	}
	return &tinyPeer{dev: dev, chars: map[string]bluetooth.DeviceCharacteristic{}}, nil
}

type tinyPeer struct {
	dev   bluetooth.Device
	chars map[string]bluetooth.DeviceCharacteristic
	mtu   int
}

func charKey(c BLEChar) string { return c.Service + "/" + c.UUID }

func (p *tinyPeer) Services() ([]BLEService, error) {
	svcs, err := p.dev.DiscoverServices(nil)
	if err != nil {
		return nil, err
	}
	var out []BLEService
	for _, s := range svcs {
		chars, err := s.DiscoverCharacteristics(nil)
		if err != nil {
			return nil, err
		}
		bs := BLEService{UUID: s.UUID().String()}
		for _, c := range chars {
			props := c.Properties()
			bc := BLEChar{
				Service: bs.UUID, UUID: c.UUID().String(),
				Write:       props&propWrite != 0,
				WriteNoResp: props&propWriteNoResp != 0,
				Notify:      props&propNotify != 0,
				Indicate:    props&propIndicate != 0,
			}
			p.chars[charKey(bc)] = c
			if p.mtu == 0 {
				if m, err := c.GetMTU(); err == nil {
					p.mtu = int(m)
				}
			}
			bs.Chars = append(bs.Chars, bc)
		}
		out = append(out, bs)
	}
	return out, nil
}

func (p *tinyPeer) MTU() int { return p.mtu }

func (p *tinyPeer) StartNotify(c BLEChar, fn func([]byte)) error {
	return p.chars[charKey(c)].EnableNotifications(func(b []byte) { fn(append([]byte(nil), b...)) })
}

func (p *tinyPeer) Write(c BLEChar, data []byte, withResponse bool) error {
	dc := p.chars[charKey(c)]
	var err error
	if withResponse {
		_, err = dc.Write(data)
	} else {
		_, err = dc.WriteWithoutResponse(data)
	}
	return err
}

func (p *tinyPeer) Close() error { return p.dev.Disconnect() }
