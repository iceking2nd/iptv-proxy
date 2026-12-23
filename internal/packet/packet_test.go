package packet

import (
	"bytes"
	"net"
	"testing"
	"time"
)

func TestChecksum(t *testing.T) {
	// RFC 1071 example: 00 01 f2 03 f4 f5 f6 f7 -> checksum 220d
	data := []byte{0x00, 0x01, 0xf2, 0x03, 0xf4, 0xf5, 0xf6, 0xf7}
	if got := Checksum(data); got != 0x220d {
		t.Fatalf("Checksum() = %#x, want 0x220d", got)
	}
	// odd length and zero-input
	if got := Checksum(nil); got != 0xffff {
		t.Fatalf("Checksum(nil) = %#x, want 0xffff", got)
	}
	if got := Checksum([]byte{0x01}); got != 0xfeff {
		t.Fatalf("Checksum(odd) = %#x, want 0xfeff", got)
	}
}

func TestMulticastMAC(t *testing.T) {
	ip := net.ParseIP("239.3.1.1").To4()
	got := MulticastMAC(ip).String()
	if got != "01:00:5e:03:01:01" {
		t.Fatalf("MulticastMAC = %s, want 01:00:5e:03:01:01", got)
	}
	if got := MulticastMAC(net.ParseIP("239.255.255.250")).String(); got != "01:00:5e:7f:ff:fa" {
		t.Fatalf("MulticastMAC high bit = %s", got)
	}
}

func TestParseEthernetAndVLAN(t *testing.T) {
	src, _ := net.ParseMAC("26:e3:48:e1:83:dd")
	dst, _ := net.ParseMAC("01:00:5e:03:01:01")
	payload := []byte{1, 2, 3, 4}
	frame := BuildEthernet(dst, src, EtherTypeIPv4, payload)

	got, err := ParseEthernet(frame)
	if err != nil {
		t.Fatalf("ParseEthernet: %v", err)
	}
	if got.DstMAC.String() != dst.String() || got.SrcMAC.String() != src.String() {
		t.Fatalf("MAC parse mismatch: %v -> %v", got.SrcMAC, got.DstMAC)
	}
	if got.EtherType != EtherTypeIPv4 || !bytes.Equal(got.Payload, payload) || len(got.VLANs) != 0 {
		t.Fatalf("unexpected frame: %+v", got)
	}

	// 802.1Q frame: 0x8100, TCI (PCP=5, VID=3996 => 0xA000|3996), then IPv4
	tci := uint16(0xa000 | 3996)
	vlan := make([]byte, 0, 4+len(frame))
	vlan = append(vlan, dst...)
	vlan = append(vlan, src...)
	vlan = append(vlan, 0x81, 0x00, byte(tci>>8), byte(tci))
	vlan = append(vlan, 0x08, 0x00)
	vlan = append(vlan, payload...)
	got, err = ParseEthernet(vlan)
	if err != nil {
		t.Fatalf("ParseEthernet vlan: %v", err)
	}
	if len(got.VLANs) != 1 || got.VLANs[0] != 3996 || got.EtherType != EtherTypeIPv4 || !bytes.Equal(got.Payload, payload) {
		t.Fatalf("unexpected vlan frame: %+v", got)
	}

	if _, err := ParseEthernet([]byte{1, 2, 3}); err == nil {
		t.Fatal("expected error for short frame")
	}
	if _, err := ParseEthernet([]byte{1, 2, 3, 4, 5, 6, 1, 2, 3, 4, 5, 6, 0x81, 0x00, 0x00}); err == nil {
		t.Fatal("expected error for truncated vlan tag")
	}
}

