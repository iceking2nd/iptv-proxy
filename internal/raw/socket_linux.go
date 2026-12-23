//go:build linux

package raw

import (
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"
)

const (
	EthPAll             = 0x0003
	EthPIPv4            = 0x0800
	solPacket           = 263
	packetAddMembership = 1
	packetMRPromisc     = 1
)

type packetMreq struct {
	ifindex int32
	typ     uint16
	alen    uint16
	address [8]byte
}

// Options configures an AF_PACKET socket.
type Options struct {
	Protocol        uint16
	Promiscuous     bool
	ReadBufferBytes int
}

// Socket is an AF_PACKET raw Ethernet socket bound to one interface.
type Socket struct {
	fd        int
	ifindex   int
	proto     uint16
	mac       net.HardwareAddr
	closed    atomic.Bool
	closeOnce sync.Once
	closeErr  error
}

func htons(v uint16) uint16 {
	return (v<<8)&0xff00 | v>>8
}

// OpenSocket opens an AF_PACKET SOCK_RAW socket on ifname with protocol ETH_P_ALL.
func OpenSocket(ifname string, readBufferBytes int) (*Socket, error) {
	return OpenSocketOptions(ifname, Options{
		Protocol:        EthPAll,
		Promiscuous:     true,
		ReadBufferBytes: readBufferBytes,
	})
}

// OpenSocketOptions opens an AF_PACKET SOCK_RAW socket on ifname.
func OpenSocketOptions(ifname string, opts Options) (*Socket, error) {
	iface, err := net.InterfaceByName(ifname)
	if err != nil {
		return nil, fmt.Errorf("raw: interface %q: %w", ifname, err)
	}
	proto := opts.Protocol
	if proto == 0 {
		proto = EthPAll
	}
	fd, err := syscall.Socket(syscall.AF_PACKET, syscall.SOCK_RAW, int(htons(proto)))
	if err != nil {
		return nil, fmt.Errorf("raw: socket: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = syscall.Close(fd)
		}
	}()
	if err := syscall.Bind(fd, &syscall.SockaddrLinklayer{
		Protocol: htons(proto),
		Ifindex:  iface.Index,
	}); err != nil {
		return nil, fmt.Errorf("raw: bind %s: %w", ifname, err)
	}
	if opts.Promiscuous {
		mreq := packetMreq{ifindex: int32(iface.Index), typ: packetMRPromisc}
		if err := setsockoptRaw(fd, solPacket, packetAddMembership, unsafe.Pointer(&mreq), unsafe.Sizeof(mreq)); err != nil {
			// Non-fatal: unicast/broadcast frames are still received.
			_ = err
		}
	}
	if opts.ReadBufferBytes > 0 {
		_ = syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_RCVBUF, opts.ReadBufferBytes)
	}
	_ = syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_SNDBUF, 1<<20)
	// Wake ReadFrame periodically so Close/ctx cancellation can terminate it.
	_ = syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &syscall.Timeval{Sec: 1})
	cleanup = false
	return &Socket{
		fd:      fd,
		ifindex: iface.Index,
		proto:   proto,
		mac:     append(net.HardwareAddr(nil), iface.HardwareAddr...),
	}, nil
}

func setsockoptRaw(fd, level, opt int, ptr unsafe.Pointer, size uintptr) error {
	_, _, errno := syscall.Syscall6(
		syscall.SYS_SETSOCKOPT,
		uintptr(fd),
		uintptr(level),
		uintptr(opt),
		uintptr(ptr),
		size,
		0,
	)
	if errno != 0 {
		return errno
	}
	return nil
}

// HardwareAddr returns the interface MAC.
func (s *Socket) HardwareAddr() net.HardwareAddr {
	return append(net.HardwareAddr(nil), s.mac...)
}

// ReadFrame reads one Ethernet frame into buf.
func (s *Socket) ReadFrame(buf []byte) (int, error) {
	for {
		if s.closed.Load() {
			return 0, net.ErrClosed
		}
		n, _, err := syscall.Recvfrom(s.fd, buf, 0)
		if err != nil {
			if errors.Is(err, syscall.EINTR) {
				continue
			}
			if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EWOULDBLOCK) {
				if s.closed.Load() {
					return 0, net.ErrClosed
				}
				continue
			}
			return 0, err
		}
		return n, nil
	}
}

// WriteFrame sends one complete Ethernet frame through the bound interface.
func (s *Socket) WriteFrame(frame []byte) error {
	if len(frame) < 14 {
		return errors.New("raw: ethernet frame too short")
	}
	addr := &syscall.SockaddrLinklayer{
		Protocol: htons(s.proto),
		Ifindex:  s.ifindex,
		Halen:    6,
	}
	if err := syscall.Sendto(s.fd, frame, 0, addr); err != nil {
		return fmt.Errorf("raw: send frame: %w", err)
	}
	return nil
}

// Close closes the socket.
func (s *Socket) Close() error {
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		s.closeErr = syscall.Close(s.fd)
	})
	return s.closeErr
}
