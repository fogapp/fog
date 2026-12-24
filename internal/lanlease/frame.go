package lanlease

import (
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
)

var errTimeout = errors.New("timed out")

// ipChecksum is the IPv4 header checksum of h (its checksum field zero).
func ipChecksum(h []byte) uint16 {
	var sum uint32
	for i := 0; i+1 < len(h); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(h[i:]))
	}
	for sum > 0xffff {
		sum = sum>>16 + sum&0xffff
	}
	return ^uint16(sum)
}

// udpPayload reads an Ethernet frame holding an IPv4 UDP datagram to port
// 68 and answers the datagram's payload.
func udpPayload(f []byte) ([]byte, bool) {
	if len(f) < 14+20+8 || binary.BigEndian.Uint16(f[12:]) != 0x0800 {
		return nil, false
	}
	ip := f[14:]
	hl := int(ip[0]&0x0f) * 4
	if ip[0]>>4 != 4 || hl < 20 || ip[9] != 17 || len(ip) < hl+8 {
		return nil, false
	}
	total := int(binary.BigEndian.Uint16(ip[2:]))
	if total > len(ip) || total < hl+8 {
		return nil, false
	}
	udp := ip[hl:total]
	if binary.BigEndian.Uint16(udp[2:]) != 68 {
		return nil, false
	}
	n := int(binary.BigEndian.Uint16(udp[4:]))
	if n < 8 || n > len(udp) {
		return nil, false
	}
	return udp[8:n], true
}

// buildFrame wraps a DHCP message in UDP (68 → 67), IPv4 and Ethernet, the
// frame from mac to everyone.
func buildFrame(payload []byte, mac net.HardwareAddr, src, dst netip.Addr) []byte {
	const ethLen, ipLen, udpLen = 14, 20, 8
	f := make([]byte, ethLen+ipLen+udpLen+len(payload))
	copy(f[0:6], []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff})
	copy(f[6:12], mac)
	binary.BigEndian.PutUint16(f[12:], 0x0800)
	ip := f[ethLen:]
	ip[0] = 0x45
	ip[1] = 0x10 // low delay, as DHCP clients mark theirs
	binary.BigEndian.PutUint16(ip[2:], uint16(ipLen+udpLen+len(payload)))
	ip[8] = 64
	ip[9] = 17
	copy(ip[12:16], addr4(src))
	copy(ip[16:20], addr4(dst))
	binary.BigEndian.PutUint16(ip[10:], ipChecksum(ip[:ipLen]))
	udp := ip[ipLen:]
	binary.BigEndian.PutUint16(udp[0:], 68)
	binary.BigEndian.PutUint16(udp[2:], 67)
	binary.BigEndian.PutUint16(udp[4:], uint16(udpLen+len(payload)))
	// A zero checksum is "none" over IPv4, and every DHCP server takes it.
	copy(udp[udpLen:], payload)
	return f
}
