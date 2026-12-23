package packet

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
)

const (
	EtherTypeIPv4 = 0x0800
	EtherTypeVLAN = 0x8100
	EtherTypeQinQ = 0x88a8
	EtherType9100 = 0x9100
)

// EthernetFrame is a parsed Ethernet II frame with optional VLAN tags.
type EthernetFrame struct {
	DstMAC    net.HardwareAddr
	SrcMAC    net.HardwareAddr
	EtherType uint16
	VLANs     []uint16
	Payload   []byte
}

// ParseEthernet parses a raw Ethernet frame, skipping up to four 802.1Q/802.1ad tags.
func ParseEthernet(frame []byte) (EthernetFrame, error) {
	var out EthernetFrame
	if len(frame) < 14 {
		return out, errors.New("packet: ethernet frame too short")
	}
	out.DstMAC = append(net.HardwareAddr(nil), frame[0:6]...)
	out.SrcMAC = append(net.HardwareAddr(nil), frame[6:12]...)
	etherType := binary.BigEndian.Uint16(frame[12:14])
	offset := 14
	for i := 0; i < 4 && isVLANTag(etherType); i++ {
		if len(frame) < offset+4 {
			return out, errors.New("packet: truncated vlan tag")
		}
		tci := binary.BigEndian.Uint16(frame[offset : offset+2])
		out.VLANs = append(out.VLANs, tci&0x0fff)
		etherType = binary.BigEndian.Uint16(frame[offset+2 : offset+4])
		offset += 4
	}
	if isVLANTag(etherType) {
		return out, errors.New("packet: too many vlan tags")
	}
	out.EtherType = etherType
	out.Payload = frame[offset:]
	return out, nil
}

func isVLANTag(et uint16) bool {
	return et == EtherTypeVLAN || et == EtherTypeQinQ || et == EtherType9100
}

// MulticastMAC maps an IPv4 multicast address to its Ethernet multicast MAC.
func MulticastMAC(ip net.IP) net.HardwareAddr {
	v4 := ip.To4()
	if v4 == nil {
		return nil
	}
	return net.HardwareAddr{0x01, 0x00, 0x5e, v4[1] & 0x7f, v4[2], v4[3]}
}

// BuildEthernet builds an untagged Ethernet II frame.
func BuildEthernet(dst, src net.HardwareAddr, etherType uint16, payload []byte) []byte {
	frame := make([]byte, 14+len(payload))
	copy(frame[0:6], dst)
	copy(frame[6:12], src)
	binary.BigEndian.PutUint16(frame[12:14], etherType)
	copy(frame[14:], payload)
	return frame
}

// IPv4Packet is a parsed IPv4 packet.
type IPv4Packet struct {
	SrcIP          net.IP
	DstIP          net.IP
	Protocol       uint8
	TTL            uint8
	MoreFragments  bool
	FragmentOffset uint16
	Payload        []byte
}

// Fragmented reports whether the packet is a fragment.
func (p IPv4Packet) Fragmented() bool {
	return p.MoreFragments || p.FragmentOffset != 0
}

// ParseIPv4 parses an IPv4 packet and returns a copy-free view of its payload.
func ParseIPv4(b []byte) (IPv4Packet, error) {
	var out IPv4Packet
	if len(b) < 20 {
		return out, errors.New("packet: ipv4 packet too short")
	}
	if b[0]>>4 != 4 {
		return out, fmt.Errorf("packet: unsupported ip version %d", b[0]>>4)
	}
	ihl := int(b[0]&0x0f) * 4
	if ihl < 20 || ihl > len(b) {
		return out, errors.New("packet: invalid ipv4 header length")
	}
	totalLen := int(binary.BigEndian.Uint16(b[2:4]))
	if totalLen < ihl || totalLen > len(b) {
		return out, errors.New("packet: invalid ipv4 total length")
	}
	out.TTL = b[8]
	out.Protocol = b[9]
	flagsFrag := binary.BigEndian.Uint16(b[6:8])
	out.MoreFragments = flagsFrag&0x2000 != 0
	out.FragmentOffset = flagsFrag & 0x1fff
	out.SrcIP = append(net.IP(nil), b[12:16]...)
	out.DstIP = append(net.IP(nil), b[16:20]...)
	out.Payload = b[ihl:totalLen]
	return out, nil
}

