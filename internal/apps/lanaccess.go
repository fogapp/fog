package apps

// LAN access and devices (docs/lan-and-devices.md): the two things a worker
// process or a sidecar can be given that reach past fog's own networks and
// storage. Both are asked for in the spec, service by service, and become
// real only once an operator approves each address and each device
// (approvals.go).
//
// LAN access puts one service on the household's own network, at an address
// of its own, beside the app's network — so it hears and answers what never
// crosses a router: mDNS, SSDP, a broadcast. A device is one serial adapter
// or GPU render node of the host's, handed to one service. The app's main
// service gets neither: a swap deploy runs two of it at once, and two
// containers can't hold one address or one serial port.

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"gitea.lan/matthew/fog/internal/dockerx"
)

// LanNetworkName is the Docker network that is the household's LAN: a
// macvlan on the host's own interface, made the first time an app needs it.
const LanNetworkName = "fog-lan"

// lanMinDockerMajor is the first Docker Engine that lets a compose file say
// which of a container's networks carries its default route (gw_priority).
const lanMinDockerMajor = 28

// LanAccess puts a service on the household LAN: at Address, or at one
// fog leases from the router for it (Lease).
type LanAccess struct {
	// Address is the service's own IPv4 address on the LAN: one the
	// router's DHCP will never hand out, and that nothing else holds.
	Address string `json:"address,omitempty"`
	// Lease has fog ask the router's DHCP for the address instead, under a
	// MAC address of the service's own, and keep renewing it (lanlease.go).
	// The router then never hands the address to anything else. A leased
	// service is acknowledged by its name, not an address.
	Lease bool `json:"lease,omitempty"`
}

// Device is one host device handed to a service.
type Device struct {
	// Path is the device on the host: a serial adapter (/dev/serial/by-id/…,
	// /dev/ttyUSB0, /dev/ttyACM0) or a GPU render node (/dev/dri/renderD128).
	// The by-id spelling follows the adapter across ports and restarts.
	Path string `json:"path"`
	// Mount is where the service sees it; left out, at the same path.
	Mount string `json:"mount,omitempty"`
}

// Target is where the service sees the device.
func (d Device) Target() string {
	if d.Mount != "" {
		return d.Mount
	}
	return d.Path
}

// LanUse is one service's place on the LAN; Service is a process's or a
// sidecar's name. A leased one has no Address in the spec.
type LanUse struct {
	Service string
	Address string
	Lease   bool
}

// Ack is how acknowledgeLanAccess, and the operator's approval, name the
// use: its address, or for a leased one the service.
func (u LanUse) Ack() string {
	if u.Lease {
		return u.Service
	}
	return u.Address
}

// Where says where on the LAN the service is, for a person.
func (u LanUse) Where() string {
	if u.Lease {
		return "at an address the router gives it"
	}
	return "at " + u.Address
}

// DeviceUse is one device one service is handed.
type DeviceUse struct {
	Service string
	Device  Device
}

// LanUses lists the services on the LAN, processes first.
func (s *AppSpec) LanUses() []LanUse {
	var out []LanUse
	for _, p := range s.Processes {
		if p.Lan != nil {
			out = append(out, LanUse{Service: p.Name, Address: p.Lan.Address, Lease: p.Lan.Lease})
		}
	}
	for _, a := range s.Aux {
		if a.Lan != nil {
			out = append(out, LanUse{Service: a.Name, Address: a.Lan.Address, Lease: a.Lan.Lease})
		}
	}
	return out
}

// DeviceUses lists every device a service is handed, processes first.
func (s *AppSpec) DeviceUses() []DeviceUse {
	var out []DeviceUse
	for _, p := range s.Processes {
		for _, d := range p.Devices {
			out = append(out, DeviceUse{Service: p.Name, Device: d})
		}
	}
	for _, a := range s.Aux {
		for _, d := range a.Devices {
			out = append(out, DeviceUse{Service: a.Name, Device: d})
		}
	}
	return out
}

// The devices fog hands out, by where they live on the host. Everything
// else under /dev stays the host's: disks, memory, the console, input.
var (
	serialByIDRe = regexp.MustCompile(`^/dev/serial/by-id/[A-Za-z0-9][A-Za-z0-9._+=@-]*$`)
	serialNodeRe = regexp.MustCompile(`^/dev/tty(USB|ACM)[0-9]+$`)
	renderNodeRe = regexp.MustCompile(`^/dev/dri/renderD[0-9]+$`)
	// A device's place in the container: under /dev, a plain name.
	deviceMountRe = regexp.MustCompile(`^/dev/[A-Za-z0-9][A-Za-z0-9._/+=@-]*$`)
)

