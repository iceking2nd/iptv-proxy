package proxy

import (
	"encoding/binary"
	"errors"
	"net"
	"sync"
	"testing"
	"time"
)

type fakeIGMP struct {
	mu      sync.Mutex
	joins   []string
	leaves  []string
	joinErr error
}

func (f *fakeIGMP) Join(g net.IP) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.joinErr != nil {
		return f.joinErr
	}
	f.joins = append(f.joins, g.String())
	return nil
}

func (f *fakeIGMP) Leave(g net.IP) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.leaves = append(f.leaves, g.String())
}

func (f *fakeIGMP) counts() (joins, leaves []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.joins...), append([]string(nil), f.leaves...)
}

func TestSubscribeFanoutAndLeave(t *testing.T) {
	ig := &fakeIGMP{}
	mgr := NewManager(ig, Config{BufferSize: 16, MaxClients: 4})
	group := net.ParseIP("239.3.1.1").To4()

	sub1, err := mgr.Subscribe(group, 5000)
	if err != nil {
		t.Fatalf("Subscribe 1: %v", err)
	}
	sub2, err := mgr.Subscribe(group, 5000)
	if err != nil {
		t.Fatalf("Subscribe 2: %v", err)
	}
	joins, _ := ig.counts()
	if len(joins) != 1 || joins[0] != "239.3.1.1" {
		t.Fatalf("joins = %v, want one join", joins)
	}
	if mgr.TotalClients() != 2 {
		t.Fatalf("total clients = %d", mgr.TotalClients())
	}

	mgr.HandleDatagram(group, 5000, []byte("packet-1"))
	mgr.HandleDatagram(group, 5000, []byte("packet-2"))
	for i, sub := range []*Subscription{sub1, sub2} {
		for _, want := range []string{"packet-1", "packet-2"} {
			select {
			case got := <-sub.C():
				if string(got) != want {
					t.Fatalf("sub%d got %q want %q", i+1, got, want)
				}
			case <-time.After(time.Second):
				t.Fatalf("sub%d did not receive %q", i+1, want)
			}
		}
	}
	// Different port must not receive.
	mgr.HandleDatagram(group, 5001, []byte("other-port"))
	select {
	case got := <-sub1.C():
		t.Fatalf("received unexpected datagram %q", got)
	default:
	}

	status := mgr.Status()
	if len(status) != 1 || status[0].Clients != 2 || status[0].Packets != 2 || status[0].Bytes != 16 {
		t.Fatalf("unexpected status: %+v", status)
	}

	mgr.Unsubscribe(sub1)
	_, leaves := ig.counts()
	if len(leaves) != 0 {
		t.Fatalf("leave called too early: %v", leaves)
	}
	select {
	case <-sub1.Done():
	default:
		t.Fatal("sub1 done channel not closed")
	}
	mgr.Unsubscribe(sub1) // idempotent
	if mgr.TotalClients() != 1 {
		t.Fatalf("total clients after first unsubscribe = %d", mgr.TotalClients())
	}
	mgr.Unsubscribe(sub2)
	joins, leaves = ig.counts()
	if len(joins) != 1 || len(leaves) != 1 || leaves[0] != "239.3.1.1" {
		t.Fatalf("joins=%v leaves=%v", joins, leaves)
	}
	if mgr.TotalClients() != 0 || len(mgr.Status()) != 0 {
		t.Fatalf("manager not empty: clients=%d status=%+v", mgr.TotalClients(), mgr.Status())
	}
}

func TestSameGroupDifferentPorts(t *testing.T) {
	ig := &fakeIGMP{}
	mgr := NewManager(ig, Config{BufferSize: 8})
	group := net.ParseIP("239.3.1.2").To4()
	s1, err := mgr.Subscribe(group, 5000)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := mgr.Subscribe(group, 5001)
	if err != nil {
		t.Fatal(err)
	}
	joins, _ := ig.counts()
	if len(joins) != 2 {
		t.Fatalf("expected two joins (one per session), got %v", joins)
	}
	mgr.HandleDatagram(group, 5000, []byte("a"))
	mgr.HandleDatagram(group, 5001, []byte("b"))
	if got := <-s1.C(); string(got) != "a" {
		t.Fatalf("s1 got %q", got)
	}
	select {
	case got := <-s1.C():
		t.Fatalf("s1 got extra %q", got)
	default:
	}
	if got := <-s2.C(); string(got) != "b" {
		t.Fatalf("s2 got %q", got)
	}
	mgr.Unsubscribe(s1)
	mgr.Unsubscribe(s2)
	_, leaves := ig.counts()
	if len(leaves) != 2 {
		t.Fatalf("expected two leaves, got %v", leaves)
	}
}

func TestSlowSubscriberDropsOldest(t *testing.T) {
	ig := &fakeIGMP{}
	mgr := NewManager(ig, Config{BufferSize: 4})
	group := net.ParseIP("239.3.1.3").To4()
	sub, err := mgr.Subscribe(group, 5000)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uint32(i))
		mgr.HandleDatagram(group, 5000, b[:])
	}
	status := mgr.Status()
	if len(status) != 1 || status[0].Dropped != 6 || status[0].Packets != 10 {
		t.Fatalf("unexpected drop stats: %+v", status[0])
	}
	var got []uint32
	for len(sub.C()) > 0 {
		b := <-sub.C()
		got = append(got, binary.BigEndian.Uint32(b))
	}
	want := []uint32{6, 7, 8, 9}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
	mgr.Unsubscribe(sub)
}

func TestSubscribeValidationAndJoinFailure(t *testing.T) {
	ig := &fakeIGMP{joinErr: errors.New("boom")}
	mgr := NewManager(ig, Config{BufferSize: 8, MaxClients: 1})
	if _, err := mgr.Subscribe(net.ParseIP("10.0.0.1"), 5000); err == nil {
		t.Fatal("expected non-multicast group error")
	}
	if _, err := mgr.Subscribe(net.ParseIP("239.3.1.4").To4(), 0); err == nil {
		t.Fatal("expected invalid port error")
	}
	if _, err := mgr.Subscribe(net.ParseIP("239.3.1.4").To4(), 5000); err == nil {
		t.Fatal("expected IGMP join error")
	}
	if mgr.TotalClients() != 0 || len(mgr.Status()) != 0 {
		t.Fatal("failed subscribe leaked state")
	}

	ig.joinErr = nil
	sub, err := mgr.Subscribe(net.ParseIP("239.3.1.4").To4(), 5000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Subscribe(net.ParseIP("239.3.1.5").To4(), 5000); !errors.Is(err, ErrTooManyClients) {
		t.Fatalf("expected ErrTooManyClients, got %v", err)
	}
	mgr.Unsubscribe(sub)
}

func TestUnsubscribeBeforeAnyData(t *testing.T) {
	ig := &fakeIGMP{}
	mgr := NewManager(ig, Config{BufferSize: 4})
	sub, err := mgr.Subscribe(net.ParseIP("239.3.1.6").To4(), 5000)
	if err != nil {
		t.Fatal(err)
	}
	mgr.Unsubscribe(sub)
	select {
	case <-sub.Done():
	case <-time.After(time.Second):
		t.Fatal("done not closed")
	}
}
