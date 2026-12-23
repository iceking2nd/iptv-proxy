//go:build !linux

package raw

import (
	"fmt"
	"net"
	"runtime"
)

// Socket is a stub on non-Linux systems.
type Socket struct{}

func OpenSocket(string, int) (*Socket, error) {
	return nil, fmt.Errorf("raw: AF_PACKET unsupported on %s", runtime.GOOS)
}

func (s *Socket) HardwareAddr() net.HardwareAddr { return nil }
func (s *Socket) ReadFrame([]byte) (int, error)  { return 0, fmt.Errorf("raw: unsupported") }
func (s *Socket) WriteFrame([]byte) error        { return fmt.Errorf("raw: unsupported") }
func (s *Socket) Close() error                   { return nil }
