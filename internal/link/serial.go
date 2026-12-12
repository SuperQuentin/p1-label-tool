package link

import (
	"fmt"
	"io"
	"sync"
	"time"

	"go.bug.st/serial"
)

type serialConn struct {
	mu   sync.Mutex
	port serial.Port
}

// dialSerial opens a COM port like serial.Serial(port, 115200, timeout=0.2,
// write_timeout=20): 8N1, no flow control.
func dialSerial(name string) (Conn, error) {
	p, err := serial.Open(name, &serial.Mode{BaudRate: SerialBaud, DataBits: 8, Parity: serial.NoParity, StopBits: serial.OneStopBit})
	if err != nil {
		return nil, err
	}
	if err := p.SetReadTimeout(SerialReadSlice); err != nil {
		_ = p.Close()
		return nil, err
	}
	return &serialConn{port: p}, nil
}

func (c *serialConn) Read(p []byte, timeout time.Duration) (int, error) {
	if err := c.port.SetReadTimeout(timeout); err != nil {
		return 0, err
	}
	n, err := c.port.Read(p)
	if err != nil {
		return 0, err
	}
	if n == 0 {
		return 0, ErrTimeout
	}
	return n, nil
}

// Write writes p and waits for the driver to drain it (write + flush). The port has no
// write timeout of its own, so a stuck write closes the port after WriteTimeout.
func (c *serialConn) Write(p []byte) error {
	done := make(chan error, 1)
	go func() {
		for len(p) > 0 {
			n, err := c.port.Write(p)
			if err != nil {
				done <- err
				return
			}
			p = p[n:]
		}
		done <- c.port.Drain()
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(WriteTimeout):
		_ = c.port.Close()
		return fmt.Errorf("serial write timeout: %w", io.ErrClosedPipe)
	}
}

func (c *serialConn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.port.Close()
}
