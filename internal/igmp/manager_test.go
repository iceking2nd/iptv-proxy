package igmp

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/iceking2nd/iptv-proxy/internal/packet"
)

type fakeSocket struct {
	mac      net.HardwareAddr
	mu       sync.Mutex
	writes   [][]byte
	frames   chan []byte
	writesCh chan struct{}
	closed   chan struct{}
	closeOne sync.Once
}

func newFakeSocket(mac net.HardwareAddr) *fakeSocket {
	return &fakeSocket{
		mac:      mac,
		frames:   make(chan []byte, 32),
		writesCh: make(chan struct{}, 128),
		closed:   make(chan struct{}),
	}
}

func (f *fakeSocket) ReadFrame(buf []byte) (int, error) {
	select {
	case fr := <-f.frames:
		return copy(buf, fr), nil
	case <-f.closed:
		return 0, net.ErrClosed
	}
}

func (f *fakeSocket) WriteFrame(frame []byte) error {
	f.mu.Lock()
	f.writes = append(f.writes, append([]byte(nil), frame...))
	f.mu.Unlock()
	select {
	case f.writesCh <- struct{}{}:
	default:
	}
	return nil
}

func (f *fakeSocket) HardwareAddr() net.HardwareAddr { return f.mac }

func (f *fakeSocket) Close() error {
	f.closeOne.Do(func() { close(f.closed) })
	return nil
}

func (f *fakeSocket) packets() [][]byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]byte(nil), f.writes...)
}

func waitPackets(t *testing.T, sock *fakeSocket, n int, timeout time.Duration) [][]byte {
	t.Helper()
	deadline := time.After(timeout)
	for {
		pkts := sock.packets()
		if len(pkts) >= n {
			return pkts
		}
		select {
		case <-sock.writesCh:
		case <-deadline:
			t.Fatalf("timed out waiting for %d packets, got %d", n, len(pkts))
		}
	}
}

func decodeIGMPFrame(t *testing.T, frame []byte) (net.HardwareAddr, net.IP, net.IP, packet.IGMPMessage) {
	t.Helper()
	eth, err := packet.ParseEthernet(frame)
	if err != nil {
		t.Fatalf("ParseEthernet: %v", err)
	}
	ip, err := packet.ParseIPv4(eth.Payload)
	if err != nil {
		t.Fatalf("ParseIPv4: %v", err)
	}
	igmp, err := packet.ParseIGMP(ip.Payload)
	if err != nil {
		t.Fatalf("ParseIGMP: %v", err)
	}
	return eth.SrcMAC, ip.SrcIP, ip.DstIP, igmp
}

func TestJoinSendsReportAndLeave(t *testing.T) {
	sockMAC, _ := net.ParseMAC("26:e3:48:e1:83:de")
	srcMAC, _ := net.ParseMAC("26:e3:48:e1:83:dd")
	sock := newFakeSocket(sockMAC)
	mgr := NewManager(sock, Config{
		SourceMAC:      srcMAC,
		ReportInterval: time.Hour,
		LeaveDelay:     80 * time.Millisecond,
		SendLeave:      true,
	})
	group := net.ParseIP("239.3.1.1").To4()

	if err := mgr.Join(group); err != nil {
		t.Fatalf("Join: %v", err)
	}
	time.Sleep(30 * time.Millisecond)
	if len(sock.packets()) != 0 {
		t.Fatal("report sent before source IP is known")
	}
	mgr.SetSourceIP(net.ParseIP("10.242.65.102"))
	pkts := waitPackets(t, sock, 1, time.Second)
	mac, srcIP, dstIP, msg := decodeIGMPFrame(t, pkts[0])
	if mac.String() != srcMAC.String() || srcIP.String() != "10.242.65.102" || dstIP.String() != "239.3.1.1" {
		t.Fatalf("unexpected report: mac=%v src=%v dst=%v", mac, srcIP, dstIP)
	}
	if msg.Type != packet.IGMPTypeReportV2 || !msg.Group.Equal(group) {
		t.Fatalf("unexpected igmp: %+v", msg)
	}

	// Reference counting: second join, one leave must not send leave.
	if err := mgr.Join(group); err != nil {
		t.Fatal(err)
	}
	mgr.Leave(group)
	time.Sleep(150 * time.Millisecond)
	if len(sock.packets()) != 1 {
		t.Fatalf("leave sent while still referenced: %d packets", len(sock.packets()))
	}

	mgr.Leave(group)
	pkts = waitPackets(t, sock, 2, time.Second)
	mac, srcIP, dstIP, msg = decodeIGMPFrame(t, pkts[1])
	if msg.Type != packet.IGMPTypeLeaveV2 || !msg.Group.Equal(group) {
		t.Fatalf("unexpected leave igmp: %+v", msg)
	}
	if dstIP.String() != "224.0.0.2" {
		t.Fatalf("leave dst = %v", dstIP)
	}
	if srcIP.String() != "10.242.65.102" || mac.String() != srcMAC.String() {
		t.Fatalf("leave src = %v %v", mac, srcIP)
	}
	if groups := mgr.JoinedGroups(); len(groups) != 0 {
		t.Fatalf("groups after leave: %v", groups)
	}
}

