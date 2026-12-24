// Package lanlease asks the household's router for an address on the home
// network on behalf of an app's service (docs/lan-and-devices.md), the way
// any machine joining it would: by DHCP, under a MAC address of the
// service's own. The router then knows the address is taken, never hands it
// to anything else, and lists the service by name among its clients.
//
// Fog is the client, not the container: the container joins the LAN
// (a macvlan) at the address and MAC this package leased, and fog keeps
// renewing the lease while the app runs.
package lanlease

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"
)

// DHCP message types (RFC 2132 §9.6).
const (
	msgDiscover = 1
	msgOffer    = 2
	msgRequest  = 3
	msgAck      = 5
	msgNak      = 6
	msgRelease  = 7
)

// DHCP options fog sends or reads (RFC 2132).
const (
	optSubnetMask   = 1
	optRouter       = 3
	optHostname     = 12
	optRequestedIP  = 50
	optLeaseTime    = 51
	optMessageType  = 53
	optServerID     = 54
	optParamRequest = 55
	optClientID     = 61
	optEnd          = 255
	optPad          = 0
)

var magicCookie = [4]byte{99, 130, 83, 99}

// message is one DHCP message, as much of it as fog writes or reads.
type message struct {
	op      byte // 1 request, 2 reply
	xid     uint32
	flags   uint16
	ciaddr  netip.Addr
	yiaddr  netip.Addr
	chaddr  net.HardwareAddr
	options map[byte][]byte
	order   []byte // the order options are written in
}

func (m *message) set(code byte, v []byte) {
	if m.options == nil {
		m.options = map[byte][]byte{}
	}
	if _, ok := m.options[code]; !ok {
		m.order = append(m.order, code)
	}
	m.options[code] = v
}

func (m *message) msgType() byte {
	if v := m.options[optMessageType]; len(v) == 1 {
		return v[0]
	}
	return 0
}

func (m *message) addr(code byte) netip.Addr {
	if v := m.options[code]; len(v) >= 4 {
		return netip.AddrFrom4([4]byte(v[:4]))
	}
	return netip.Addr{}
}

func addr4(a netip.Addr) []byte {
	if !a.Is4() {
		return make([]byte, 4)
	}
	b := a.As4()
	return b[:]
}

// marshal writes the message as it goes on the wire (RFC 2131 §2).
func (m *message) marshal() []byte {
	b := make([]byte, 240, 300)
	b[0] = m.op
	b[1] = 1 // Ethernet
	b[2] = 6
	binary.BigEndian.PutUint32(b[4:], m.xid)
	binary.BigEndian.PutUint16(b[10:], m.flags)
	copy(b[12:16], addr4(m.ciaddr))
	copy(b[16:20], addr4(m.yiaddr))
	copy(b[28:44], m.chaddr)
	copy(b[236:240], magicCookie[:])
	for _, code := range m.order {
		v := m.options[code]
		b = append(b, code, byte(len(v)))
		b = append(b, v...)
	}
	b = append(b, optEnd)
	// Some servers refuse a message shorter than BOOTP's 300 bytes.
	for len(b) < 300 {
		b = append(b, optPad)
	}
	return b
}

// parseMessage reads a DHCP message.
func parseMessage(b []byte) (*message, error) {
	if len(b) < 240 || [4]byte(b[236:240]) != magicCookie {
		return nil, errors.New("not a DHCP message")
	}
	m := &message{
		op:     b[0],
		xid:    binary.BigEndian.Uint32(b[4:]),
		flags:  binary.BigEndian.Uint16(b[10:]),
		ciaddr: netip.AddrFrom4([4]byte(b[12:16])),
		yiaddr: netip.AddrFrom4([4]byte(b[16:20])),
		chaddr: net.HardwareAddr(append([]byte(nil), b[28:34]...)),
	}
	opts := b[240:]
	for len(opts) > 0 {
		code := opts[0]
		if code == optEnd {
			break
		}
		if code == optPad {
			opts = opts[1:]
			continue
		}
		if len(opts) < 2 || len(opts) < 2+int(opts[1]) {
			return nil, errors.New("a DHCP option runs past the message")
		}
		n := int(opts[1])
		m.set(code, append([]byte(nil), opts[2:2+n]...))
		opts = opts[2+n:]
	}
	return m, nil
}

// Lease is an address the router gave a MAC address, and for how long.
type Lease struct {
	Address netip.Addr
	// Server is the DHCP server that gave it, which a release goes to.
	Server netip.Addr
	// Duration is how long the lease lasts from when it was given.
	Duration time.Duration
}

// Client is who fog says it is, for one service: the MAC the service will
// hold on the LAN and the name the router lists it by.
type Client struct {
	MAC      net.HardwareAddr
	Hostname string
}

func (c Client) clientID() []byte {
	return append([]byte{1}, c.MAC...)
}

// request is a message from c, with what every one of its messages says.
func (c Client) request(kind byte, xid uint32) *message {
	m := &message{op: 1, xid: xid, flags: 0x8000, chaddr: c.MAC}
	// Broadcast: the answer comes back to fog on the host's interface, not
	// to a MAC nothing on this machine is listening as yet.
	m.set(optMessageType, []byte{kind})
	m.set(optClientID, c.clientID())
	if c.Hostname != "" {
		m.set(optHostname, []byte(c.Hostname))
	}
	return m
}

// answer reads a reply as one to m from c's server: an error when it isn't.
func answer(c Client, m *message, b []byte) (*message, error) {
	r, err := parseMessage(b)
	if err != nil {
		return nil, err
	}
	if r.op != 2 || r.xid != m.xid || r.chaddr.String() != c.MAC.String() {
		return nil, errNotOurs
	}
	return r, nil
}

var errNotOurs = errors.New("a DHCP reply to someone else")

// leaseFrom reads an ACK.
func leaseFrom(r *message, server netip.Addr) (Lease, error) {
	if !r.yiaddr.Is4() || r.yiaddr.IsUnspecified() {
		return Lease{}, errors.New("the router acknowledged no address")
	}
	l := Lease{Address: r.yiaddr, Server: server, Duration: 24 * time.Hour}
	if s := r.addr(optServerID); s.IsValid() {
		l.Server = s
	}
	if v := r.options[optLeaseTime]; len(v) == 4 {
		if secs := binary.BigEndian.Uint32(v); secs != 0xffffffff {
			l.Duration = time.Duration(secs) * time.Second
		} else {
			l.Duration = 365 * 24 * time.Hour
		}
	}
	return l, nil
}

// NakError is the router refusing the address asked for.
type NakError struct{ Address netip.Addr }

func (e *NakError) Error() string {
	return fmt.Sprintf("the router refused %s", e.Address)
}
