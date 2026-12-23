package dhcp

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"sync"
	"time"

	"github.com/iceking2nd/iptv-proxy/internal/logging"
)

var (
	errNakReceived  = errors.New("dhcp: received NAK")
	errPhaseTimeout = errors.New("dhcp: phase timeout")
	errLeaseLost    = errors.New("dhcp: lease lost")
)

// Transport abstracts the DHCPv4 UDP socket bound to the auth interface.
type Transport interface {
	Send(ctx context.Context, dst net.IP, payload []byte) error
	Receive(ctx context.Context) ([]byte, error)
	Close() error
}

// Config configures the DHCP client.
type Config struct {
	MAC           net.HardwareAddr
	Hostname      string
	VendorClass   string
	RetryInterval time.Duration
	ReleaseOnExit bool
	OnLease       func(Lease)
	OnConfigure   func(ip net.IP, mask net.IPMask) error
	OnExpire      func()
}

// Client is a minimal DHCPv4 client supporting DISCOVER/OFFER/REQUEST/ACK,
// RENEW, REBIND, RELEASE.
type Client struct {
	cfg Config
	tr  Transport

	mu       sync.RWMutex
	lease    Lease
	hasLease bool

	randXID func() uint32
	now     func() time.Time
}

// NewClient creates a DHCP client.
func NewClient(cfg Config, tr Transport) (*Client, error) {
	if tr == nil {
		return nil, errors.New("dhcp: transport is required")
	}
	if len(cfg.MAC) != 6 {
		return nil, errors.New("dhcp: 6-byte MAC is required")
	}
	if cfg.RetryInterval <= 0 {
		cfg.RetryInterval = 5 * time.Second
	}
	cfg.MAC = append(net.HardwareAddr(nil), cfg.MAC...)
	return &Client{
		cfg:     cfg,
		tr:      tr,
		randXID: randomXID,
		now:     time.Now,
	}, nil
}

func randomXID() uint32 {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return uint32(time.Now().UnixNano())
	}
	return binary.BigEndian.Uint32(b[:])
}

func (c *Client) newXID() uint32 {
	return c.randXID()
}

// CurrentLease returns a copy of the current lease if present.
func (c *Client) CurrentLease() (Lease, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if !c.hasLease {
		return Lease{}, false
	}
	l := c.lease
	l.IP = append(net.IP(nil), l.IP...)
	l.Router = append(net.IP(nil), l.Router...)
	l.ServerID = append(net.IP(nil), l.ServerID...)
	if l.DNS != nil {
		l.DNS = append([]net.IP(nil), l.DNS...)
	}
	if l.SubnetMask != nil {
		m := make(net.IPMask, len(l.SubnetMask))
		copy(m, l.SubnetMask)
		l.SubnetMask = m
	}
	return l, true
}

func (c *Client) setLease(l Lease) {
	c.mu.Lock()
	c.lease = l
	c.hasLease = true
	c.mu.Unlock()
}

func (c *Client) clearLease() {
	c.mu.Lock()
	c.lease = Lease{}
	c.hasLease = false
	c.mu.Unlock()
}

// Run acquires and maintains the lease until ctx is cancelled.
func (c *Client) Run(ctx context.Context) error {
	defer func() {
		_ = c.tr.Close()
	}()
	for {
		if ctx.Err() != nil {
			if c.cfg.ReleaseOnExit {
				if l, ok := c.CurrentLease(); ok {
					c.release(context.Background(), l)
				}
			}
			return nil
		}
		lease, ok := c.CurrentLease()
		if !ok {
			l, err := c.acquire(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return err
			}
			lease = l
		}
		err := c.maintain(ctx, lease)
		if err == nil {
			continue
		}
		if ctx.Err() != nil {
			if c.cfg.ReleaseOnExit {
				c.release(context.Background(), lease)
			}
			return nil
		}
		if errors.Is(err, errLeaseLost) {
			logging.WithFunc(0).Warn("DHCP lease lost, restarting discovery")
			c.clearLease()
			if c.cfg.OnExpire != nil {
				c.cfg.OnExpire()
			}
			continue
		}
		return err
	}
}

func (c *Client) commonOptions(m *Message) {
	m.SetOption(OptionClientID, append([]byte{1}, c.cfg.MAC...))
	m.SetOption(OptionParameterRequestList, []byte{
		OptionSubnetMask, OptionRouter, OptionDNS, OptionDomainName,
		OptionLeaseTime, OptionT1, OptionT2,
	})
	ms := make([]byte, 2)
	binary.BigEndian.PutUint16(ms, 1500)
	m.SetOption(OptionMaxMessageSize, ms)
	if c.cfg.Hostname != "" {
		m.SetOption(OptionHostname, []byte(c.cfg.Hostname))
	}
	if c.cfg.VendorClass != "" {
		m.SetOption(OptionVendorClass, []byte(c.cfg.VendorClass))
	}
}

func (c *Client) buildDiscover(xid uint32) *Message {
	m := NewMessage(c.cfg.MAC, xid)
	m.Flags = 0x8000
	m.SetMessageType(MessageDiscover)
	c.commonOptions(m)
	return m
}