func TestReportsAndLeavesSentToAllReportSockets(t *testing.T) {
	mcMAC, _ := net.ParseMAC("26:e3:48:e1:83:dd")
	authMAC, _ := net.ParseMAC("26:e3:48:e1:83:de")
	srcMAC, _ := net.ParseMAC("26:e3:48:e1:83:df")
	mcSock := newFakeSocket(mcMAC)
	authSock := newFakeSocket(authMAC)
	mgr := NewManager(mcSock, Config{
		SourceMAC:      srcMAC,
		ReportInterval: time.Hour,
		LeaveDelay:     0,
		SendLeave:      true,
	})
	mgr.AddReportSocket(authSock)
	mgr.SetSourceIP(net.ParseIP("10.242.65.102"))
	group := net.ParseIP("239.3.1.20").To4()
	if err := mgr.Join(group); err != nil {
		t.Fatalf("Join: %v", err)
	}
	for name, sock := range map[string]*fakeSocket{"multicast": mcSock, "auth": authSock} {
		pkts := waitPackets(t, sock, 1, time.Second)
		mac, srcIP, dstIP, msg := decodeIGMPFrame(t, pkts[0])
		if mac.String() != srcMAC.String() || srcIP.String() != "10.242.65.102" || !dstIP.Equal(group) {
			t.Fatalf("%s report header mismatch: mac=%v src=%v dst=%v", name, mac, srcIP, dstIP)
		}
		if msg.Type != packet.IGMPTypeReportV2 || !msg.Group.Equal(group) {
			t.Fatalf("%s report igmp mismatch: %+v", name, msg)
		}
	}
	mgr.Leave(group)
	for name, sock := range map[string]*fakeSocket{"multicast": mcSock, "auth": authSock} {
		pkts := waitPackets(t, sock, 2, time.Second)
		_, _, dstIP, msg := decodeIGMPFrame(t, pkts[1])
		if msg.Type != packet.IGMPTypeLeaveV2 || !msg.Group.Equal(group) || dstIP.String() != "224.0.0.2" {
			t.Fatalf("%s leave mismatch: dst=%v msg=%+v", name, dstIP, msg)
		}
	}
}

