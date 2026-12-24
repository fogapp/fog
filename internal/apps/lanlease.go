package apps

// Leased places on the home network (docs/lan-and-devices.md): a service
// whose spec says `lan: { lease: true }` joins the LAN at an address fog
// asks the household router's DHCP for, under a MAC address that is the
// service's for good. The router then knows the address is taken and lists
// the service by name; nobody has to find an address it will never hand
// out. Fog renews each lease while the spec asks for it, and gives it back
// when the spec stops asking or the app is deleted.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"

	"gitea.lan/matthew/fog/internal/lanlease"
	"gitea.lan/matthew/fog/internal/loop"
	"gitea.lan/matthew/fog/internal/store"
)

// ServiceLease is where a leased service sits on the LAN.
type ServiceLease struct {
	Address string
	MAC     string
}

// LanLeaser speaks DHCP to the router on the named interface. The engine's
// is lanlease over a packet socket; tests give one of their own.
type LanLeaser interface {
	Acquire(ctx context.Context, iface string, c lanlease.Client, prior netip.Addr) (lanlease.Lease, error)
	Renew(ctx context.Context, iface string, c lanlease.Client, l lanlease.Lease) (lanlease.Lease, error)
	Release(iface string, c lanlease.Client, l lanlease.Lease) error
}

type dhcpLeaser struct{}

func (dhcpLeaser) Acquire(ctx context.Context, iface string, c lanlease.Client, prior netip.Addr) (lanlease.Lease, error) {
	conn, err := lanlease.Dial(iface)
	if err != nil {
		return lanlease.Lease{}, err
	}
	defer conn.Close()
	return lanlease.Acquire(ctx, conn, c, prior)
}

func (dhcpLeaser) Renew(ctx context.Context, iface string, c lanlease.Client, l lanlease.Lease) (lanlease.Lease, error) {
	conn, err := lanlease.Dial(iface)
	if err != nil {
		return lanlease.Lease{}, err
	}
	defer conn.Close()
	return lanlease.Renew(ctx, conn, c, l)
}

func (dhcpLeaser) Release(iface string, c lanlease.Client, l lanlease.Lease) error {
	conn, err := lanlease.Dial(iface)
	if err != nil {
		return err
	}
	defer conn.Close()
	return lanlease.Release(conn, c, l)
}

func (e *Engine) leaser() LanLeaser {
	if e.LanLeaser != nil {
		return e.LanLeaser
	}
	return dhcpLeaser{}
}

func (e *Engine) lanSegment() (LanSegment, error) {
	if e.LanSegment != nil {
		return e.LanSegment()
	}
	return HostLanSegment()
}

// leaseTimeout bounds one conversation with the router.
const leaseTimeout = 20 * time.Second

// leaseHostname is the name the router lists a service by: the app's, or
// app-service when more than one of its services leases a place.
func leaseHostname(app string, spec *AppSpec, service string) string {
	n := 0
	for _, u := range spec.LanUses() {
		if u.Lease {
			n++
		}
	}
	h := app
	if n > 1 {
		h = app + "-" + service
	}
	if len(h) > 63 {
		h = h[:63]
	}
	return h
}

// leaseRecord reads what the store holds of a lease, as lanlease's.
func leaseRecord(r *store.LanLease) (lanlease.Client, lanlease.Lease, time.Time) {
	mac, _ := net.ParseMAC(r.MAC)
	l := lanlease.Lease{}
	l.Address, _ = netip.ParseAddr(r.Address)
	l.Server, _ = netip.ParseAddr(r.Server)
	expires, _ := time.Parse(time.RFC3339, r.ExpiresAt)
	renewed, _ := time.Parse(time.RFC3339, r.RenewedAt)
	if !expires.IsZero() && !renewed.IsZero() {
		l.Duration = expires.Sub(renewed)
	}
	return lanlease.Client{MAC: mac}, l, expires
}

func (e *Engine) recordLease(appID int64, service string, c lanlease.Client, l lanlease.Lease) error {
	t := time.Now().UTC()
	return e.Store.SetLanLease(store.LanLease{
		AppID: appID, Service: service, MAC: c.MAC.String(),
		Address: l.Address.String(), Server: l.Server.String(),
		ExpiresAt: t.Add(l.Duration).Format(time.RFC3339), RenewedAt: t.Format(time.RFC3339),
	})
}

