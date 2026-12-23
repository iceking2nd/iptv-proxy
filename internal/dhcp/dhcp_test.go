package dhcp

import (
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"sync"
	"testing"
	"time"
)

func testMAC(t *testing.T) net.HardwareAddr {
	t.Helper()
	mac, err := net.ParseMAC("26:e3:48:e1:83:dd")
	if err != nil {
		t.Fatal(err)
	}
	return mac
}

func TestMessageMarshalParse(t *testing.T) {
	mac := testMAC(t)
	m := NewMessage(mac, 0x12345678)
	m.Flags = 0x8000
	m.SetMessageType(MessageDiscover)
	m.SetOption(OptionClientID, append([]byte{1}, mac...))
	m.SetOption(OptionHostname, []byte("test-host"))
	m.SetOption(OptionParameterRequestList, []byte{OptionSubnetMask, OptionRouter})

	raw, err := m.Marshal()
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if len(raw) < MinMessageLen {
		t.Fatalf("message too short: %d", len(raw))
	}
	got, err := ParseMessage(raw)
	if err != nil {
		t.Fatalf("ParseMessage: %v", err)
	}
	if got.Op != 1 || got.HType != 1 || got.HLen != 6 || got.XID != 0x12345678 || got.Flags != 0x8000 {
		t.Fatalf("fixed fields mismatch: %+v", got)
	}
	if !bytes.Equal(got.CHAddr, mac) {
		t.Fatalf("chaddr = %v", got.CHAddr)
	}
	mt, ok := got.MessageType()
	if !ok || mt != MessageDiscover {
		t.Fatalf("message type = %v ok=%v", mt, ok)
	}
	if v, ok := got.Option(OptionHostname); !ok || string(v) != "test-host" {
		t.Fatalf("hostname option = %q", v)
	}

	if _, err := ParseMessage(raw[:100]); err == nil {
		t.Fatal("expected short message error")
	}
	bad := append([]byte(nil), raw...)
	bad[236] = 0
	if _, err := ParseMessage(bad); err == nil {
		t.Fatal("expected bad cookie error")
	}
	trunc := raw[:240]
	trunc = append(trunc, 53, 1) // option without value
	if _, err := ParseMessage(trunc); err == nil {
		t.Fatal("expected truncated option error")
	}
}

func TestLeaseFromAck(t *testing.T) {
	now := time.Unix(1000, 0).UTC()
	msg := &Message{YIAddr: net.ParseIP("10.242.65.102").To4(), Options: map[uint8][]byte{}}
	msg.SetOption(OptionServerID, net.ParseIP("10.242.0.1").To4())
	msg.SetOption(OptionSubnetMask, []byte{255, 255, 128, 0})
	msg.SetOption(OptionRouter, MarshalOptionIPs(net.ParseIP("10.242.0.1")))
	msg.SetOption(OptionDNS, MarshalOptionIPs(net.ParseIP("210.13.31.253"), net.ParseIP("210.13.31.254")))
	msg.SetOption(OptionLeaseTime, MarshalOptionUint32(1800))
	msg.SetOption(OptionT1, MarshalOptionUint32(600))
	msg.SetOption(OptionT2, MarshalOptionUint32(1200))

	l, err := leaseFromAck(msg, nil, now)
	if err != nil {
		t.Fatalf("leaseFromAck: %v", err)
	}
	if l.IP.String() != "10.242.65.102" || l.ServerID.String() != "10.242.0.1" {
		t.Fatalf("unexpected lease: %+v", l)
	}
	if l.SubnetMask.String() != "ffff8000" || l.Router.String() != "10.242.0.1" || len(l.DNS) != 2 {
		t.Fatalf("unexpected network options: %+v", l)
	}
	if l.LeaseTime != 1800*time.Second || l.T1 != 600*time.Second || l.T2 != 1200*time.Second {
		t.Fatalf("unexpected timers: %+v", l)
	}
	if !l.ExpiresAt().Equal(now.Add(1800 * time.Second)) {
		t.Fatalf("expires = %v", l.ExpiresAt())
	}

	msg2 := &Message{YIAddr: net.ParseIP("10.0.0.2").To4(), Options: map[uint8][]byte{}}
	l2, err := leaseFromAck(msg2, net.ParseIP("10.0.0.1"), now)
	if err != nil {
		t.Fatal(err)
	}
	if l2.LeaseTime != time.Hour || l2.T1 != 30*time.Minute || l2.T2 != 52*time.Minute+30*time.Second {
		t.Fatalf("default timers wrong: %+v", l2)
	}
	if l2.ServerID.String() != "10.0.0.1" || l2.SubnetMask.String() != "ffffff00" {
		t.Fatalf("defaults wrong: %+v", l2)
	}

	msgNoIP := &Message{YIAddr: net.IPv4zero.To4(), Options: map[uint8][]byte{}}
	if _, err := leaseFromAck(msgNoIP, nil, now); err == nil {
		t.Fatal("expected error for zero yiaddr")
	}
}

