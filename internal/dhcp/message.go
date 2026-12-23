package dhcp

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
)

type MessageType uint8

const (
	MessageDiscover MessageType = 1
	MessageOffer    MessageType = 2
	MessageRequest  MessageType = 3
	MessageDecline  MessageType = 4
	MessageACK      MessageType = 5
	MessageNAK      MessageType = 6
	MessageRelease  MessageType = 7
	MessageInform   MessageType = 8
)

const (
	OptionPad                  = 0
	OptionSubnetMask           = 1
	OptionRouter               = 3
	OptionDNS                  = 6
	OptionHostname             = 12
	OptionDomainName           = 15
	OptionRequestedIP          = 50
	OptionLeaseTime            = 51
	OptionMessageType          = 53
	OptionServerID             = 54
	OptionParameterRequestList = 55
	OptionMaxMessageSize       = 57
	OptionT1                   = 58
	OptionT2                   = 59
	OptionVendorClass          = 60
	OptionClientID             = 61
	OptionEnd                  = 255
)

const (
	MinMessageLen = 300
	magicCookie   = 0x63825363
)

// Message is a DHCPv4 message.
type Message struct {
	Op      uint8
	HType   uint8
	HLen    uint8
	Hops    uint8
	XID     uint32
	Secs    uint16
	Flags   uint16
	CIAddr  net.IP
	YIAddr  net.IP
	SIAddr  net.IP
	GIAddr  net.IP
	CHAddr  net.HardwareAddr
	Options map[uint8][]byte
}

// NewMessage returns a BOOTREQUEST client message skeleton.
func NewMessage(mac net.HardwareAddr, xid uint32) *Message {
	return &Message{
		Op:      1,
		HType:   1,
		HLen:    6,
		XID:     xid,
		CIAddr:  net.IPv4zero.To4(),
		YIAddr:  net.IPv4zero.To4(),
		SIAddr:  net.IPv4zero.To4(),
		GIAddr:  net.IPv4zero.To4(),
		CHAddr:  append(net.HardwareAddr(nil), mac...),
		Options: make(map[uint8][]byte),
	}
}

func (m *Message) SetOption(code uint8, value []byte) {
	if m.Options == nil {
		m.Options = make(map[uint8][]byte)
	}
	cp := append([]byte(nil), value...)
	m.Options[code] = cp
}

func (m *Message) Option(code uint8) ([]byte, bool) {
	if m.Options == nil {
		return nil, false
	}
	v, ok := m.Options[code]
	return v, ok
}

func (m *Message) SetMessageType(t MessageType) {
	m.SetOption(OptionMessageType, []byte{byte(t)})
}

func (m *Message) MessageType() (MessageType, bool) {
	v, ok := m.Option(OptionMessageType)
	if !ok || len(v) != 1 {
		return 0, false
	}
	return MessageType(v[0]), true
}

func (m *Message) OptionUint32(code uint8) (uint32, bool) {
	v, ok := m.Option(code)
	if !ok || len(v) != 4 {
		return 0, false
	}
	return binary.BigEndian.Uint32(v), true
}

func (m *Message) OptionIP(code uint8) (net.IP, bool) {
	v, ok := m.Option(code)
	if !ok || len(v) != 4 {
		return nil, false
	}
	return net.IP(append([]byte(nil), v...)), true
}

func (m *Message) OptionIPs(code uint8) []net.IP {
	v, ok := m.Option(code)
	if !ok || len(v)%4 != 0 {
		return nil
	}
	out := make([]net.IP, 0, len(v)/4)
	for i := 0; i < len(v); i += 4 {
		if ip := net.IPv4(v[i], v[i+1], v[i+2], v[i+3]).To4(); ip != nil {
			out = append(out, ip)
		}
	}
	return out
}

