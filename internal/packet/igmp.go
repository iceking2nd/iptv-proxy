package packet

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"time"
)

const (
	ProtocolIGMP = 2

	IGMPTypeQuery    = 0x11
	IGMPTypeReportV1 = 0x12
	IGMPTypeReportV2 = 0x16
	IGMPTypeLeaveV2  = 0x17
)

var routerAlertOption = []byte{0x94, 0x04, 0x00, 0x00}

// IGMPMessage is a parsed IGMP message (v1/v2/v3 query or v2 report/leave).
type IGMPMessage struct {
	Type        uint8
	MaxRespTime time.Duration
	Group       net.IP
	Version     int
	Sources     []net.IP
}

// ParseIGMP parses an IGMP message.
func ParseIGMP(b []byte) (IGMPMessage, error) {
	var out IGMPMessage
	if len(b) < 8 {
		return out, errors.New("packet: igmp message too short")
	}
	out.Type = b[0]
	switch out.Type {
	case IGMPTypeQuery:
		if len(b) >= 12 {
			out.Version = 3
			if len(b) < 12 {
				return out, errors.New("packet: igmpv3 query too short")
			}
			out.MaxRespTime = decodeMaxRespCode(b[1])
			out.Group = append(net.IP(nil), b[4:8]...)
			numSrc := int(binary.BigEndian.Uint16(b[10:12]))
			if len(b) < 12+numSrc*4 {
				return out, errors.New("packet: igmpv3 query sources truncated")
			}
			if Checksum(b[:12+numSrc*4]) != 0 {
				return out, errors.New("packet: bad igmp checksum")
			}
			for i := 0; i < numSrc; i++ {
				off := 12 + i*4
				out.Sources = append(out.Sources, append(net.IP(nil), b[off:off+4]...))
			}
			return out, nil
		}
		if len(b) != 8 {
			return out, errors.New("packet: invalid igmpv2 query length")
		}
		if Checksum(b) != 0 {
			return out, errors.New("packet: bad igmp checksum")
		}
		out.Version = 2
		out.MaxRespTime = time.Duration(b[1]) * 100 * time.Millisecond
		out.Group = append(net.IP(nil), b[4:8]...)
		return out, nil
	case IGMPTypeReportV1, IGMPTypeReportV2, IGMPTypeLeaveV2:
		if len(b) != 8 {
			return out, errors.New("packet: invalid igmpv2 message length")
		}
		if Checksum(b) != 0 {
			return out, errors.New("packet: bad igmp checksum")
		}
		out.Version = 2
		out.Group = append(net.IP(nil), b[4:8]...)
		return out, nil
	default:
		return out, nil
	}
}

func decodeMaxRespCode(code byte) time.Duration {
	var value int
	if code < 128 {
		value = int(code)
	} else {
		mant := int(code & 0x0f)
		exp := int((code & 0x70) >> 4)
		value = (mant | 0x10) << (exp + 3)
	}
	return time.Duration(value) * 100 * time.Millisecond
}

func validateIGMPGroup(group net.IP) (net.IP, error) {
	g4 := group.To4()
	if g4 == nil || !g4.IsMulticast() {
		return nil, errors.New("packet: multicast ipv4 group required")
	}
	return g4, nil
}

// BuildIGMPv2Report builds an IGMPv2 Membership Report message.
func BuildIGMPv2Report(group net.IP) ([]byte, error) {
	g4, err := validateIGMPGroup(group)
	if err != nil {
		return nil, err
	}
	b := make([]byte, 8)
	b[0] = IGMPTypeReportV2
	copy(b[4:8], g4)
	binary.BigEndian.PutUint16(b[2:4], Checksum(b))
	return b, nil
}

// BuildIGMPv2Leave builds an IGMPv2 Leave Group message.
func BuildIGMPv2Leave(group net.IP) ([]byte, error) {
	g4, err := validateIGMPGroup(group)
	if err != nil {
		return nil, err
	}
	b := make([]byte, 8)
	b[0] = IGMPTypeLeaveV2
	copy(b[4:8], g4)
	binary.BigEndian.PutUint16(b[2:4], Checksum(b))
	return b, nil
}

// BuildIGMPv2Query builds an IGMPv2 Membership Query message.
func BuildIGMPv2Query(group net.IP, maxResp time.Duration) ([]byte, error) {
	g4 := group.To4()
	if g4 == nil {
		return nil, errors.New("packet: ipv4 group required")
	}
	if maxResp < 0 {
		maxResp = 0
	}
	code := int(maxResp / (100 * time.Millisecond))
	if code < 0 {
		code = 0
	}
	if code > 255 {
		code = 255
	}
	b := make([]byte, 8)
	b[0] = IGMPTypeQuery
	b[1] = byte(code)
	copy(b[4:8], g4)
	binary.BigEndian.PutUint16(b[2:4], Checksum(b))
	return b, nil
}

// BuildIGMPv2Frame builds a complete Ethernet/IPv4/IGMPv2 frame.
func BuildIGMPv2Frame(srcMAC net.HardwareAddr, srcIP, groupIP net.IP, msgType uint8) ([]byte, error) {
	if len(srcMAC) != 6 {
		return nil, errors.New("packet: source mac must be 6 bytes")
	}
	src4 := srcIP.To4()
	if src4 == nil || src4.IsMulticast() || src4.IsUnspecified() {
		return nil, errors.New("packet: unicast ipv4 source required")
	}
	g4, err := validateIGMPGroup(groupIP)
	if err != nil {
		return nil, err
	}
	var igmp []byte
	dstIP := g4
	switch msgType {
	case IGMPTypeReportV2:
		igmp, err = BuildIGMPv2Report(g4)
	case IGMPTypeLeaveV2:
		igmp, err = BuildIGMPv2Leave(g4)
		dstIP = net.IPv4(224, 0, 0, 2).To4()
	default:
		return nil, fmt.Errorf("packet: unsupported igmpv2 message type %#x", msgType)
	}
	if err != nil {
		return nil, err
	}
	// RFC 2236: IGMPv2 messages use TTL 1, TOS 0xc0 (Internet Control) and
	// carry the Router Alert IP option (0x94, length 4, value 0).
	ip, err := BuildIPv4WithOptions(src4, dstIP, ProtocolIGMP, 1, 0xc0, routerAlertOption, igmp)
	if err != nil {
		return nil, err
	}
	dstMAC := MulticastMAC(dstIP)
	if dstMAC == nil {
		return nil, errors.New("packet: invalid multicast destination")
	}
	return BuildEthernet(dstMAC, srcMAC, EtherTypeIPv4, ip), nil
}
