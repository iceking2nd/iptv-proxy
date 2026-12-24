package igmp

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"slices"
	"sync"
	"time"

	"github.com/iceking2nd/iptv-proxy/internal/logging"
	"github.com/iceking2nd/iptv-proxy/internal/packet"
)

// FrameSocket is the raw Ethernet socket abstraction used for IGMP and multicast.
type FrameSocket interface {
	ReadFrame(buf []byte) (int, error)
	WriteFrame(frame []byte) error
	HardwareAddr() net.HardwareAddr
	Close() error
}

// Config configures the IGMP manager.
type Config struct {
	SourceMAC      net.HardwareAddr
	ReportInterval time.Duration
	LeaveDelay     time.Duration
	MaxQueryDelay  time.Duration
	SendLeave      bool
}

type groupState struct {
	group      net.IP
	refs       int
	leaveTimer *time.Timer
}

// Manager maintains IGMPv2 memberships and dispatches received multicast UDP datagrams.
type Manager struct {
	sock FrameSocket
	cfg  Config

	mu          sync.Mutex
	srcMAC      net.HardwareAddr
	sourceIP    net.IP
	groups      map[string]*groupState
	onData      func(group net.IP, port uint16, payload []byte)
	reportSocks []FrameSocket

	randInt func(int64) int64
}

// NewManager creates an IGMP manager for a frame socket.
func NewManager(sock FrameSocket, cfg Config) *Manager {
	if cfg.ReportInterval <= 0 {
		cfg.ReportInterval = 30 * time.Second
	}
	if cfg.LeaveDelay < 0 {
		cfg.LeaveDelay = 0
	}
	mac := append(net.HardwareAddr(nil), cfg.SourceMAC...)
	if len(mac) != 6 && sock != nil {
		mac = append(net.HardwareAddr(nil), sock.HardwareAddr()...)
	}
	var reportSocks []FrameSocket
	if sock != nil {
		reportSocks = append(reportSocks, sock)
	}
	return &Manager{
		sock:        sock,
		cfg:         cfg,
		srcMAC:      mac,
		groups:      make(map[string]*groupState),
		reportSocks: reportSocks,
		randInt:     rand.Int64N,
	}
}

// AddReportSocket adds another interface socket on which IGMP reports and leaves are sent.
func (m *Manager) AddReportSocket(sock FrameSocket) {
	if sock == nil {
		return
	}
	m.mu.Lock()
	m.reportSocks = append(m.reportSocks, sock)
	m.mu.Unlock()
}

// SetReportSockets replaces the sockets on which IGMP reports and leaves are sent.
// Nil and duplicate sockets are ignored.
func (m *Manager) SetReportSockets(socks ...FrameSocket) {
	filtered := make([]FrameSocket, 0, len(socks))
	for _, sock := range socks {
		if sock == nil || slices.Contains(filtered, sock) {
			continue
		}
		filtered = append(filtered, sock)
	}
	m.mu.Lock()
	m.reportSocks = filtered
	m.mu.Unlock()
}

func (m *Manager) currentReportSockets() []FrameSocket {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]FrameSocket(nil), m.reportSocks...)
}

// SetDatagramHandler registers the callback for received multicast UDP payloads.
func (m *Manager) SetDatagramHandler(fn func(group net.IP, port uint16, payload []byte)) {
	m.mu.Lock()
	m.onData = fn
	m.mu.Unlock()
}

// SourceIP returns the current IGMP source IPv4 address.
func (m *Manager) SourceIP() net.IP {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append(net.IP(nil), m.sourceIP...)
}

// SetSourceIP sets the IGMP report source IPv4 and re-announces active groups.
func (m *Manager) SetSourceIP(ip net.IP) {
	v4 := ip.To4()
	if v4 == nil || v4.IsUnspecified() || v4.IsMulticast() {
		logging.WithFunc(0).WithField("ip", fmt.Sprint(ip)).Warn("ignoring invalid IGMP source IP")
		return
	}
	m.mu.Lock()
	old := m.sourceIP
	if old != nil && old.Equal(v4) {
		m.mu.Unlock()
		return
	}
	m.sourceIP = append(net.IP(nil), v4...)
	active := make([]net.IP, 0, len(m.groups))
	for _, g := range m.groups {
		if g.leaveTimer == nil {
			active = append(active, append(net.IP(nil), g.group...))
		}
	}
	m.mu.Unlock()
	logging.WithFunc(0).WithFields(map[string]any{
		"old_ip": old.String(),
		"new_ip": v4.String(),
	}).Info("IGMP source IP updated")
	for _, g := range active {
		m.sendReport(g)
	}
}