type sentPacket struct {
	dst net.IP
	msg *Message
	raw []byte
}

type fakeTransport struct {
	mu      sync.Mutex
	sent    []sentPacket
	replies chan []byte
	closed  chan struct{}
	once    sync.Once
	handler func(sentPacket) *Message
}

func newFakeTransport(handler func(sentPacket) *Message) *fakeTransport {
	return &fakeTransport{
		replies: make(chan []byte, 16),
		closed:  make(chan struct{}),
		handler: handler,
	}
}

func (f *fakeTransport) Send(ctx context.Context, dst net.IP, payload []byte) error {
	msg, err := ParseMessage(payload)
	if err != nil {
		return err
	}
	sp := sentPacket{dst: append(net.IP(nil), dst...), msg: msg, raw: append([]byte(nil), payload...)}
	f.mu.Lock()
	f.sent = append(f.sent, sp)
	f.mu.Unlock()
	if f.handler != nil {
		if reply := f.handler(sp); reply != nil {
			raw, err := reply.Marshal()
			if err != nil {
				return err
			}
			select {
			case f.replies <- raw:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	return nil
}

func (f *fakeTransport) Receive(ctx context.Context) ([]byte, error) {
	select {
	case b := <-f.replies:
		return b, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-f.closed:
		return nil, net.ErrClosed
	}
}

func (f *fakeTransport) Close() error {
	f.once.Do(func() { close(f.closed) })
	return nil
}

func (f *fakeTransport) packets() []sentPacket {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sentPacket(nil), f.sent...)
}

func makeReply(req *Message, msgType MessageType, yiaddr net.IP, leaseSec uint32, server net.IP) *Message {
	r := &Message{
		Op:      2,
		HType:   req.HType,
		HLen:    req.HLen,
		XID:     req.XID,
		Flags:   req.Flags,
		CIAddr:  net.IPv4zero.To4(),
		YIAddr:  net.IPv4zero.To4(),
		SIAddr:  net.IPv4zero.To4(),
		GIAddr:  net.IPv4zero.To4(),
		CHAddr:  append(net.HardwareAddr(nil), req.CHAddr...),
		Options: map[uint8][]byte{},
	}
	if yiaddr != nil {
		r.YIAddr = yiaddr.To4()
	}
	r.SetMessageType(msgType)
	if server != nil {
		r.SetOption(OptionServerID, server.To4())
	}
	if msgType == MessageACK && yiaddr != nil {
		r.SetOption(OptionSubnetMask, []byte{255, 255, 128, 0})
		r.SetOption(OptionRouter, MarshalOptionIPs(server))
		r.SetOption(OptionLeaseTime, MarshalOptionUint32(leaseSec))
	}
	return r
}

func TestClientAcquireRenewRelease(t *testing.T) {
	mac := testMAC(t)
	server := net.ParseIP("10.242.0.1").To4()
	leasedIP := net.ParseIP("10.242.65.102").To4()

	tr := newFakeTransport(func(sp sentPacket) *Message {
		mt, _ := sp.msg.MessageType()
		switch mt {
		case MessageDiscover:
			return makeReply(sp.msg, MessageOffer, leasedIP, 1, server)
		case MessageRequest:
			return makeReply(sp.msg, MessageACK, leasedIP, 1, server)
		}
		return nil
	})
	leaseCh := make(chan Lease, 8)
	configured := make(chan net.IP, 4)
	client, err := NewClient(Config{
		MAC:           mac,
		Hostname:      "iptv-proxy",
		RetryInterval: 50 * time.Millisecond,
		ReleaseOnExit: true,
		OnLease:       func(l Lease) { leaseCh <- l },
		OnConfigure: func(ip net.IP, mask net.IPMask) error {
			configured <- ip
			return nil
		},
	}, tr)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- client.Run(ctx) }()

	first := receiveLease(t, leaseCh)
	if first.IP.String() != "10.242.65.102" || first.ServerID.String() != "10.242.0.1" {
		t.Fatalf("unexpected first lease: %+v", first)
	}
	select {
	case ip := <-configured:
		if ip.String() != "10.242.65.102" {
			t.Fatalf("configured ip = %v", ip)
		}
	case <-time.After(time.Second):
		t.Fatal("OnConfigure not called")
	}
	if l, ok := client.CurrentLease(); !ok || l.IP.String() != "10.242.65.102" {
		t.Fatalf("CurrentLease = %+v ok=%v", l, ok)
	}

	// Wait for renewal (T1 = lease/2 = 500ms).
	second := receiveLeaseTimeout(t, leaseCh, 2*time.Second)
	if second.IP.String() != "10.242.65.102" {
		t.Fatalf("unexpected renewed lease: %+v", second)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop")
	}

	pkts := tr.packets()
	if len(pkts) < 4 {
		t.Fatalf("expected at least 4 sent packets (disc/req/renew/release), got %d", len(pkts))
	}
	discover := pkts[0]
	if discover.msg.Flags != 0x8000 || discover.dst.String() != "255.255.255.255" {
		t.Fatalf("bad discover flags/dst: %v flags=%#x", discover.dst, discover.msg.Flags)
	}
	reqSel := pkts[1]
	if v, ok := reqSel.msg.Option(OptionRequestedIP); !ok || !bytes.Equal(v, leasedIP) {
		t.Fatalf("selecting request missing requested ip: %x", v)
	}
	if v, ok := reqSel.msg.Option(OptionServerID); !ok || !bytes.Equal(v, server) {
		t.Fatalf("selecting request missing server id: %x", v)
	}
	// find renew request (Request with ciaddr set and no option 50)
	var renew *sentPacket
	for i := range pkts {
		mt, _ := pkts[i].msg.MessageType()
		if mt == MessageRequest && !pkts[i].msg.CIAddr.Equal(net.IPv4zero) {
			renew = &pkts[i]
			break
		}
	}
	if renew == nil {
		t.Fatal("no renew request observed")
	}
	if !renew.msg.CIAddr.Equal(leasedIP) || renew.dst.String() != "10.242.0.1" {
		t.Fatalf("bad renew request: ciaddr=%v dst=%v", renew.msg.CIAddr, renew.dst)
	}
	if _, ok := renew.msg.Option(OptionRequestedIP); ok {
		t.Fatal("renew request must not contain option 50")
	}
	last := pkts[len(pkts)-1]
	if mt, _ := last.msg.MessageType(); mt != MessageRelease {
		t.Fatalf("last packet type = %d, want release", mt)
	}
	if !last.msg.CIAddr.Equal(leasedIP) {
		t.Fatalf("release ciaddr = %v", last.msg.CIAddr)
	}
}

func TestClientRetriesDiscover(t *testing.T) {
	mac := testMAC(t)
	tr := newFakeTransport(func(sentPacket) *Message { return nil })
	client, err := NewClient(Config{MAC: mac, RetryInterval: 25 * time.Millisecond}, tr)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 110*time.Millisecond)
	defer cancel()
	if err := client.Run(ctx); err != nil {
		t.Fatalf("Run: %v", err)
	}
	pkts := tr.packets()
	if len(pkts) < 2 {
		t.Fatalf("expected retransmissions, got %d", len(pkts))
	}
	for _, sp := range pkts {
		if mt, _ := sp.msg.MessageType(); mt != MessageDiscover {
			t.Fatalf("unexpected packet type %d", mt)
		}
		if sp.msg.XID != pkts[0].msg.XID {
			t.Fatal("retransmitted discover should reuse xid")
		}
	}
}

