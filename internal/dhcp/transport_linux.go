//go:build linux

package dhcp

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"sync"

	"github.com/iceking2nd/iptv-proxy/internal/logging"
	"github.com/iceking2nd/iptv-proxy/internal/packet"
	"github.com/iceking2nd/iptv-proxy/internal/raw"
)

type linuxTransport struct {
	sock      *raw.Socket
	mac       net.HardwareAddr
	frames    chan []byte
	closed    chan struct{}
	closeOnce sync.Once
}

// NewLinuxTransport creates an AF_PACKET based DHCPv4 transport on ifname.
// Ethernet broadcast frames are used so DHCP works before the interface has an IP.
func NewLinuxTransport(ifname string, localPort int) (Transport, error) {
	if ifname == "" {
		return nil, fmt.Errorf("dhcp: interface name is required")
	}
	if localPort != 0 && localPort != 68 {
		return nil, fmt.Errorf("dhcp: unsupported local port %d, must be 68", localPort)
	}
	sock, err := raw.OpenSocketOptions(ifname, raw.Options{
		Protocol:        raw.EthPIPv4,
		Promiscuous:     false,
		ReadBufferBytes: 1 << 20,
	})
	if err != nil {
		return nil, fmt.Errorf("dhcp: open raw socket on %s: %w", ifname, err)
	}
	t := &linuxTransport{
		sock:   sock,
		mac:    sock.HardwareAddr(),
		frames: make(chan []byte, 16),
		closed: make(chan struct{}),
	}
	go t.readLoop()
	return t, nil
}

func (t *linuxTransport) readLoop() {
	buf := make([]byte, 65536)
	for {
		n, err := t.sock.ReadFrame(buf)
		if err != nil {
			return
		}
		eth, err := packet.ParseEthernet(buf[:n])
		if err != nil || eth.EtherType != packet.EtherTypeIPv4 {
			continue
		}
		ip, err := packet.ParseIPv4(eth.Payload)
		if err != nil || ip.Protocol != 17 || ip.Fragmented() {
			continue
		}
		if len(ip.Payload) < 8 {
			continue
		}
		srcPort := binary.BigEndian.Uint16(ip.Payload[0:2])
		dstPort := binary.BigEndian.Uint16(ip.Payload[2:4])
		udpLen := int(binary.BigEndian.Uint16(ip.Payload[4:6]))
		if srcPort != 67 || dstPort != 68 || udpLen < 8 || udpLen > len(ip.Payload) {
			continue
		}
		payload := make([]byte, udpLen-8)
		copy(payload, ip.Payload[8:udpLen])
		select {
		case t.frames <- payload:
		case <-t.closed:
			return
		}
	}
}

func (t *linuxTransport) Send(ctx context.Context, dst net.IP, payload []byte) error {
	// Use ciaddr as IPv4 source when present (RENEW/RELEASE), otherwise 0.0.0.0.
	srcIP := net.IPv4zero.To4()
	if m, err := ParseMessage(payload); err == nil {
		if v4 := m.CIAddr.To4(); v4 != nil && !v4.IsUnspecified() {
			srcIP = v4
		}
	}
	dstIP := dst.To4()
	if dstIP == nil || dstIP.IsUnspecified() {
		dstIP = net.IPv4bcast.To4()
	}
	ip, err := packet.BuildIPv4UDP(srcIP, dstIP, 68, 67, 64, payload)
	if err != nil {
		return err
	}
	dstMAC := net.HardwareAddr{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}
	frame := packet.BuildEthernet(dstMAC, t.mac, packet.EtherTypeIPv4, ip)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.closed:
		return net.ErrClosed
	default:
	}
	if err := t.sock.WriteFrame(frame); err != nil {
		logging.WithFunc(0).WithError(err).Debug("DHCP raw send failed")
		return err
	}
	return nil
}

func (t *linuxTransport) Receive(ctx context.Context) ([]byte, error) {
	select {
	case p := <-t.frames:
		return p, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-t.closed:
		return nil, net.ErrClosed
	}
}

func (t *linuxTransport) Close() error {
	t.closeOnce.Do(func() {
		close(t.closed)
		_ = t.sock.Close()
	})
	return nil
}