// deviceNode reports whether p is a device node fog hands out, spelled
// plainly (no link to follow).
func deviceNode(p string) bool { return serialNodeRe.MatchString(p) || renderNodeRe.MatchString(p) }

// ValidateDevicePath refuses a host path that is not a serial adapter or a
// GPU render node.
func ValidateDevicePath(p string) error {
	if p == "" {
		return fmt.Errorf("a device needs its path on the host")
	}
	if path.Clean(p) != p {
		return fmt.Errorf("device %q must be a plain path", p)
	}
	if serialByIDRe.MatchString(p) || deviceNode(p) {
		return nil
	}
	return fmt.Errorf("device %q is not one fog hands to an app: a serial adapter (/dev/serial/by-id/…, /dev/ttyUSB0, /dev/ttyACM0) or a GPU render node (/dev/dri/renderD128)", p)
}

// ValidateLanAddress refuses anything but a private IPv4 address, spelled
// the one way an address is.
func ValidateLanAddress(a string) (netip.Addr, error) {
	ip, err := netip.ParseAddr(a)
	if err != nil || !ip.Is4() || ip.String() != a {
		return netip.Addr{}, fmt.Errorf("LAN address %q must be an IPv4 address, like 192.168.1.240", a)
	}
	if !ip.IsPrivate() {
		return netip.Addr{}, fmt.Errorf("LAN address %s is not a private address (10.x, 172.16–31.x, 192.168.x)", a)
	}
	return ip, nil
}

// validateLanAndDevices is the part of Validate that reads the spec alone:
// well-formed addresses and devices, none used twice, each acknowledged and
// no acknowledgement left over. What only this machine can answer (is the
// address on its LAN, is the device plugged in) waits for the deploy.
func (s *AppSpec) validateLanAndDevices() error {
	lan := s.LanUses()
	if len(lan) > 0 && s.Sealed() {
		return fmt.Errorf("a sealed app has no route out of the machine — it can't also sit on the LAN")
	}
	ackLan := map[string]bool{}
	for _, a := range s.AcknowledgeLanAccess {
		if ackLan[a] {
			return fmt.Errorf("acknowledgeLanAccess lists %s twice", a)
		}
		ackLan[a] = true
	}
	seenAddr := map[string]string{}
	acked := map[string]bool{}
	for _, u := range lan {
		if u.Lease {
			if u.Address != "" {
				return fmt.Errorf("%s: a LAN place is either at an address or leased from the router, not both", u.Service)
			}
			acked[u.Service] = true
			if !ackLan[u.Service] {
				return fmt.Errorf("%s joins the household LAN, where it can see and talk to every device on the network; list %s under acknowledgeLanAccess to allow it", u.Service, u.Service)
			}
			continue
		}
		if _, err := ValidateLanAddress(u.Address); err != nil {
			return fmt.Errorf("%s: %w", u.Service, err)
		}
		if other, dup := seenAddr[u.Address]; dup {
			return fmt.Errorf("%s and %s both ask for the LAN address %s — each needs its own", other, u.Service, u.Address)
		}
		seenAddr[u.Address] = u.Service
		acked[u.Address] = true
		if !ackLan[u.Address] {
			return fmt.Errorf("%s joins the household LAN at %s, where it can see and talk to every device on the network; list %s under acknowledgeLanAccess to allow it", u.Service, u.Address, u.Address)
		}
	}
	for a := range ackLan {
		if !acked[a] {
			return fmt.Errorf("acknowledgeLanAccess lists %s, which no process or sidecar asks for", a)
		}
	}

	ackDev := map[string]bool{}
	for _, d := range s.AcknowledgeDevices {
		if ackDev[d] {
			return fmt.Errorf("acknowledgeDevices lists %s twice", d)
		}
		ackDev[d] = true
	}
	seenDev := map[string]string{}
	seenMount := map[string]bool{}
	for _, u := range s.DeviceUses() {
		d := u.Device
		if err := ValidateDevicePath(d.Path); err != nil {
			return fmt.Errorf("%s: %w", u.Service, err)
		}
		if d.Mount != "" && (path.Clean(d.Mount) != d.Mount || !deviceMountRe.MatchString(d.Mount) || strings.Contains(d.Mount, "..")) {
			return fmt.Errorf("%s: device %s must mount at a plain path under /dev, not %q", u.Service, d.Path, d.Mount)
		}
		if other, dup := seenDev[d.Path]; dup {
			return fmt.Errorf("%s and %s are both handed %s — a device goes to one service", other, u.Service, d.Path)
		}
		seenDev[d.Path] = u.Service
		if k := u.Service + "\x00" + d.Target(); seenMount[k] {
			return fmt.Errorf("%s is handed two devices at %s", u.Service, d.Target())
		} else {
			seenMount[k] = true
		}
		if !ackDev[d.Path] {
			return fmt.Errorf("%s is handed the host's device %s; list %s under acknowledgeDevices to allow it", u.Service, d.Path, d.Path)
		}
	}
	for d := range ackDev {
		if _, used := seenDev[d]; !used {
			return fmt.Errorf("acknowledgeDevices lists %s, which no process or sidecar is handed", d)
		}
	}
	return nil
}

