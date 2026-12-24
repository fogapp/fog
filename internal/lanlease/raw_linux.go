package lanlease

import (
	"fmt"
	"net"
	"net/netip"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// rawConn is a packet socket on the interface: fog writes whole frames, so
// each goes out under the service's MAC rather than the host's, and binds
// no UDP port — the host's own DHCP client keeps port 68.
type rawConn struct {
	fd      int
	ifindex int
}

func htons(v uint16) uint16 { return v<<8 | v>>8 }

// dhcpFilter keeps only IPv4 UDP datagrams to port 68, unfragmented.
var dhcpFilter = []unix.SockFilter{
	{Code: 0x28, K: 12},            // ldh [12]: EtherType
	{Code: 0x15, Jf: 8, K: 0x0800}, // IPv4?
	{Code: 0x30, K: 23},            // ldb [23]: protocol
	{Code: 0x15, Jf: 6, K: 17},     // UDP?
	{Code: 0x28, K: 20},            // ldh [20]: flags and fragment offset
	{Code: 0x45, Jt: 4, K: 0x1fff}, // a fragment: drop
	{Code: 0xb1, K: 14},            // ldxb 4*([14]&0xf): IP header length
	{Code: 0x48, K: 16},            // ldh [x+16]: UDP destination port
	{Code: 0x15, Jf: 1, K: 68},     // port 68?
	{Code: 0x06, K: 0xffff},        // keep
	{Code: 0x06, K: 0},             // drop
}

func dial(iface string) (Conn, error) {
	ifc, err := net.InterfaceByName(iface)
	if err != nil {
		return nil, err
	}
	fd, err := unix.Socket(unix.AF_PACKET, unix.SOCK_RAW|unix.SOCK_CLOEXEC, int(htons(unix.ETH_P_IP)))
	if err != nil {
		return nil, fmt.Errorf("opening a packet socket on %s: %w", iface, err)
	}
	prog := unix.SockFprog{Len: uint16(len(dhcpFilter)), Filter: unsafe.SliceData(dhcpFilter)}
	if err := unix.SetsockoptSockFprog(fd, unix.SOL_SOCKET, unix.SO_ATTACH_FILTER, &prog); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("filtering the packet socket: %w", err)
	}
	if err := unix.Bind(fd, &unix.SockaddrLinklayer{Protocol: htons(unix.ETH_P_IP), Ifindex: ifc.Index}); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("binding the packet socket to %s: %w", iface, err)
	}
	return &rawConn{fd: fd, ifindex: ifc.Index}, nil
}

func (c *rawConn) Send(payload []byte, mac net.HardwareAddr, src, dst netip.Addr) error {
	frame := buildFrame(payload, mac, src, dst)
	to := &unix.SockaddrLinklayer{Protocol: htons(unix.ETH_P_IP), Ifindex: c.ifindex, Halen: 6}
	copy(to.Addr[:], []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff})
	return unix.Sendto(c.fd, frame, 0, to)
}

func (c *rawConn) Receive(deadline time.Time) ([]byte, error) {
	buf := make([]byte, 1600)
	for {
		left := time.Until(deadline)
		if left <= 0 {
			return nil, errTimeout
		}
		tv := unix.NsecToTimeval(left.Nanoseconds())
		if err := unix.SetsockoptTimeval(c.fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &tv); err != nil {
			return nil, err
		}
		n, _, err := unix.Recvfrom(c.fd, buf, 0)
		if err == unix.EAGAIN || err == unix.EINTR {
			continue
		}
		if err != nil {
			return nil, err
		}
		if p, ok := udpPayload(buf[:n]); ok {
			return p, nil
		}
	}
}

func (c *rawConn) Close() error { return unix.Close(c.fd) }