func TestClientNakRestartsDiscovery(t *testing.T) {
	mac := testMAC(t)
	server := net.ParseIP("10.242.0.1").To4()
	leasedIP := net.ParseIP("10.242.65.102").To4()
	var discoverCount, requestCount int
	var mu sync.Mutex
	tr := newFakeTransport(func(sp sentPacket) *Message {
		mu.Lock()
		defer mu.Unlock()
		mt, _ := sp.msg.MessageType()
		switch mt {
		case MessageDiscover:
			discoverCount++
			return makeReply(sp.msg, MessageOffer, leasedIP, 60, server)
		case MessageRequest:
			requestCount++
			if requestCount == 1 {
				return makeReply(sp.msg, MessageNAK, nil, 0, server)
			}
			return makeReply(sp.msg, MessageACK, leasedIP, 60, server)
		}
		return nil
	})
	leaseCh := make(chan Lease, 4)
	client, err := NewClient(Config{
		MAC:           mac,
		RetryInterval: 30 * time.Millisecond,
		OnLease:       func(l Lease) { leaseCh <- l },
	}, tr)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = client.Run(ctx) }()
	receiveLeaseTimeout(t, leaseCh, 2*time.Second)
	cancel()
	mu.Lock()
	dc, rc := discoverCount, requestCount
	mu.Unlock()
	if dc < 2 || rc < 2 {
		t.Fatalf("expected rediscovery after NAK, discover=%d request=%d", dc, rc)
	}
}

func receiveLease(t *testing.T, ch <-chan Lease) Lease {
	t.Helper()
	return receiveLeaseTimeout(t, ch, time.Second)
}

func receiveLeaseTimeout(t *testing.T, ch <-chan Lease, d time.Duration) Lease {
	t.Helper()
	select {
	case l := <-ch:
		return l
	case <-time.After(d):
		t.Fatal("timed out waiting for lease callback")
		return Lease{}
	}
}

var _ = binary.BigEndian
