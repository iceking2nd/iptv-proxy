//go:build !linux

package netio

import (
	"fmt"
	"net"
	"runtime"
)

// ErrUnsupported reports that interface configuration is Linux-only.
var ErrUnsupported = fmt.Errorf("netio: unsupported on %s", runtime.GOOS)

func ConfigureIPv4Address(string, net.IP, net.IPMask) error { return ErrUnsupported }
func ClearIPv4Address(string) error                         { return ErrUnsupported }
func SetInterfaceMAC(string, net.HardwareAddr) error        { return ErrUnsupported }

func InterfaceMAC(ifname string) (net.HardwareAddr, error) {
	iface, err := net.InterfaceByName(ifname)
	if err != nil {
		return nil, err
	}
	return append(net.HardwareAddr(nil), iface.HardwareAddr...), nil
}
