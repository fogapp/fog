package lanlease

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"testing"
	"time"
)

// router is a DHCP server in a Conn: it answers each message Send hands it
// as a home router would, from 192.168.1.1, with addresses from .100 up.
type router struct {
	next    byte
	leases  map[string]netip.Addr // by MAC
	nak     bool                  // refuse every REQUEST
	silent  bool
	sent    []*message
	frames  [][]byte
	replies [][]byte
}

var routerAddr = netip.MustParseAddr("192.168.1.1")

func newRouter() *router { return &router{next: 100, leases: map[string]netip.Addr{}} }

func (r *router) Send(payload []byte, mac net.HardwareAddr, src, dst netip.Addr) error {
	r.frames = append(r.frames, buildFrame(payload, mac, src, dst))
	m, err := parseMessage(payload)
	if err != nil {
		return err
	}
	r.sent = append(r.sent, m)
	if r.silent {
		return nil
	}
	reply := &message{op: 2, xid: m.xid, chaddr: m.chaddr}
	reply.set(optServerID, addr4(routerAddr))
	switch m.msgType() {
	case msgDiscover:
		a, ok := r.leases[m.chaddr.String()]
		if want := m.addr(optRequestedIP); !ok && want.IsValid() {
			a, ok = want, true
		}
		if !ok {
			a = netip.AddrFrom4([4]byte{192, 168, 1, r.next})
			r.next++
		}
		reply.yiaddr = a
		reply.set(optMessageType, []byte{msgOffer})
	case msgRequest:
		if r.nak {
			reply.set(optMessageType, []byte{msgNak})
			break
		}
		a := m.addr(optRequestedIP)
		r.leases[m.chaddr.String()] = a
		reply.yiaddr = a
		reply.set(optMessageType, []byte{msgAck})
		secs := make([]byte, 4)
		binary.BigEndian.PutUint32(secs, 3600)
		reply.set(optLeaseTime, secs)
	case msgRelease:
		delete(r.leases, m.chaddr.String())
		return nil
	}
	r.replies = append(r.replies, reply.marshal())
	return nil
}

func (r *router) Receive(time.Time) ([]byte, error) {
	if len(r.replies) == 0 {
		return nil, errTimeout
	}
	b := r.replies[0]
	r.replies = r.replies[1:]
	return b, nil
}

func (r *router) Close() error { return nil }

func TestAcquireRenewRelease(t *testing.T) {
	r := newRouter()
	c := Client{MAC: NewMAC(), Hostname: "den"}
	if c.MAC[0]&0x02 == 0 || c.MAC[0]&0x01 != 0 {
		t.Fatalf("MAC %s is not a locally administered unicast address", c.MAC)
	}
	l, err := Acquire(context.Background(), r, c, netip.Addr{})
	if err != nil {
		t.Fatal(err)
	}
	if l.Address != netip.MustParseAddr("192.168.1.100") || l.Server != routerAddr || l.Duration != time.Hour {
		t.Fatalf("lease = %+v", l)
	}
	d := r.sent[0]
	if d.msgType() != msgDiscover || d.flags != 0x8000 || string(d.options[optHostname]) != "den" || d.chaddr.String() != c.MAC.String() {
		t.Fatalf("discover = %+v", d)
	}
	// The frame goes out under the service's MAC, to everyone.
	if f := r.frames[0]; net.HardwareAddr(f[6:12]).String() != c.MAC.String() || net.HardwareAddr(f[0:6]).String() != "ff:ff:ff:ff:ff:ff" {
		t.Fatalf("frame header % x", f[:14])
	}

	// Renewed as a client back on the network: no address of its own.
	l2, err := Renew(context.Background(), r, c, l)
	if err != nil || l2.Address != l.Address {
		t.Fatalf("renew = %+v, %v", l2, err)
	}
	if m := r.sent[len(r.sent)-1]; m.msgType() != msgRequest || m.ciaddr.IsValid() && !m.ciaddr.IsUnspecified() || m.options[optServerID] != nil {
		t.Fatalf("renew request = %+v", m)
	}

	// The same MAC asking again is given the same address back.
	l3, err := Acquire(context.Background(), r, c, l.Address)
	if err != nil || l3.Address != l.Address {
		t.Fatalf("reacquire = %+v, %v", l3, err)
	}

	if err := Release(r, c, l); err != nil {
		t.Fatal(err)
	}
	if m := r.sent[len(r.sent)-1]; m.msgType() != msgRelease || m.ciaddr != l.Address {
		t.Fatalf("release = %+v", m)
	}
	if len(r.leases) != 0 {
		t.Fatalf("router still holds %v", r.leases)
	}
}

func TestRenewRefused(t *testing.T) {
	r := newRouter()
	r.nak = true
	c := Client{MAC: NewMAC()}
	_, err := Renew(context.Background(), r, c, Lease{Address: netip.MustParseAddr("192.168.1.150"), Server: routerAddr})
	var nak *NakError
	if !errors.As(err, &nak) {
		t.Fatalf("err = %v, want a NakError", err)
	}
}

func TestNoRouter(t *testing.T) {
	r := newRouter()
	r.silent = true
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := Acquire(ctx, r, Client{MAC: NewMAC()}, netip.Addr{}); err == nil {
		t.Fatal("acquired an address with no router answering")
	}
	if len(r.sent) != tries {
		t.Fatalf("sent %d discovers, want %d", len(r.sent), tries)
	}
}

func TestFrameRoundTrip(t *testing.T) {
	m := (&message{op: 2, xid: 7, chaddr: NewMAC()}).marshal()
	f := buildFrame(m, NewMAC(), netip.MustParseAddr("192.168.1.1"), broadcast)
	// As the router's reply would be: to port 68.
	binary.BigEndian.PutUint16(f[14+20:], 67)
	binary.BigEndian.PutUint16(f[14+20+2:], 68)
	p, ok := udpPayload(f)
	if !ok || len(p) != len(m) {
		t.Fatalf("payload %d bytes, ok %v", len(p), ok)
	}
	if ipChecksum(f[14:34]) != 0 {
		t.Fatal("IP header checksum doesn't verify")
	}
}