// BuildIPv4 builds an IPv4 packet with a 20-byte header.
func BuildIPv4(src, dst net.IP, protocol, ttl uint8, payload []byte) ([]byte, error) {
	return BuildIPv4WithOptions(src, dst, protocol, ttl, 0, nil, payload)
}

// BuildIPv4WithOptions builds an IPv4 packet with optional TOS and IP options.
func BuildIPv4WithOptions(src, dst net.IP, protocol, ttl, tos uint8, options, payload []byte) ([]byte, error) {
	src4 := src.To4()
	dst4 := dst.To4()
	if src4 == nil || dst4 == nil {
		return nil, errors.New("packet: ipv4 address required")
	}
	if len(options)%4 != 0 {
		return nil, errors.New("packet: ipv4 options must be 4-byte aligned")
	}
	ihl := 20 + len(options)
	if ihl > 60 {
		return nil, errors.New("packet: ipv4 options too long")
	}
	totalLen := ihl + len(payload)
	if totalLen > 0xffff {
		return nil, errors.New("packet: ipv4 payload too large")
	}
	b := make([]byte, totalLen)
	b[0] = byte(0x40 | ihl/4)
	b[1] = tos
	binary.BigEndian.PutUint16(b[2:4], uint16(totalLen))
	b[8] = ttl
	b[9] = protocol
	copy(b[12:16], src4)
	copy(b[16:20], dst4)
	copy(b[20:ihl], options)
	binary.BigEndian.PutUint16(b[10:12], Checksum(b[:ihl]))
	copy(b[ihl:], payload)
	return b, nil
}

// UDPDatagram is a parsed IPv4 UDP datagram.
type UDPDatagram struct {
	SrcIP   net.IP
	DstIP   net.IP
	SrcPort uint16
	DstPort uint16
	Payload []byte
}

// ParseIPv4UDP extracts an unfragmented IPv4 UDP datagram.
func ParseIPv4UDP(b []byte) (UDPDatagram, error) {
	var out UDPDatagram
	ip, err := ParseIPv4(b)
	if err != nil {
		return out, err
	}
	if ip.Protocol != 17 {
		return out, fmt.Errorf("packet: not udp protocol %d", ip.Protocol)
	}
	if ip.Fragmented() {
		return out, errors.New("packet: fragmented udp not supported")
	}
	if len(ip.Payload) < 8 {
		return out, errors.New("packet: udp header too short")
	}
	udpLen := int(binary.BigEndian.Uint16(ip.Payload[4:6]))
	if udpLen < 8 || udpLen > len(ip.Payload) {
		return out, errors.New("packet: invalid udp length")
	}
	out.SrcIP = ip.SrcIP
	out.DstIP = ip.DstIP
	out.SrcPort = binary.BigEndian.Uint16(ip.Payload[0:2])
	out.DstPort = binary.BigEndian.Uint16(ip.Payload[2:4])
	out.Payload = ip.Payload[8:udpLen]
	return out, nil
}

// BuildIPv4UDP builds an IPv4 UDP datagram with a zero UDP checksum.
func BuildIPv4UDP(src, dst net.IP, srcPort, dstPort uint16, ttl uint8, payload []byte) ([]byte, error) {
	udp := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint16(udp[0:2], uint16(srcPort))
	binary.BigEndian.PutUint16(udp[2:4], uint16(dstPort))
	binary.BigEndian.PutUint16(udp[4:6], uint16(len(udp)))
	copy(udp[8:], payload)
	return BuildIPv4(src, dst, 17, ttl, udp)
}