// HostDevice is what CheckHostDevice learned of a device: the group that
// owns its node, which the container's user must be in to open it.
type HostDevice struct {
	GID int
}

// CheckHostDevice resolves a declared device on this machine: plugged in,
// and — whatever links its name follows — a serial or render node, never
// anything else under /dev. A missing device is a wait (notReadyError), as
// an unmounted share is: the adapter is unplugged, not the spec wrong.
func CheckHostDevice(p string) (HostDevice, error) {
	if err := ValidateDevicePath(p); err != nil {
		return HostDevice{}, rulesError{err}
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		if os.IsNotExist(err) {
			return HostDevice{}, notReadyError{fmt.Errorf("device %s is not plugged in", p)}
		}
		return HostDevice{}, fmt.Errorf("device %s: %w", p, err)
	}
	if !deviceNode(real) {
		return HostDevice{}, rulesError{fmt.Errorf("device %s leads to %s, which is not a serial adapter or a GPU render node", p, real)}
	}
	fi, err := os.Stat(real)
	if err != nil {
		return HostDevice{}, fmt.Errorf("device %s: %w", p, err)
	}
	if fi.Mode()&os.ModeCharDevice == 0 {
		return HostDevice{}, rulesError{fmt.Errorf("device %s (%s) is not a character device", p, real)}
	}
	hd := HostDevice{GID: -1}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		hd.GID = int(st.Gid)
	}
	return hd, nil
}

// LanSegment is the household LAN as this machine sits on it.
type LanSegment struct {
	Interface string       // the host interface that carries the default route
	Subnet    netip.Prefix // that interface's IPv4 network
	Gateway   netip.Addr   // the router
	Host      netip.Addr   // the machine's own address there
}

// Admit refuses an address that can't be a service's on this LAN.
func (seg LanSegment) Admit(a netip.Addr) error {
	sub := seg.Subnet.Masked()
	switch {
	case !sub.Contains(a):
		return fmt.Errorf("%s is not on this server's network (%s)", a, sub)
	case a == seg.Host:
		return fmt.Errorf("%s is this server's own address", a)
	case a == seg.Gateway:
		return fmt.Errorf("%s is the router's address", a)
	case a == sub.Addr():
		return fmt.Errorf("%s is the network's own address, not a host's", a)
	case a == broadcastOf(sub):
		return fmt.Errorf("%s is the network's broadcast address", a)
	}
	return nil
}

func broadcastOf(p netip.Prefix) netip.Addr {
	b := p.Addr().As4()
	for i := p.Bits(); i < 32; i++ {
		b[i/8] |= 1 << (7 - i%8)
	}
	return netip.AddrFrom4(b)
}

// defaultRoute reads the kernel's IPv4 routing table (/proc/net/route) for
// the default route: its interface and the router's address.
func defaultRoute(table string) (iface string, gateway netip.Addr, err error) {
	for i, line := range strings.Split(table, "\n") {
		f := strings.Fields(line)
		if i == 0 || len(f) < 8 {
			continue
		}
		// Destination and mask all zero, the route up and through a gateway.
		flags, ferr := strconv.ParseUint(f[3], 16, 32)
		if f[1] != "00000000" || f[7] != "00000000" || ferr != nil || flags&0x3 != 0x3 {
			continue
		}
		gw, gerr := strconv.ParseUint(f[2], 16, 32)
		if gerr != nil {
			continue
		}
		// The table prints addresses in the machine's byte order: reversed.
		return f[0], netip.AddrFrom4([4]byte{byte(gw), byte(gw >> 8), byte(gw >> 16), byte(gw >> 24)}), nil
	}
	return "", netip.Addr{}, fmt.Errorf("this server has no default route")
}