// Join adds a reference to group and sends an IGMPv2 report on first join.
func (m *Manager) Join(group net.IP) error {
	g4 := group.To4()
	if g4 == nil || !g4.IsMulticast() {
		return fmt.Errorf("igmp: multicast ipv4 group required, got %v", group)
	}
	key := g4.String()
	m.mu.Lock()
	st, ok := m.groups[key]
	if ok {
		if st.leaveTimer != nil {
			st.leaveTimer.Stop()
			st.leaveTimer = nil
		}
		st.refs++
		m.mu.Unlock()
		logging.WithFunc(0).WithFields(map[string]any{"group": key, "refs": st.refs}).Debug("IGMP group reference added")
		return nil
	}
	st = &groupState{group: append(net.IP(nil), g4...), refs: 1}
	m.groups[key] = st
	m.mu.Unlock()
	logging.WithFunc(0).WithField("group", key).Info("IGMP join")
	m.sendReport(g4)
	return nil
}

// Leave removes a reference from group, sending Leave after the delay on last leave.
func (m *Manager) Leave(group net.IP) {
	g4 := group.To4()
	if g4 == nil {
		return
	}
	key := g4.String()
	m.mu.Lock()
	st, ok := m.groups[key]
	if !ok {
		m.mu.Unlock()
		return
	}
	if st.refs > 1 {
		st.refs--
		refs := st.refs
		m.mu.Unlock()
		logging.WithFunc(0).WithFields(map[string]any{"group": key, "refs": refs}).Debug("IGMP group reference removed")
		return
	}
	st.refs = 0
	delay := m.cfg.LeaveDelay
	if delay <= 0 {
		delete(m.groups, key)
		m.mu.Unlock()
		if m.cfg.SendLeave {
			m.sendLeave(g4)
		}
		logging.WithFunc(0).WithField("group", key).Info("IGMP leave")
		return
	}
	if st.leaveTimer == nil {
		st.leaveTimer = time.AfterFunc(delay, func() { m.finalizeLeave(g4) })
	}
	m.mu.Unlock()
	logging.WithFunc(0).WithFields(map[string]any{"group": key, "delay": delay.String()}).Debug("IGMP leave scheduled")
}

func (m *Manager) finalizeLeave(group net.IP) {
	key := group.To4().String()
	m.mu.Lock()
	st, ok := m.groups[key]
	if !ok || st.refs > 0 {
		m.mu.Unlock()
		return
	}
	delete(m.groups, key)
	m.mu.Unlock()
	if m.cfg.SendLeave {
		m.sendLeave(group)
	}
	logging.WithFunc(0).WithField("group", key).Info("IGMP leave")
}

// JoinedGroups returns currently joined groups.
func (m *Manager) JoinedGroups() []net.IP {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]net.IP, 0, len(m.groups))
	for _, st := range m.groups {
		if st.refs > 0 {
			out = append(out, append(net.IP(nil), st.group...))
		}
	}
	return out
}

func (m *Manager) isJoined(group net.IP) bool {
	key := group.To4().String()
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.groups[key]
	return ok && st.refs > 0
}

// Run reads frames and services IGMP until ctx is cancelled.
func (m *Manager) Run(ctx context.Context) error {
	defer func() { _ = m.sock.Close() }()
	frames := make(chan []byte, 64)
	readErr := make(chan error, 1)
	go m.readLoop(ctx, frames, readErr)
	ticker := time.NewTicker(m.cfg.ReportInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-readErr:
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		case frame := <-frames:
			m.handleFrame(frame)
		case <-ticker.C:
			m.sendPeriodicReports()
		}
	}
}

func (m *Manager) readLoop(ctx context.Context, frames chan<- []byte, errCh chan<- error) {
	buf := make([]byte, 65536)
	for {
		n, err := m.sock.ReadFrame(buf)
		if err != nil {
			select {
			case errCh <- err:
			case <-ctx.Done():
			}
			return
		}
		if n <= 0 {
			continue
		}
		cp := make([]byte, n)
		copy(cp, buf[:n])
		select {
		case frames <- cp:
		case <-ctx.Done():
			return
		}
	}
}

func (m *Manager) handleFrame(frame []byte) {
	eth, err := packet.ParseEthernet(frame)
	if err != nil {
		logging.WithFunc(0).WithError(err).Debug("drop malformed ethernet frame")
		return
	}
	if eth.EtherType != packet.EtherTypeIPv4 {
		return
	}
	ip, err := packet.ParseIPv4(eth.Payload)
	if err != nil {
		logging.WithFunc(0).WithError(err).Debug("drop malformed ipv4 packet")
		return
	}
	switch ip.Protocol {
	case packet.ProtocolIGMP:
		msg, err := packet.ParseIGMP(ip.Payload)
		if err != nil {
			logging.WithFunc(0).WithError(err).Debug("drop malformed igmp message")
			return
		}
		m.handleIGMP(msg)
	case 17:
		if !ip.DstIP.IsMulticast() || ip.Fragmented() {
			return
		}
		udp, err := packet.ParseIPv4UDP(eth.Payload)
		if err != nil {
			logging.WithFunc(0).WithError(err).Debug("drop malformed udp datagram")
			return
		}
		m.mu.Lock()
		handler := m.onData
		m.mu.Unlock()
		if handler != nil {
			handler(append(net.IP(nil), udp.DstIP...), udp.DstPort, udp.Payload)
		}
	}
}