func TestIPv4RoundTripAndUDP(t *testing.T) {
	src := net.ParseIP("10.242.65.102").To4()
	dst := net.ParseIP("239.3.1.1").To4()
	payload := bytes.Repeat([]byte{0x47}, 200)

	raw, err := BuildIPv4(src, dst, 17, 64, payload)
	if err != nil {
		t.Fatalf("BuildIPv4: %v", err)
	}
	p, err := ParseIPv4(raw)
	if err != nil {
		t.Fatalf("ParseIPv4: %v", err)
	}
	if !p.SrcIP.Equal(src) || !p.DstIP.Equal(dst) || p.Protocol != 17 || p.TTL != 64 {
		t.Fatalf("unexpected ipv4: %+v", p)
	}
	if !bytes.Equal(p.Payload, payload) {
		t.Fatal("payload mismatch")
	}
	if p.Fragmented() {
		t.Fatal("unexpected fragmented flag")
	}

	udp, err := BuildIPv4UDP(src, dst, 1234, 5000, 16, payload)
	if err != nil {
		t.Fatalf("BuildIPv4UDP: %v", err)
	}
	d, err := ParseIPv4UDP(udp)
	if err != nil {
		t.Fatalf("ParseIPv4UDP: %v", err)
	}
	if !d.SrcIP.Equal(src) || !d.DstIP.Equal(dst) || d.SrcPort != 1234 || d.DstPort != 5000 {
		t.Fatalf("unexpected udp: %+v", d)
	}
	if !bytes.Equal(d.Payload, payload) {
		t.Fatal("udp payload mismatch")
	}

	// truncated / wrong protocol / fragmented
	if _, err := ParseIPv4(raw[:10]); err == nil {
		t.Fatal("expected error for short ipv4")
	}
	if _, err := ParseIPv4UDP(raw); err == nil {
		t.Fatal("expected error for non-UDP ipv4")
	}
	frag := append([]byte(nil), raw...)
	frag[6] |= 0x20 // MF bit
	if p, err := ParseIPv4(frag); err != nil || !p.Fragmented() {
		t.Fatalf("fragment flag not parsed: %+v err=%v", p, err)
	}
	if _, err := ParseIPv4UDP(udpWithFrag(udp)); err == nil {
		t.Fatal("expected error for fragmented UDP")
	}
}

func udpWithFrag(udp []byte) []byte {
	out := append([]byte(nil), udp...)
	out[6] |= 0x20
	return out
}

func TestBuildIPv4WithOptions(t *testing.T) {
	src := net.ParseIP("10.0.0.1").To4()
	dst := net.ParseIP("239.3.1.1").To4()
	opts := []byte{0x94, 0x04, 0x00, 0x00}
	raw, err := BuildIPv4WithOptions(src, dst, 2, 1, 0xc0, opts, []byte{1, 2, 3, 4})
	if err != nil {
		t.Fatalf("BuildIPv4WithOptions: %v", err)
	}
	if ihl := int(raw[0]&0x0f) * 4; ihl != 24 || raw[1] != 0xc0 {
		t.Fatalf("ihl=%d tos=%#x", ihl, raw[1])
	}
	if Checksum(raw[:24]) != 0 {
		t.Fatal("bad checksum with options")
	}
	p, err := ParseIPv4(raw)
	if err != nil {
		t.Fatalf("ParseIPv4 with options: %v", err)
	}
	if !bytes.Equal(p.Payload, []byte{1, 2, 3, 4}) {
		t.Fatalf("payload = %x", p.Payload)
	}
	if _, err := BuildIPv4WithOptions(src, dst, 2, 1, 0, []byte{1, 2, 3}, nil); err == nil {
		t.Fatal("expected unaligned option error")
	}
}

func TestIGMPPackets(t *testing.T) {
	group := net.ParseIP("239.3.1.1").To4()

	// report
	rep, err := BuildIGMPv2Report(group)
	if err != nil {
		t.Fatalf("BuildIGMPv2Report: %v", err)
	}
	if len(rep) != 8 || rep[0] != IGMPTypeReportV2 {
		t.Fatalf("unexpected report: %x", rep)
	}
	msg, err := ParseIGMP(rep)
	if err != nil {
		t.Fatalf("ParseIGMP report: %v", err)
	}
	if msg.Type != IGMPTypeReportV2 || !msg.Group.Equal(group) {
		t.Fatalf("unexpected report msg: %+v", msg)
	}

	// leave
	leave, err := BuildIGMPv2Leave(group)
	if err != nil {
		t.Fatalf("BuildIGMPv2Leave: %v", err)
	}
	msg, err = ParseIGMP(leave)
	if err != nil || msg.Type != IGMPTypeLeaveV2 || !msg.Group.Equal(group) {
		t.Fatalf("leave parse: %+v err=%v", msg, err)
	}

	// v2 query general
	q, err := BuildIGMPv2Query(net.IPv4zero.To4(), 10*time.Second)
	if err != nil {
		t.Fatalf("BuildIGMPv2Query: %v", err)
	}
	msg, err = ParseIGMP(q)
	if err != nil {
		t.Fatalf("ParseIGMP query: %v", err)
	}
	if msg.Type != IGMPTypeQuery || !msg.Group.Equal(net.IPv4zero.To4()) || msg.MaxRespTime != 10*time.Second || msg.Version != 2 {
		t.Fatalf("unexpected query msg: %+v", msg)
	}

	// v3 query general: code=0x00, group=0, resv/qrv=2, qqic=125, numsrc=0
	v3 := []byte{0x11, 0x64, 0x00, 0x00, 0, 0, 0, 0, 0x02, 125, 0x00, 0x00}
	setIGMPChecksum(v3)
	msg, err = ParseIGMP(v3)
	if err != nil {
		t.Fatalf("ParseIGMP v3: %v", err)
	}
	if msg.Type != IGMPTypeQuery || msg.Version != 3 || msg.MaxRespTime != 10*time.Second {
		t.Fatalf("unexpected v3 query: %+v", msg)
	}

	if _, err := ParseIGMP([]byte{0x16, 0, 0}); err == nil {
		t.Fatal("expected error for short igmp")
	}
}