func (c *Client) buildRequestSelecting(xid uint32, ip, serverID net.IP) *Message {
	m := NewMessage(c.cfg.MAC, xid)
	m.Flags = 0x8000
	m.SetMessageType(MessageRequest)
	c.commonOptions(m)
	if v4 := ip.To4(); v4 != nil {
		m.SetOption(OptionRequestedIP, append([]byte(nil), v4...))
	}
	if v4 := serverID.To4(); v4 != nil {
		m.SetOption(OptionServerID, append([]byte(nil), v4...))
	}
	return m
}

func (c *Client) buildRequestRenew(xid uint32, lease Lease, rebinding bool) *Message {
	m := NewMessage(c.cfg.MAC, xid)
	m.CIAddr = append(net.IP(nil), lease.IP.To4()...)
	if rebinding {
		m.Flags = 0x8000
	}
	m.SetMessageType(MessageRequest)
	m.SetOption(OptionClientID, append([]byte{1}, c.cfg.MAC...))
	if c.cfg.Hostname != "" {
		m.SetOption(OptionHostname, []byte(c.cfg.Hostname))
	}
	return m
}

func (c *Client) buildRelease(lease Lease) *Message {
	m := NewMessage(c.cfg.MAC, c.newXID())
	m.CIAddr = append(net.IP(nil), lease.IP.To4()...)
	m.SetMessageType(MessageRelease)
	m.SetOption(OptionClientID, append([]byte{1}, c.cfg.MAC...))
	if v4 := lease.ServerID.To4(); v4 != nil {
		m.SetOption(OptionServerID, append([]byte(nil), v4...))
	}
	return m
}

func (c *Client) matchesReply(m *Message, xid uint32) bool {
	if m.Op != 2 || m.XID != xid {
		return false
	}
	if len(m.CHAddr) < 6 {
		return false
	}
	return sameHardwareAddr(m.CHAddr[:6], c.cfg.MAC)
}

func (c *Client) acquire(ctx context.Context) (Lease, error) {
	for {
		if ctx.Err() != nil {
			return Lease{}, ctx.Err()
		}
		xid := c.newXID()
		discover, err := c.buildDiscover(xid).Marshal()
		if err != nil {
			return Lease{}, err
		}
		offer, err := c.sendAndWait(ctx, xid, net.IPv4bcast, discover, func(m *Message) (bool, error) {
			t, _ := m.MessageType()
			switch t {
			case MessageOffer:
				if ip := m.YIAddr.To4(); ip != nil && !ip.IsUnspecified() {
					return true, nil
				}
			case MessageNAK:
				return false, errNakReceived
			}
			return false, nil
		})
		if err != nil {
			if ctx.Err() != nil {
				return Lease{}, ctx.Err()
			}
			if errors.Is(err, errNakReceived) {
				continue
			}
			return Lease{}, err
		}
		reqIP := append(net.IP(nil), offer.YIAddr.To4()...)
		serverID, ok := offer.OptionIP(OptionServerID)
		if !ok || serverID == nil {
			serverID = offer.SIAddr.To4()
		}
		if serverID == nil {
			logging.WithFunc(0).Warn("DHCP offer without server identifier, retrying")
			continue
		}
		req, err := c.buildRequestSelecting(xid, reqIP, serverID).Marshal()
		if err != nil {
			return Lease{}, err
		}
		ack, err := c.sendAndWait(ctx, xid, net.IPv4bcast, req, func(m *Message) (bool, error) {
			t, _ := m.MessageType()
			switch t {
			case MessageACK:
				return true, nil
			case MessageNAK:
				return false, errNakReceived
			}
			return false, nil
		})
		if err != nil {
			if ctx.Err() != nil {
				return Lease{}, ctx.Err()
			}
			if errors.Is(err, errNakReceived) {
				continue
			}
			return Lease{}, err
		}
		lease, err := leaseFromAck(ack, serverID, c.now())
		if err != nil {
			return Lease{}, err
		}
		c.applyLease(lease, false)
		return lease, nil
	}
}

func (c *Client) applyLease(lease Lease, renewed bool) {
	c.setLease(lease)
	if c.cfg.OnConfigure != nil {
		if err := c.cfg.OnConfigure(lease.IP, lease.SubnetMask); err != nil {
			logging.WithFunc(0).WithError(err).Warn("failed to configure auth interface address")
		}
	}
	if c.cfg.OnLease != nil {
		c.cfg.OnLease(lease)
	}
	fields := map[string]any{
		"lease_ip":  lease.IP.String(),
		"lease":     lease.LeaseTime.String(),
		"server_ip": lease.ServerID.String(),
	}
	if renewed {
		logging.WithFunc(0).WithFields(fields).Info("DHCP lease renewed")
	} else {
		logging.WithFunc(0).WithFields(fields).Info("DHCP lease acquired")
	}
}