func (m *Manager) handleIGMP(msg packet.IGMPMessage) {
	if msg.Type != packet.IGMPTypeQuery {
		return
	}
	queryGroup := msg.Group.To4()
	var targets []net.IP
	m.mu.Lock()
	for _, st := range m.groups {
		if st.refs <= 0 {
			continue
		}
		if queryGroup == nil || queryGroup.IsUnspecified() || st.group.Equal(queryGroup) {
			targets = append(targets, append(net.IP(nil), st.group...))
		}
	}
	m.mu.Unlock()
	if len(targets) == 0 {
		return
	}
	maxDelay := msg.MaxRespTime
	if m.cfg.MaxQueryDelay > 0 && maxDelay > m.cfg.MaxQueryDelay {
		maxDelay = m.cfg.MaxQueryDelay
	}
	if maxDelay < 0 {
		maxDelay = 0
	}
	logging.WithFunc(0).WithFields(map[string]any{
		"query_group": fmt.Sprint(msg.Group),
		"max_delay":   maxDelay.String(),
		"groups":      len(targets),
	}).Debug("IGMP query received")
	for _, g := range targets {
		group := g
		if maxDelay <= 0 {
			m.sendReport(group)
			continue
		}
		delay := time.Duration(m.randInt(int64(maxDelay) + 1))
		time.AfterFunc(delay, func() {
			if m.isJoined(group) {
				m.sendReport(group)
			}
		})
	}
}

func (m *Manager) sendPeriodicReports() {
	m.mu.Lock()
	groups := make([]net.IP, 0, len(m.groups))
	for _, st := range m.groups {
		if st.refs > 0 && st.leaveTimer == nil {
			groups = append(groups, append(net.IP(nil), st.group...))
		}
	}
	m.mu.Unlock()
	for _, g := range groups {
		m.sendReport(g)
	}
}

func (m *Manager) frameContext() (net.IP, net.HardwareAddr, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sourceIP == nil {
		return nil, nil, false
	}
	return append(net.IP(nil), m.sourceIP...), append(net.HardwareAddr(nil), m.srcMAC...), true
}

func (m *Manager) sendReport(group net.IP) {
	srcIP, srcMAC, ok := m.frameContext()
	if !ok {
		logging.WithFunc(0).WithField("group", group.String()).Debug("skip IGMP report: source IP not ready")
		return
	}
	frame, err := packet.BuildIGMPv2Frame(srcMAC, srcIP, group, packet.IGMPTypeReportV2)
	if err != nil {
		logging.WithFunc(0).WithError(err).WithField("group", group.String()).Error("build IGMP report failed")
		return
	}
	socks := m.currentReportSockets()
	for _, sock := range socks {
		if err := sock.WriteFrame(frame); err != nil {
			logging.WithFunc(0).WithError(err).WithFields(map[string]any{
				"group": group.String(), "src_ip": srcIP.String(), "src_mac": srcMAC.String(),
				"writer_mac": fmt.Sprint(sock.HardwareAddr()),
			}).Warn("send IGMP report failed")
			continue
		}
		logging.WithFunc(0).WithFields(map[string]any{
			"group": group.String(), "src_ip": srcIP.String(), "src_mac": srcMAC.String(),
			"writer_mac": fmt.Sprint(sock.HardwareAddr()),
		}).Debug("IGMP report sent")
	}
}

func (m *Manager) sendLeave(group net.IP) {
	srcIP, srcMAC, ok := m.frameContext()
	if !ok {
		logging.WithFunc(0).WithField("group", group.String()).Debug("skip IGMP leave: source IP not ready")
		return
	}
	frame, err := packet.BuildIGMPv2Frame(srcMAC, srcIP, group, packet.IGMPTypeLeaveV2)
	if err != nil {
		logging.WithFunc(0).WithError(err).WithField("group", group.String()).Error("build IGMP leave failed")
		return
	}
	socks := m.currentReportSockets()
	for _, sock := range socks {
		if err := sock.WriteFrame(frame); err != nil {
			logging.WithFunc(0).WithError(err).WithFields(map[string]any{
				"group": group.String(), "src_ip": srcIP.String(), "src_mac": srcMAC.String(),
				"writer_mac": fmt.Sprint(sock.HardwareAddr()),
			}).Warn("send IGMP leave failed")
			continue
		}
		logging.WithFunc(0).WithFields(map[string]any{
			"group": group.String(), "src_ip": srcIP.String(), "src_mac": srcMAC.String(),
			"writer_mac": fmt.Sprint(sock.HardwareAddr()),
		}).Debug("IGMP leave sent")
	}
}