// leaseFor answers the address service of app holds on the LAN: the lease
// it has, while it lasts and is on this LAN, or a new one from the router —
// the same address as before, if the router still has it to give.
func (e *Engine) leaseFor(ctx context.Context, name string, spec *AppSpec, service string, seg LanSegment) (ServiceLease, error) {
	app, err := e.Store.AppByName(name)
	if err != nil {
		return ServiceLease{}, err
	}
	c := lanlease.Client{MAC: lanlease.NewMAC(), Hostname: leaseHostname(name, spec, service)}
	var prior netip.Addr
	rec, err := e.Store.LanLease(app.ID, service)
	switch {
	case err == nil:
		held, l, expires := leaseRecord(rec)
		if held.MAC != nil {
			c.MAC = held.MAC
		}
		if l.Address.IsValid() && seg.Subnet.Contains(l.Address) {
			if time.Now().Before(expires) {
				return ServiceLease{Address: l.Address.String(), MAC: c.MAC.String()}, nil
			}
			prior = l.Address
		}
	case !errors.Is(err, store.ErrNotFound):
		return ServiceLease{}, err
	}
	lctx, cancel := context.WithTimeout(ctx, leaseTimeout)
	defer cancel()
	l, err := e.leaser().Acquire(lctx, seg.Interface, c, prior)
	if err != nil {
		return ServiceLease{}, fmt.Errorf("%s (%s) needs an address on the home network, and the router gave none: %w", name, service, err)
	}
	if err := seg.Admit(l.Address); err != nil {
		return ServiceLease{}, fmt.Errorf("%s (%s): the router offered %s, which fog can't use: %w", name, service, l.Address, err)
	}
	if err := e.recordLease(app.ID, service, c, l); err != nil {
		return ServiceLease{}, err
	}
	e.Log.Info("leased an address on the home network", "app", name, "service", service, "address", l.Address, "mac", c.MAC, "for", l.Duration)
	return ServiceLease{Address: l.Address.String(), MAC: c.MAC.String()}, nil
}

// leasedServices is the services spec leases a place for.
func leasedServices(spec *AppSpec) map[string]bool {
	out := map[string]bool{}
	for _, u := range spec.LanUses() {
		if u.Lease {
			out[u.Service] = true
		}
	}
	return out
}

// releaseUnused gives back app's leases that spec no longer asks for. The
// record stays, MAC and all, so asking again brings the same address back.
func (e *Engine) releaseUnused(name string, spec *AppSpec) {
	if e.Store == nil {
		return
	}
	app, err := e.Store.AppByName(name)
	if err != nil {
		return
	}
	e.releaseLeases(app.ID, name, leasedServices(spec))
}

// releaseLeases gives back every lease of the app's but keep's.
func (e *Engine) releaseLeases(appID int64, name string, keep map[string]bool) {
	all, err := e.Store.LanLeases()
	if err != nil {
		return
	}
	var seg *LanSegment
	for _, rec := range all {
		if rec.AppID != appID || keep[rec.Service] || rec.Address == "" {
			continue
		}
		if seg == nil {
			s, err := e.lanSegment()
			if err != nil {
				return
			}
			seg = &s
		}
		c, l, _ := leaseRecord(&rec)
		if err := e.leaser().Release(seg.Interface, c, l); err != nil {
			e.Log.Warn("giving an address on the home network back", "app", name, "service", rec.Service, "address", rec.Address, "err", err)
		}
		rec.Address, rec.Server, rec.ExpiresAt = "", "", ""
		if err := e.Store.SetLanLease(rec); err != nil {
			e.Log.Warn("recording a lease given back", "app", name, "service", rec.Service, "err", err)
		}
	}
}

// LeaseInterval is how often leases are looked at; each is renewed once
// half of it has run.
const LeaseInterval = 5 * time.Minute

// LeaseLoop is RenewLeases every LeaseInterval.
func (e *Engine) LeaseLoop(ctx context.Context) {
	loop.Every(ctx, LeaseInterval, LeaseInterval, e.RenewLeases)
}

