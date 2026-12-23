package proxy

import (
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/iceking2nd/iptv-proxy/internal/logging"
)

// ErrTooManyClients is returned when HTTP max_clients is reached.
var ErrTooManyClients = errors.New("proxy: too many clients")

// IGMP is the membership controller used by the proxy manager.
type IGMP interface {
	Join(group net.IP) error
	Leave(group net.IP)
}

// Config configures the streaming session manager.
type Config struct {
	BufferSize int
	MaxClients int
}

// SessionStatus is a snapshot of one multicast stream session.
type SessionStatus struct {
	Group   string `json:"group"`
	Port    uint16 `json:"port"`
	Clients int    `json:"clients"`
	Packets uint64 `json:"packets"`
	Bytes   uint64 `json:"bytes"`
	Dropped uint64 `json:"dropped"`
}

// Subscription receives multicast UDP payloads for a client.
type Subscription struct {
	ch      chan []byte
	done    chan struct{}
	session *Session
	once    sync.Once
}

// C returns the payload channel.
func (s *Subscription) C() <-chan []byte { return s.ch }

// Done is closed when the subscription is removed.
func (s *Subscription) Done() <-chan struct{} { return s.done }

type Session struct {
	group net.IP
	port  uint16
	subs  map[*Subscription]struct{}

	packets atomic.Uint64
	bytes   atomic.Uint64
	dropped atomic.Uint64
}

// Manager maps multicast sessions to subscribers and IGMP memberships.
type Manager struct {
	igmp IGMP
	cfg  Config

	mu           sync.Mutex
	sessions     map[string]*Session
	totalClients int
}

// NewManager creates a Manager.
func NewManager(igmp IGMP, cfg Config) *Manager {
	if cfg.BufferSize <= 0 {
		cfg.BufferSize = 256
	}
	return &Manager{
		igmp:     igmp,
		cfg:      cfg,
		sessions: make(map[string]*Session),
	}
}

func sessionKey(group net.IP, port uint16) string {
	return group.To4().String() + ":" + strconv.Itoa(int(port))
}

// Subscribe adds a client to the given multicast group/port session.
func (m *Manager) Subscribe(group net.IP, port uint16) (*Subscription, error) {
	g4 := group.To4()
	if g4 == nil || !g4.IsMulticast() {
		return nil, fmt.Errorf("proxy: multicast ipv4 group required, got %v", group)
	}
	if port == 0 {
		return nil, errors.New("proxy: port must be > 0")
	}
	key := sessionKey(g4, port)

	m.mu.Lock()
	if m.cfg.MaxClients > 0 && m.totalClients >= m.cfg.MaxClients {
		m.mu.Unlock()
		return nil, ErrTooManyClients
	}
	sess, ok := m.sessions[key]
	if !ok {
		if err := m.igmp.Join(g4); err != nil {
			m.mu.Unlock()
			return nil, fmt.Errorf("proxy: igmp join %s: %w", g4, err)
		}
		sess = &Session{
			group: append(net.IP(nil), g4...),
			port:  port,
			subs:  make(map[*Subscription]struct{}),
		}
		m.sessions[key] = sess
	}
	sub := &Subscription{
		ch:      make(chan []byte, m.cfg.BufferSize),
		done:    make(chan struct{}),
		session: sess,
	}
	sess.subs[sub] = struct{}{}
	m.totalClients++
	clients := len(sess.subs)
	m.mu.Unlock()
	logging.WithFunc(0).WithFields(map[string]any{
		"group": g4.String(), "port": port, "clients": clients,
	}).Info("stream subscriber added")
	return sub, nil
}

// Unsubscribe removes a subscription; the last client triggers IGMP leave.
func (m *Manager) Unsubscribe(sub *Subscription) {
	if sub == nil {
		return
	}
	sub.once.Do(func() {
		m.mu.Lock()
		sess := sub.session
		if _, ok := sess.subs[sub]; !ok {
			m.mu.Unlock()
			return
		}
		delete(sess.subs, sub)
		m.totalClients--
		empty := len(sess.subs) == 0
		key := sessionKey(sess.group, sess.port)
		if empty {
			delete(m.sessions, key)
		}
		group := append(net.IP(nil), sess.group...)
		clients := len(sess.subs)
		m.mu.Unlock()
		close(sub.done)
		if empty {
			m.igmp.Leave(group)
		}
		logging.WithFunc(0).WithFields(map[string]any{
			"group": group.String(), "port": sess.port, "clients": clients,
		}).Info("stream subscriber removed")
	})
}

// HandleDatagram fans out one payload to all subscribers of group/port.
func (m *Manager) HandleDatagram(group net.IP, port uint16, payload []byte) {
	g4 := group.To4()
	if g4 == nil {
		return
	}
	key := sessionKey(g4, port)
	m.mu.Lock()
	sess, ok := m.sessions[key]
	if !ok {
		m.mu.Unlock()
		return
	}
	sess.packets.Add(1)
	sess.bytes.Add(uint64(len(payload)))
	for sub := range sess.subs {
		select {
		case sub.ch <- payload:
		default:
			// Drop the oldest payload to keep the stream fresh.
			select {
			case <-sub.ch:
			default:
			}
			sub.ch <- payload
			sess.dropped.Add(1)
		}
	}
	m.mu.Unlock()
}

// Status returns a snapshot of all active sessions sorted by key.
func (m *Manager) Status() []SessionStatus {
	m.mu.Lock()
	keys := make([]string, 0, len(m.sessions))
	for k := range m.sessions {
		keys = append(keys, k)
	}
	sessions := make([]*Session, 0, len(m.sessions))
	for _, k := range keys {
		sessions = append(sessions, m.sessions[k])
	}
	sort.Slice(sessions, func(i, j int) bool {
		return sessionKey(sessions[i].group, sessions[i].port) < sessionKey(sessions[j].group, sessions[j].port)
	})
	out := make([]SessionStatus, 0, len(sessions))
	for _, s := range sessions {
		out = append(out, SessionStatus{
			Group:   s.group.String(),
			Port:    s.port,
			Clients: len(s.subs),
			Packets: s.packets.Load(),
			Bytes:   s.bytes.Load(),
			Dropped: s.dropped.Load(),
		})
	}
	m.mu.Unlock()
	return out
}

// TotalClients returns the current HTTP subscriber count.
func (m *Manager) TotalClients() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.totalClients
}