// HostLanSegment finds the household LAN: the network of the interface the
// machine's default route leaves by.
func HostLanSegment() (LanSegment, error) {
	table, err := os.ReadFile("/proc/net/route")
	if err != nil {
		return LanSegment{}, fmt.Errorf("reading this server's routes: %w", err)
	}
	name, gw, err := defaultRoute(string(table))
	if err != nil {
		return LanSegment{}, err
	}
	ifc, err := net.InterfaceByName(name)
	if err != nil {
		return LanSegment{}, fmt.Errorf("interface %s: %w", name, err)
	}
	addrs, err := ifc.Addrs()
	if err != nil {
		return LanSegment{}, fmt.Errorf("interface %s: %w", name, err)
	}
	for _, a := range addrs {
		p, err := netip.ParsePrefix(a.String())
		if err != nil || !p.Addr().Is4() || !p.Masked().Contains(gw) {
			continue
		}
		return LanSegment{Interface: name, Subnet: p.Masked(), Gateway: gw, Host: p.Addr()}, nil
	}
	return LanSegment{}, fmt.Errorf("interface %s has no IPv4 network holding its router %s", name, gw)
}

// prepareLan makes the LAN network for a spec that asks for it, after
// checking each address against this machine's LAN and every other app's,
// and leases from the router the addresses of the services that lease
// theirs. specs are the deployed specs, the one being deployed among them.
func (e *Engine) prepareLan(ctx context.Context, name string, spec *AppSpec, specs map[string]*AppSpec) (map[string]ServiceLease, error) {
	uses := spec.LanUses()
	// What it leased and no longer asks for goes back to the router.
	e.releaseUnused(name, spec)
	if len(uses) == 0 {
		return nil, nil
	}
	seg, err := e.lanSegment()
	if err != nil {
		return nil, rulesError{fmt.Errorf("%s asks for the household LAN, which fog can't find: %w", name, err)}
	}
	held := func(service, addr string) error {
		for other, os := range specs {
			if other == name {
				continue
			}
			for _, ou := range os.LanUses() {
				if !ou.Lease && ou.Address == addr {
					return rulesError{fmt.Errorf("%s (%s) asks for the LAN address %s, which %s (%s) already holds", name, service, addr, other, ou.Service)}
				}
			}
		}
		return nil
	}
	for _, u := range uses {
		if u.Lease {
			continue
		}
		ip, err := ValidateLanAddress(u.Address)
		if err == nil {
			err = seg.Admit(ip)
		}
		if err != nil {
			return nil, rulesError{fmt.Errorf("%s (%s): %w", name, u.Service, err)}
		}
		if err := held(u.Service, u.Address); err != nil {
			return nil, err
		}
	}
	if v, err := e.Docker.Version(ctx); err == nil {
		if major, _ := strconv.Atoi(strings.SplitN(v.Version, ".", 2)[0]); major > 0 && major < lanMinDockerMajor {
			return nil, rulesError{fmt.Errorf("LAN access needs Docker %d or newer; this server runs %s", lanMinDockerMajor, v.Version)}
		}
	}
	var leases map[string]ServiceLease
	for _, u := range uses {
		if !u.Lease {
			continue
		}
		l, err := e.leaseFor(ctx, name, spec, u.Service, seg)
		if err != nil {
			return nil, err
		}
		if err := held(u.Service, l.Address); err != nil {
			return nil, err
		}
		if leases == nil {
			leases = map[string]ServiceLease{}
		}
		leases[u.Service] = l
	}
	if err := e.Docker.EnsureLanNetwork(ctx, LanNetworkName, dockerx.LanNetwork{
		Parent: seg.Interface, Subnet: seg.Subnet.String(), Gateway: seg.Gateway.String(),
	}, map[string]string{netLabel: "lan"}); err != nil {
		return nil, err
	}
	return leases, nil
}