// RenewLeases renews each lease past half its time whose app's current
// spec still asks for it. One the router won't renew is asked for afresh;
// if that brings another address, the app is started again on it.
func (e *Engine) RenewLeases(ctx context.Context) {
	all, err := e.Store.LanLeases()
	if err != nil || len(all) == 0 {
		return
	}
	seg, err := e.lanSegment()
	if err != nil {
		e.Log.Warn("renewing addresses on the home network", "err", err)
		return
	}
	for _, rec := range all {
		if rec.Address == "" || ctx.Err() != nil {
			continue
		}
		app, err := e.Store.AppByID(rec.AppID)
		if err != nil {
			continue
		}
		_, spec, err := SpecAt(e.Store, app.ID, app.CurrentRev)
		if err != nil || !leasedServices(spec)[rec.Service] {
			continue
		}
		c, l, expires := leaseRecord(&rec)
		c.Hostname = leaseHostname(app.Name, spec, rec.Service)
		if time.Until(expires) > l.Duration/2 {
			continue
		}
		lctx, cancel := context.WithTimeout(ctx, leaseTimeout)
		next, err := e.leaser().Renew(lctx, seg.Interface, c, l)
		var nak *lanlease.NakError
		if errors.As(err, &nak) || (err != nil && time.Now().After(expires)) {
			next, err = e.leaser().Acquire(lctx, seg.Interface, c, l.Address)
		}
		cancel()
		if err != nil {
			e.Log.Warn("renewing an address on the home network", "app", app.Name, "service", rec.Service, "address", rec.Address, "err", err)
			continue
		}
		if err := e.recordLease(app.ID, rec.Service, c, next); err != nil {
			e.Log.Warn("recording a renewed lease", "app", app.Name, "err", err)
			continue
		}
		if next.Address != l.Address {
			e.Log.Warn("the router moved a service on the home network", "app", app.Name, "service", rec.Service, "from", l.Address, "to", next.Address)
			if app.DesiredState == "running" {
				if unlock, ok := e.tryLock(app.Name); ok {
					if err := e.startLocked(ctx, app.Name); err != nil {
						e.Log.Warn("starting an app on its new address", "app", app.Name, "err", err)
					}
					unlock()
				}
			}
		}
	}
}

// SetHomeNetwork gives process a place on the home network at an address
// leased from the router, acknowledged, or (on false) takes whatever place
// it has away, acknowledgement and all — the home-network switch on an
// app's page. changed is false when the spec already says so.
func SetHomeNetwork(spec *AppSpec, process string, on bool) (changed bool, err error) {
	i := -1
	for j, p := range spec.Processes {
		if p.Name == process {
			i = j
		}
	}
	if i < 0 {
		return false, fmt.Errorf("this app has no process named %s", process)
	}
	p := &spec.Processes[i]
	if on {
		if p.Lan != nil {
			return false, nil
		}
		p.Lan = &LanAccess{Lease: true}
		spec.AcknowledgeLanAccess = append(spec.AcknowledgeLanAccess, process)
		return true, nil
	}
	if p.Lan == nil {
		return false, nil
	}
	ack := LanUse{Service: p.Name, Address: p.Lan.Address, Lease: p.Lan.Lease}.Ack()
	p.Lan = nil
	kept := spec.AcknowledgeLanAccess[:0]
	for _, a := range spec.AcknowledgeLanAccess {
		if a != ack {
			kept = append(kept, a)
		}
	}
	spec.AcknowledgeLanAccess = kept
	if len(kept) == 0 {
		spec.AcknowledgeLanAccess = nil
	}
	return true, nil
}

// HomeNetworkState is the home-network switch as an app's page shows it.
type HomeNetworkState struct {
	// Process and Why are what the app's fog.yaml says (homeNetwork).
	Process string `json:"process"`
	Why     string `json:"why"`
	On      bool   `json:"on"`
	// Address is where the process sits on the LAN now, when fog knows:
	// its fixed address, or the one leased for it.
	Address string `json:"address,omitempty"`
}

// HomeNetwork answers the switch's state for app at spec.
func (e *Engine) HomeNetwork(app *store.App, spec *AppSpec, process, why string) HomeNetworkState {
	st := HomeNetworkState{Process: process, Why: why}
	for _, p := range spec.Processes {
		if p.Name != process || p.Lan == nil {
			continue
		}
		st.On = true
		st.Address = p.Lan.Address
		if p.Lan.Lease {
			if rec, err := e.Store.LanLease(app.ID, process); err == nil {
				st.Address = rec.Address
			}
		}
	}
	return st
}
