//go:build linux

package netio

import (
	"errors"
	"fmt"
	"net"
	"syscall"
	"unsafe"
)

const (
	siocsifaddr    = 0x8916
	siocsifnetmask = 0x891c
	siocsifhwaddr  = 0x8924
	arpHrdEther    = 1
)

type ifreq struct {
	name [16]byte
	data [24]byte
}

type sockaddrIn struct {
	family uint16
	port   uint16
	addr   [4]byte
	zero   [8]byte
}

// ConfigureIPv4Address assigns an IPv4 address and netmask to an interface.
func ConfigureIPv4Address(ifname string, ip net.IP, mask net.IPMask) error {
	v4 := ip.To4()
	if v4 == nil {
		return fmt.Errorf("netio: ipv4 address required")
	}
	if len(mask) != 4 {
		return fmt.Errorf("netio: ipv4 mask required")
	}
	sa := sockaddrIn{family: syscall.AF_INET}
	copy(sa.addr[:], v4)
	if err := ioctlIfreq(ifname, siocsifaddr, bytesOf(&sa)); err != nil {
		return fmt.Errorf("netio: set address on %s: %w", ifname, err)
	}
	nm := sockaddrIn{family: syscall.AF_INET}
	copy(nm.addr[:], mask)
	if err := ioctlIfreq(ifname, siocsifnetmask, bytesOf(&nm)); err != nil {
		return fmt.Errorf("netio: set netmask on %s: %w", ifname, err)
	}
	return nil
}

// ClearIPv4Address removes the primary IPv4 address from an interface.
func ClearIPv4Address(ifname string) error {
	sa := sockaddrIn{family: syscall.AF_INET}
	return ioctlIfreq(ifname, siocsifaddr, bytesOf(&sa))
}

// SetInterfaceMAC sets the hardware address of an interface.
func SetInterfaceMAC(ifname string, mac net.HardwareAddr) error {
	if len(mac) != 6 {
		return errors.New("netio: 6-byte mac required")
	}
	var hw [24]byte
	hw[0] = byte(arpHrdEther)
	hw[1] = 0
	copy(hw[2:8], mac)
	if err := ioctlIfreq(ifname, siocsifhwaddr, hw[:]); err != nil {
		return fmt.Errorf("netio: set mac on %s: %w", ifname, err)
	}
	return nil
}

// InterfaceMAC returns the current hardware address of an interface.
func InterfaceMAC(ifname string) (net.HardwareAddr, error) {
	iface, err := net.InterfaceByName(ifname)
	if err != nil {
		return nil, err
	}
	return append(net.HardwareAddr(nil), iface.HardwareAddr...), nil
}

func ioctlIfreq(ifname string, req uintptr, data []byte) error {
	if len(ifname) == 0 || len(ifname) > 15 {
		return fmt.Errorf("netio: invalid interface name %q", ifname)
	}
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	var ifr ifreq
	copy(ifr.name[:], ifname)
	copy(ifr.data[:], data)
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), req, uintptr(unsafe.Pointer(&ifr)))
	if errno != 0 {
		return errno
	}
	return nil
}

func bytesOf(sa *sockaddrIn) []byte {
	return unsafe.Slice((*byte)(unsafe.Pointer(sa)), unsafe.Sizeof(*sa))
}