// sendAndWait retransmits raw every RetryInterval until accept returns true.
func (c *Client) sendAndWait(ctx context.Context, xid uint32, dst net.IP, raw []byte, accept func(*Message) (bool, error)) (*Message, error) {
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		attemptCtx, cancel := context.WithTimeout(ctx, c.cfg.RetryInterval)
		if err := c.tr.Send(attemptCtx, dst, raw); err != nil {
			cancel()
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			logging.WithFunc(0).WithError(err).Debug("DHCP send failed, retrying")
			if !sleepCtx(ctx, c.cfg.RetryInterval) {
				return nil, ctx.Err()
			}
			continue
		}
		for {
			data, err := c.tr.Receive(attemptCtx)
			if err != nil {
				if ctx.Err() != nil {
					cancel()
					return nil, ctx.Err()
				}
				if errors.Is(err, context.DeadlineExceeded) || attemptCtx.Err() != nil {
					break
				}
				logging.WithFunc(0).WithError(err).Debug("DHCP receive error, retrying")
				break
			}
			msg, err := ParseMessage(data)
			if err != nil {
				continue
			}
			if !c.matchesReply(msg, xid) {
				continue
			}
			ok, aerr := accept(msg)
			if aerr != nil {
				cancel()
				return nil, aerr
			}
			if ok {
				cancel()
				return msg, nil
			}
		}
		cancel()
	}
}

func (c *Client) maintain(ctx context.Context, lease Lease) error {
	t1At := lease.ObtainedAt.Add(lease.T1)
	t2At := lease.ObtainedAt.Add(lease.T2)
	expireAt := lease.ExpiresAt()
	if !c.sleepUntil(ctx, t1At) {
		return ctx.Err()
	}
	newLease, err := c.renewPhase(ctx, lease, false, t2At)
	if err == nil {
		c.applyLease(newLease, true)
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, errLeaseLost) {
		return errLeaseLost
	}
	if !errors.Is(err, errPhaseTimeout) {
		return err
	}
	newLease, err = c.renewPhase(ctx, lease, true, expireAt)
	if err == nil {
		c.applyLease(newLease, true)
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, errLeaseLost) || errors.Is(err, errPhaseTimeout) {
		return errLeaseLost
	}
	return err
}

func (c *Client) renewPhase(ctx context.Context, lease Lease, rebinding bool, deadline time.Time) (Lease, error) {
	xid := c.newXID()
	m := c.buildRequestRenew(xid, lease, rebinding)
	raw, err := m.Marshal()
	if err != nil {
		return Lease{}, err
	}
	dst := lease.ServerID
	if rebinding || dst == nil {
		dst = net.IPv4bcast
	}
	for {
		if ctx.Err() != nil {
			return Lease{}, ctx.Err()
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return Lease{}, errPhaseTimeout
		}
		attempt := c.cfg.RetryInterval
		if attempt > remaining {
			attempt = remaining
		}
		attemptCtx, cancel := context.WithTimeout(ctx, attempt)
		if err := c.tr.Send(attemptCtx, dst, raw); err != nil {
			cancel()
			if ctx.Err() != nil {
				return Lease{}, ctx.Err()
			}
			if time.Until(deadline) <= 0 {
				return Lease{}, errPhaseTimeout
			}
			if !sleepCtx(ctx, attempt) {
				return Lease{}, ctx.Err()
			}
			continue
		}
		for {
			data, rerr := c.tr.Receive(attemptCtx)
			if rerr != nil {
				if ctx.Err() != nil {
					cancel()
					return Lease{}, ctx.Err()
				}
				break
			}
			msg, perr := ParseMessage(data)
			if perr != nil || !c.matchesReply(msg, xid) {
				continue
			}
			t, _ := msg.MessageType()
			switch t {
			case MessageACK:
				newLease, lerr := leaseFromAck(msg, lease.ServerID, c.now())
				cancel()
				if lerr != nil {
					return Lease{}, lerr
				}
				// Preserve original server ID when ACK omits it.
				if newLease.ServerID == nil {
					newLease.ServerID = lease.ServerID
				}
				return newLease, nil
			case MessageNAK:
				cancel()
				return Lease{}, errLeaseLost
			}
		}
		cancel()
		if time.Until(deadline) <= 0 {
			return Lease{}, errPhaseTimeout
		}
	}
}

func (c *Client) release(ctx context.Context, lease Lease) {
	raw, err := c.buildRelease(lease).Marshal()
	if err != nil {
		return
	}
	rctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	dst := lease.ServerID
	if dst == nil {
		dst = net.IPv4bcast
	}
	if err := c.tr.Send(rctx, dst, raw); err != nil {
		logging.WithFunc(0).WithError(err).Debug("DHCP release failed")
		return
	}
	logging.WithFunc(0).WithField("lease_ip", lease.IP.String()).Info("DHCP lease released")
}

func (c *Client) sleepUntil(ctx context.Context, t time.Time) bool {
	d := time.Until(t)
	if d <= 0 {
		return ctx.Err() == nil
	}
	return sleepCtx(ctx, d)
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
