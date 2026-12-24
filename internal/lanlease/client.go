package lanlease

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"
)

// Conn carries DHCP messages on the home network's interface: what it sends
// goes out as a UDP datagram from port 68 to port 67 under the client's
// MAC, and what it receives is every datagram to port 68.
type Conn interface {
	// Send sends payload from src to dst (both IPv4; src is 0.0.0.0 until
	// the client has an address) in a frame from mac to everyone.
	Send(payload []byte, mac net.HardwareAddr, src, dst netip.Addr) error
	// Receive answers the next datagram to port 68, or an error once
	// deadline passes.
	Receive(deadline time.Time) ([]byte, error)
	Close() error
}

// Dial opens a Conn on the named interface. Only Linux has one; elsewhere
// it says so.
var Dial = dial

// tries and wait: a router answers in milliseconds, but the first message
// from a MAC it has never seen can be lost while a switch learns it.
const (
	tries = 3
	wait  = 4 * time.Second
)

var broadcast = netip.AddrFrom4([4]byte{255, 255, 255, 255})

func newXID() uint32 {
	var b [4]byte
	rand.Read(b[:])
	return binary.BigEndian.Uint32(b[:])
}

// exchange sends m until a reply of one of the kinds wanted comes back.
func exchange(ctx context.Context, conn Conn, c Client, m *message, want ...byte) (*message, error) {
	payload := m.marshal()
	for range tries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := conn.Send(payload, c.MAC, m.ciaddr, broadcast); err != nil {
			return nil, err
		}
		deadline := time.Now().Add(wait)
		if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
			deadline = d
		}
		for {
			b, err := conn.Receive(deadline)
			if err != nil {
				break // timed out: send again
			}
			r, err := answer(c, m, b)
			if err != nil {
				continue
			}
			for _, k := range want {
				if r.msgType() == k {
					return r, nil
				}
			}
		}
	}
	return nil, errors.New("the router didn't answer (no DHCP server on the home network?)")
}

// Acquire asks the router for an address for c, the one it had before
// (prior) if it can have it.
func Acquire(ctx context.Context, conn Conn, c Client, prior netip.Addr) (Lease, error) {
	d := c.request(msgDiscover, newXID())
	if prior.Is4() {
		d.set(optRequestedIP, addr4(prior))
	}
	d.set(optParamRequest, []byte{optSubnetMask, optRouter, optLeaseTime, optServerID})
	offer, err := exchange(ctx, conn, c, d, msgOffer)
	if err != nil {
		return Lease{}, err
	}
	server := offer.addr(optServerID)
	if !server.IsValid() {
		return Lease{}, errors.New("the router's offer doesn't say who it is from")
	}
	r := c.request(msgRequest, d.xid)
	r.set(optRequestedIP, addr4(offer.yiaddr))
	r.set(optServerID, addr4(server))
	r.set(optParamRequest, []byte{optSubnetMask, optRouter, optLeaseTime, optServerID})
	ack, err := exchange(ctx, conn, c, r, msgAck, msgNak)
	if err != nil {
		return Lease{}, err
	}
	if ack.msgType() == msgNak {
		return Lease{}, &NakError{Address: offer.yiaddr}
	}
	return leaseFrom(ack, server)
}

// Renew asks the router to extend l. It asks as a client that has just
// come back to the network (RFC 2131 §4.3.2, INIT-REBOOT): from no address
// and answered by broadcast, since the address is the container's and fog,
// on the host, can't receive what is sent to it there.
func Renew(ctx context.Context, conn Conn, c Client, l Lease) (Lease, error) {
	r := c.request(msgRequest, newXID())
	r.set(optRequestedIP, addr4(l.Address))
	r.set(optParamRequest, []byte{optSubnetMask, optRouter, optLeaseTime, optServerID})
	ack, err := exchange(ctx, conn, c, r, msgAck, msgNak)
	if err != nil {
		return Lease{}, err
	}
	if ack.msgType() == msgNak {
		return Lease{}, &NakError{Address: l.Address}
	}
	return leaseFrom(ack, l.Server)
}

// Release gives l back. Nothing answers a release: it is sent once.
func Release(conn Conn, c Client, l Lease) error {
	if !l.Server.Is4() {
		return fmt.Errorf("no server to give %s back to", l.Address)
	}
	m := c.request(msgRelease, newXID())
	m.flags = 0
	m.ciaddr = l.Address
	m.set(optServerID, addr4(l.Server))
	return conn.Send(m.marshal(), c.MAC, l.Address, l.Server)
}

// NewMAC makes a MAC address for a service: random, and marked as a
// locally administered unicast address, so it is no maker's and nothing
// else's.
func NewMAC() net.HardwareAddr {
	b := make([]byte, 6)
	rand.Read(b)
	b[0] = (b[0] | 0x02) &^ 0x01
	return net.HardwareAddr(b)
}