func TestSetReportSocketsSupportsAuthOnly(t *testing.T) {
	mcMAC, _ := net.ParseMAC("26:e3:48:e1:83:dd")
	authMAC, _ := net.ParseMAC("26:e3:48:e1:83:de")
	srcMAC, _ := net.ParseMAC("26:e3:48:e1:83:df")
	mcSock := newFakeSocket(mcMAC)
	authSock := newFakeSocket(authMAC)
	mgr := NewManager(mcSock, Config{
		SourceMAC:      srcMAC,
		ReportInterval: time.Hour,
		LeaveDelay:     0,
		SendLeave:      true,
	})
	mgr.SetReportSockets(authSock)
	mgr.SetSourceIP(net.ParseIP("10.242.65.102"))
	group := net.ParseIP("239.3.1.21").To4()
	if err := mgr.Join(group); err != nil {
		t.Fatalf("Join: %v", err)
	}
	pkts := waitPackets(t, authSock, 1, time.Second)
	_, _, dstIP, msg := decodeIGMPFrame(t, pkts[0])
	if msg.Type != packet.IGMPTypeReportV2 || !msg.Group.Equal(group) || !dstIP.Equal(group) {
		t.Fatalf("auth report mismatch: dst=%v msg=%+v", dstIP, msg)
	}
	time.Sleep(30 * time.Millisecond)
	if got := len(mcSock.packets()); got != 0 {
		t.Fatalf("multicast socket should not receive reports in auth-only mode, got %d", got)
	}
	mgr.Leave(group)
	pkts = waitPackets(t, authSock, 2, time.Second)
	_, _, dstIP, msg = decodeIGMPFrame(t, pkts[1])
	if msg.Type != packet.IGMPTypeLeaveV2 || !msg.Group.Equal(group) || dstIP.String() != "224.0.0.2" {
		t.Fatalf("auth leave mismatch: dst=%v msg=%+v", dstIP, msg)
	}
	if got := len(mcSock.packets()); got != 0 {
		t.Fatalf("multicast socket should not receive leaves in auth-only mode, got %d", got)
	}
}

func TestRejoinCancelsPendingLeave(t *testing.T) {
	sock := newFakeSocket(nil)
	mgr := NewManager(sock, Config{
		SourceMAC:      sock.macOrTest(t),
		ReportInterval: time.Hour,
		LeaveDelay:     60 * time.Millisecond,
		SendLeave:      true,
	})
	mgr.SetSourceIP(net.ParseIP("10.242.65.102"))
	group := net.ParseIP("239.3.1.2").To4()
	if err := mgr.Join(group); err != nil {
		t.Fatal(err)
	}
	waitPackets(t, sock, 1, time.Second)
	mgr.Leave(group)
	if err := mgr.Join(group); err != nil { // cancels pending leave
		t.Fatal(err)
	}
	time.Sleep(120 * time.Millisecond)
	for _, raw := range sock.packets() {
		_, _, _, msg := decodeIGMPFrame(t, raw)
		if msg.Type == packet.IGMPTypeLeaveV2 {
			t.Fatal("leave was sent after rejoin")
		}
	}
	if len(mgr.JoinedGroups()) != 1 {
		t.Fatal("group should still be joined")
	}
}

func (f *fakeSocket) macOrTest(t *testing.T) net.HardwareAddr {
	t.Helper()
	mac, _ := net.ParseMAC("02:00:00:00:00:01")
	f.mac = mac
	return mac
}

func TestSetSourceIPResendsReports(t *testing.T) {
	sockMAC, _ := net.ParseMAC("02:00:00:00:00:02")
	sock := newFakeSocket(sockMAC)
	mgr := NewManager(sock, Config{ReportInterval: time.Hour})
	group := net.ParseIP("239.3.1.3").To4()
	if err := mgr.Join(group); err != nil {
		t.Fatal(err)
	}
	mgr.SetSourceIP(net.ParseIP("10.242.65.102"))
	pkts := waitPackets(t, sock, 1, time.Second)
	_, srcIP, _, _ := decodeIGMPFrame(t, pkts[0])
	if srcIP.String() != "10.242.65.102" {
		t.Fatalf("src ip = %v", srcIP)
	}
	mgr.SetSourceIP(net.ParseIP("10.242.65.103"))
	pkts = waitPackets(t, sock, 2, time.Second)
	_, srcIP, _, _ = decodeIGMPFrame(t, pkts[1])
	if srcIP.String() != "10.242.65.103" {
		t.Fatalf("updated src ip = %v", srcIP)
	}
}

