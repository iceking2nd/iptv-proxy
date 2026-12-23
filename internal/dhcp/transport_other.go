//go:build !linux

package dhcp

import (
	"fmt"
	"runtime"
)

// NewLinuxTransport is a stub on non-Linux systems.
func NewLinuxTransport(string, int) (Transport, error) {
	return nil, fmt.Errorf("dhcp: UDP transport unsupported on %s", runtime.GOOS)
}