func setIGMPChecksum(b []byte) {
	b[2], b[3] = 0, 0
	c := Checksum(b)
	b[2], b[3] = byte(c>>8), byte(c)
}

func TestBuildIGMPv2Frame(t *testing.T) {
	srcMAC, _ := net.ParseMAC("26:e3:48:e1:83:dd")
	srcIP := net.ParseIP("10.242.65.102").To4()
	group := net.ParseIP("239.3.1.1").To4()

	frame, err := BuildIGMPv2Frame(srcMAC, srcIP, group, IGMPTypeReportV2)
	if err != nil {
		t.Fatalf("BuildIGMPv2Frame: %v", err)
	}
	eth, err := ParseEthernet(frame)
	if err != nil {
		t.Fatalf("ParseEthernet: %v", err)
	}
	if eth.EtherType != EtherTypeIPv4 || eth.DstMAC.String() != "01:00:5e:03:01:01" || eth.SrcMAC.String() != srcMAC.String() {
		t.Fatalf("bad ethernet: %+v", eth)
	}
	ip, err := ParseIPv4(eth.Payload)
	if err != nil {
		t.Fatalf("ParseIPv4: %v", err)
	}
	if ip.Protocol != 2 || ip.TTL != 1 || !ip.SrcIP.Equal(srcIP) || !ip.DstIP.Equal(group) {
		t.Fatalf("bad ip: %+v", ip)
	}
	// RFC 2236: TOS 0xc0, Router Alert option (IP header 24 bytes), valid checksum.
	if eth.Payload[1] != 0xc0 {
		t.Fatalf("tos = %#x, want 0xc0", eth.Payload[1])
	}
	if ihl := int(eth.Payload[0]&0x0f) * 4; ihl != 24 {
		t.Fatalf("ip header length = %d, want 24 (Router Alert)", ihl)
	}
	if !bytes.Equal(eth.Payload[20:24], []byte{0x94, 0x04, 0x00, 0x00}) {
		t.Fatalf("missing Router Alert option: %x", eth.Payload[20:24])
	}
	if Checksum(eth.Payload[:24]) != 0 {
		t.Fatal("invalid ipv4 header checksum")
	}
	msg, err := ParseIGMP(ip.Payload)
	if err != nil || msg.Type != IGMPTypeReportV2 || !msg.Group.Equal(group) {
		t.Fatalf("bad igmp: %+v err=%v", msg, err)
	}

	// leave destination must be 224.0.0.2
	frame, err = BuildIGMPv2Frame(srcMAC, srcIP, group, IGMPTypeLeaveV2)
	if err != nil {
		t.Fatalf("BuildIGMPv2Frame leave: %v", err)
	}
	eth, _ = ParseEthernet(frame)
	ip, _ = ParseIPv4(eth.Payload)
	if ip.DstIP.String() != "224.0.0.2" || eth.DstMAC.String() != "01:00:5e:00:00:02" {
		t.Fatalf("bad leave dest: ip=%v mac=%v", ip.DstIP, eth.DstMAC)
	}
	if _, err := BuildIGMPv2Frame(srcMAC[:5], srcIP, group, IGMPTypeReportV2); err == nil {
		t.Fatal("expected mac length error")
	}
	if _, err := BuildIGMPv2Frame(srcMAC, net.ParseIP("224.0.0.1"), group, IGMPTypeReportV2); err == nil {
		t.Fatal("expected multicast source error")
	}
	if _, err := BuildIGMPv2Frame(srcMAC, srcIP, net.ParseIP("10.0.0.1"), IGMPTypeReportV2); err == nil {
		t.Fatal("expected non-multicast group error")
	}
}