func buildQueryFrame(t *testing.T, srcMAC net.HardwareAddr, srcIP, group net.IP) []byte {
	t.Helper()
	igmp, err := packet.BuildIGMPv2Query(group, 0)
	if err != nil {
		t.Fatal(err)
	}
	dstIP := net.IPv4(224, 0, 0, 1).To4()
	ip, err := packet.BuildIPv4(srcIP, dstIP, packet.ProtocolIGMP, 1, igmp)
	if err != nil {
		t.Fatal(err)
	}
	return packet.BuildEthernet(packet.MulticastMAC(dstIP), srcMAC, packet.EtherTypeIPv4, ip)
}

func TestRunRespondsToQueriesAndDispatchesUDP(t *testing.T) {
	sockMAC, _ := net.ParseMAC("02:00:00:00:00:03")
	sock := newFakeSocket(sockMAC)
	mgr := NewManager(sock, Config{
		SourceMAC:      sockMAC,
		ReportInterval: time.Hour,
		LeaveDelay:     50 * time.Millisecond,
		SendLeave:      true,
		MaxQueryDelay:  0,
	})
	groupA := net.ParseIP("239.3.1.10").To4()
	groupB := net.ParseIP("239.3.1.11").To4()
	mgr.SetSourceIP(net.ParseIP("10.242.65.102"))
	if err := mgr.Join(groupA); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Join(groupB); err != nil {
		t.Fatal(err)
	}
	waitPackets(t, sock, 2, time.Second)

	datagrams := make(chan struct {
		group net.IP
		port  uint16
		data  []byte
	}, 4)
	mgr.SetDatagramHandler(func(group net.IP, port uint16, payload []byte) {
		datagrams <- struct {
			group net.IP
			port  uint16
			data  []byte
		}{append(net.IP(nil), group...), port, append([]byte(nil), payload...)}
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- mgr.Run(ctx) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("Run did not return")
		}
	}()

	// Group-specific query for groupA only.
	querierMAC, _ := net.ParseMAC("02:aa:bb:cc:dd:ee")
	sock.frames <- buildQueryFrame(t, querierMAC, net.ParseIP("10.242.0.1"), groupA)
	pkts := waitPackets(t, sock, 3, time.Second)
	_, _, _, msg := decodeIGMPFrame(t, pkts[2])
	if msg.Type != packet.IGMPTypeReportV2 || !msg.Group.Equal(groupA) {
		t.Fatalf("unexpected query response: %+v", msg)
	}

	// Multicast UDP datagram with VLAN tag should be dispatched.
	srcIP := net.ParseIP("10.1.2.3").To4()
	udp, err := packet.BuildIPv4UDP(srcIP, groupA, 6000, 5000, 64, []byte{0x47, 1, 2, 3})
	if err != nil {
		t.Fatal(err)
	}
	eth := packet.BuildEthernet(packet.MulticastMAC(groupA), querierMAC, packet.EtherTypeIPv4, udp)
	tagged := make([]byte, 0, len(eth)+4)
	tagged = append(tagged, eth[:12]...)
	tagged = append(tagged, 0x81, 0x00, 0x0f, 0x9c) // VID 3996
	tagged = append(tagged, eth[12:]...)
	sock.frames <- tagged
	select {
	case d := <-datagrams:
		if d.group.String() != "239.3.1.10" || d.port != 5000 || len(d.data) != 4 || d.data[0] != 0x47 {
			t.Fatalf("unexpected datagram: %+v", d)
		}
	case <-time.After(time.Second):
		t.Fatal("datagram not dispatched")
	}
}

func TestJoinValidation(t *testing.T) {
	sockMAC, _ := net.ParseMAC("02:00:00:00:00:04")
	mgr := NewManager(newFakeSocket(sockMAC), Config{ReportInterval: time.Hour})
	if err := mgr.Join(net.ParseIP("10.0.0.1")); err == nil {
		t.Fatal("expected error for unicast group")
	}
	if err := mgr.Join(net.ParseIP("239.1.1.1")); err != nil {
		t.Fatalf("valid group rejected: %v", err)
	}
}
