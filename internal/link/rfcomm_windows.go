//go:build windows

package link

import (
	"fmt"
	"io"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	ws2          = windows.NewLazySystemDLL("ws2_32.dll")
	procConnect  = ws2.NewProc("connect")
	procSend     = ws2.NewProc("send")
	procRecv     = ws2.NewProc("recv")
	procClose    = ws2.NewProc("closesocket")
	procSetOpt   = ws2.NewProc("setsockopt")
	procLastErr  = ws2.NewProc("WSAGetLastError")
	wsaStartOnce sync.Once
	wsaStartErr  error
)

const (
	solSocket    = 0xffff
	soRcvTimeo   = 0x1006
	soSndTimeo   = 0x1005
	wsaETimedOut = 10060
	wsaEWouldBlk = 10035
)

func wsaStartup() error {
	wsaStartOnce.Do(func() {
		var d windows.WSAData
		wsaStartErr = windows.WSAStartup(0x0202, &d) // MAKEWORD(2, 2)
	})
	return wsaStartErr
}

func lastWSAError() syscall.Errno {
	r, _, _ := procLastErr.Call()
	return syscall.Errno(r)
}

type rfcommConn struct {
	mu      sync.Mutex // guards closed and handle release
	s       windows.Handle
	closed  bool
	rcvMs   uint32
	sndMs   uint32
	haveRcv bool
	haveSnd bool
}

// dialRFCOMM opens an RFCOMM stream socket to mac:channel. Winsock's connect has no
// timeout option, so a slow connect is aborted by closing the socket.
func dialRFCOMM(mac string, channel int, timeout time.Duration) (Conn, error) {
	addr, err := ParseMAC(mac)
	if err != nil {
		return nil, err
	}
	sa, err := SockaddrBTH(addr, channel)
	if err != nil {
		return nil, err
	}
	if err := wsaStartup(); err != nil {
		return nil, err
	}
	s, err := windows.Socket(afBTH, windows.SOCK_STREAM, btHProtoRFCOMM)
	if err != nil {
		return nil, err
	}
	c := &rfcommConn{s: s}
	res := make(chan error, 1)
	go func() {
		r, _, _ := procConnect.Call(uintptr(s), uintptr(unsafe.Pointer(&sa[0])), uintptr(len(sa)))
		if int32(r) == -1 {
			res <- lastWSAError()
			return
		}
		res <- nil
	}()
	select {
	case err := <-res:
		if err != nil {
			c.Close()
			return nil, err
		}
	case <-time.After(timeout):
		c.Close() // aborts the pending connect
		<-res
		return nil, fmt.Errorf("connect timed out after %s", timeout)
	}
	return c, nil
}

func (c *rfcommConn) setTimeout(opt uintptr, ms uint32) error {
	r, _, _ := procSetOpt.Call(uintptr(c.s), solSocket, opt, uintptr(unsafe.Pointer(&ms)), 4)
	if int32(r) != 0 {
		return lastWSAError()
	}
	return nil
}

func (c *rfcommConn) Read(p []byte, timeout time.Duration) (int, error) {
	ms := uint32(timeout / time.Millisecond)
	if ms == 0 {
		ms = 1 // 0 means "no timeout" to Winsock
	}
	if !c.haveRcv || c.rcvMs != ms {
		if err := c.setTimeout(soRcvTimeo, ms); err != nil {
			return 0, err
		}
		c.rcvMs, c.haveRcv = ms, true
	}
	r, _, _ := procRecv.Call(uintptr(c.s), uintptr(unsafe.Pointer(&p[0])), uintptr(len(p)), 0)
	switch int32(r) {
	case -1:
		if e := lastWSAError(); e == wsaETimedOut || e == wsaEWouldBlk {
			return 0, ErrTimeout
		} else {
			return 0, e
		}
	case 0:
		return 0, io.EOF
	}
	return int(r), nil
}

// Write is sendall with a WriteTimeout send timeout.
func (c *rfcommConn) Write(p []byte) error {
	if !c.haveSnd {
		if err := c.setTimeout(soSndTimeo, uint32(WriteTimeout/time.Millisecond)); err != nil {
			return err
		}
		c.haveSnd = true
	}
	for len(p) > 0 {
		r, _, _ := procSend.Call(uintptr(c.s), uintptr(unsafe.Pointer(&p[0])), uintptr(len(p)), 0)
		if int32(r) == -1 {
			return lastWSAError()
		}
		p = p[int(r):]
	}
	return nil
}

func (c *rfcommConn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	r, _, _ := procClose.Call(uintptr(c.s))
	if int32(r) != 0 {
		return lastWSAError()
	}
	return nil
}
