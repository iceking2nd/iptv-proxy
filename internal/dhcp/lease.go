package dhcp

import (
	"errors"
	"fmt"
	"net"
	"time"
)

// Lease describes a DHCPv4 lease obtained on an interface.
type Lease struct {
	IP         net.IP
	SubnetMask net.IPMask
	Router     net.IP
	DNS        []net.IP
	ServerID   net.IP
	LeaseTime  time.Duration
	T1         time.Duration
	T2         time.Duration
	ObtainedAt time.Time
}

// ExpiresAt returns the lease expiry time.
func (l Lease) ExpiresAt() time.Time {
	return l.ObtainedAt.Add(l.LeaseTime)
}

// leaseFromAck extracts a Lease from a DHCPACK message.
func leaseFromAck(msg *Message, fallbackServerID net.IP, now time.Time) (Lease, error) {
	var lease Lease
	ip := msg.YIAddr.To4()
	if ip == nil || ip.IsUnspecified() {
		return lease, errors.New("dhcp: ack has no valid yiaddr")
	}
	lease.IP = append(net.IP(nil), ip...)
	if mask, ok := msg.Option(OptionSubnetMask); ok && len(mask) == 4 {
		lease.SubnetMask = net.IPMask(append([]byte(nil), mask...))
	} else {
		lease.SubnetMask = net.CIDRMask(24, 32)
	}
	if routers := msg.OptionIPs(OptionRouter); len(routers) > 0 {
		lease.Router = routers[0]
	}
	lease.DNS = msg.OptionIPs(OptionDNS)
	if sid, ok := msg.OptionIP(OptionServerID); ok {
		lease.ServerID = sid
	} else if fallbackServerID != nil {
		lease.ServerID = append(net.IP(nil), fallbackServerID.To4()...)
	} else if si := msg.SIAddr.To4(); si != nil && !si.IsUnspecified() {
		lease.ServerID = append(net.IP(nil), si...)
	}
	leaseSeconds := uint32(3600)
	if v, ok := msg.OptionUint32(OptionLeaseTime); ok {
		if v == 0xffffffff {
			leaseSeconds = 86400 * 365
		} else if v > 0 {
			leaseSeconds = v
		}
	}
	lease.LeaseTime = time.Duration(leaseSeconds) * time.Second
	if v, ok := msg.OptionUint32(OptionT1); ok && v > 0 && time.Duration(v)*time.Second < lease.LeaseTime {
		lease.T1 = time.Duration(v) * time.Second
	} else {
		lease.T1 = lease.LeaseTime / 2
	}
	if v, ok := msg.OptionUint32(OptionT2); ok && v > 0 && time.Duration(v)*time.Second < lease.LeaseTime {
		lease.T2 = time.Duration(v) * time.Second
	} else {
		lease.T2 = lease.LeaseTime * 7 / 8
	}
	if lease.T2 < lease.T1 {
		lease.T2 = lease.T1
	}
	lease.ObtainedAt = now
	return lease, nil
}

func (l Lease) String() string {
	if l.IP == nil {
		return "<none>"
	}
	mask := "<nil>"
	if l.SubnetMask != nil {
		mask = fmt.Sprintf("%d", maskBits(l.SubnetMask))
	}
	return fmt.Sprintf("%s/%s lease=%s t1=%s t2=%s server=%v", l.IP, mask, l.LeaseTime, l.T1, l.T2, l.ServerID)
}

func maskBits(m net.IPMask) int {
	ones, _ := m.Size()
	return ones
}