// Marshal encodes the DHCP message to wire format, padded to at least 300 bytes.
func (m *Message) Marshal() ([]byte, error) {
	if m.HLen > 16 {
		return nil, errors.New("dhcp: hlen too large")
	}
	buf := make([]byte, 240)
	buf[0] = m.Op
	buf[1] = m.HType
	buf[2] = m.HLen
	buf[3] = m.Hops
	binary.BigEndian.PutUint32(buf[4:8], m.XID)
	binary.BigEndian.PutUint16(buf[8:10], m.Secs)
	binary.BigEndian.PutUint16(buf[10:12], m.Flags)
	copyIP4(buf[12:16], m.CIAddr)
	copyIP4(buf[16:20], m.YIAddr)
	copyIP4(buf[20:24], m.SIAddr)
	copyIP4(buf[24:28], m.GIAddr)
	chLen := len(m.CHAddr)
	if chLen > 16 {
		chLen = 16
	}
	copy(buf[28:28+chLen], m.CHAddr[:chLen])
	binary.BigEndian.PutUint32(buf[236:240], magicCookie)
	// Deterministic sorted options excluding pad/end.
	for code := 1; code < 255; code++ {
		v, ok := m.Options[uint8(code)]
		if !ok {
			continue
		}
		if len(v) > 255 {
			return nil, fmt.Errorf("dhcp: option %d too long", code)
		}
		buf = append(buf, byte(code), byte(len(v)))
		buf = append(buf, v...)
	}
	buf = append(buf, OptionEnd)
	if len(buf) < MinMessageLen {
		buf = append(buf, make([]byte, MinMessageLen-len(buf))...)
	}
	return buf, nil
}

func copyIP4(dst []byte, ip net.IP) {
	if v4 := ip.To4(); v4 != nil {
		copy(dst[:4], v4)
	}
}

// ParseMessage decodes a DHCP message.
func ParseMessage(b []byte) (*Message, error) {
	if len(b) < 240 {
		return nil, errors.New("dhcp: message too short")
	}
	if binary.BigEndian.Uint32(b[236:240]) != magicCookie {
		return nil, errors.New("dhcp: bad magic cookie")
	}
	m := &Message{
		Op:      b[0],
		HType:   b[1],
		HLen:    b[2],
		Hops:    b[3],
		XID:     binary.BigEndian.Uint32(b[4:8]),
		Secs:    binary.BigEndian.Uint16(b[8:10]),
		Flags:   binary.BigEndian.Uint16(b[10:12]),
		CIAddr:  append(net.IP(nil), b[12:16]...),
		YIAddr:  append(net.IP(nil), b[16:20]...),
		SIAddr:  append(net.IP(nil), b[20:24]...),
		GIAddr:  append(net.IP(nil), b[24:28]...),
		Options: make(map[uint8][]byte),
	}
	if m.HLen > 16 {
		return nil, errors.New("dhcp: hlen too large")
	}
	m.CHAddr = append(net.HardwareAddr(nil), b[28:28+m.HLen]...)
	pos := 240
	for pos < len(b) {
		code := b[pos]
		pos++
		switch code {
		case OptionPad:
			continue
		case OptionEnd:
			return m, nil
		}
		if pos >= len(b) {
			return nil, errors.New("dhcp: truncated option length")
		}
		l := int(b[pos])
		pos++
		if pos+l > len(b) {
			return nil, errors.New("dhcp: truncated option value")
		}
		m.Options[code] = append([]byte(nil), b[pos:pos+l]...)
		pos += l
	}
	return m, nil
}

// MarshalOptionIPs encodes a list of IPv4 addresses as an option value.
func MarshalOptionIPs(ips ...net.IP) []byte {
	var out []byte
	for _, ip := range ips {
		if v4 := ip.To4(); v4 != nil {
			out = append(out, v4...)
		}
	}
	return out
}

// MarshalOptionUint32 encodes a uint32 option value in network byte order.
func MarshalOptionUint32(v uint32) []byte {
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, v)
	return b
}

func sameHardwareAddr(a, b net.HardwareAddr) bool {
	return bytes.Equal(a, b)
}
