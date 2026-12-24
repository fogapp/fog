package apps

import (
	"context"
	"encoding/json"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"gitea.lan/matthew/fog/internal/lanlease"
	"gitea.lan/matthew/fog/internal/store"
	"gitea.lan/matthew/fog/internal/store/storetest"
)

func leasedSpec() *AppSpec {
	return &AppSpec{
		Source: Source{Type: "git", Repo: "ssh://git@example.com/den.git"},
		Processes: []Process{
			{Name: "worker", Command: []string{"./bin/jobs"}},
			{Name: "runtime", Command: []string{"./bin/runtime"}, Lan: &LanAccess{Lease: true}},
		},
		AcknowledgeLanAccess: []string{"runtime"},
	}
}

func TestValidateLeasedLan(t *testing.T) {
	if err := leasedSpec().validateLanAndDevices(); err != nil {
		t.Fatalf("a leased place, acknowledged by its service: %v", err)
	}
	unacked := leasedSpec()
	unacked.AcknowledgeLanAccess = nil
	if err := unacked.validateLanAndDevices(); err == nil || !strings.Contains(err.Error(), "list runtime under acknowledgeLanAccess") {
		t.Errorf("err = %v, want the acknowledgement asked for", err)
	}
	both := leasedSpec()
	both.Processes[1].Lan.Address = "192.168.1.240"
	if err := both.validateLanAndDevices(); err == nil || !strings.Contains(err.Error(), "not both") {
		t.Errorf("err = %v, want an address and a lease refused together", err)
	}
	stale := leasedSpec()
	stale.Processes[1].Lan = nil
	if err := stale.validateLanAndDevices(); err == nil || !strings.Contains(err.Error(), "which no process or sidecar asks for") {
		t.Errorf("err = %v, want a leftover acknowledgement refused", err)
	}
	need := (&Engine{}).requiredApprovals("den", leasedSpec())
	if len(need) != 1 || need[0] != (store.Approval{Kind: ApproveLan, Value: "runtime"}) {
		t.Errorf("requiredApprovals = %v", need)
	}
	if r := BuildReview("den", leasedSpec()); len(r.Lan) != 1 || r.Lan[0] != "runtime at an address the router gives it" {
		t.Errorf("review lan = %v", r.Lan)
	}
}

func TestRenderLeasedLan(t *testing.T) {
	dir := t.TempDir()
	m := &Materializer{DataDir: dir}
	spec := leasedSpec()
	nets := defaultNetworks("den", spec)
	nets.gatewayIP = "10.201.0.1"
	if err := m.RenderWith("den", spec, nil, "fog/den:abc", "", nets, io.Discard); err == nil || !strings.Contains(err.Error(), "has none") {
		t.Fatalf("err = %v, want a render with no lease refused", err)
	}
	nets.lanLeases = map[string]ServiceLease{"runtime": {Address: "192.168.1.163", MAC: "02:aa:bb:cc:dd:ee"}}
	if err := m.RenderWith("den", spec, nil, "fog/den:abc", "", nets, io.Discard); err != nil {
		t.Fatal(err)
	}
	compose, _ := os.ReadFile(filepath.Join(dir, "apps", "den", "compose.yaml"))
	var doc struct {
		Services map[string]struct {
			Networks map[string]map[string]any `yaml:"networks"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(compose, &doc); err != nil {
		t.Fatal(err)
	}
	lan := doc.Services["den-runtime"].Networks["lan"]
	if lan["ipv4_address"] != "192.168.1.163" || lan["mac_address"] != "02:aa:bb:cc:dd:ee" || lan["gw_priority"] != 1 {
		t.Errorf("runtime's lan attachment = %v", lan)
	}
}

// fakeLeaser is a router: it hands out .150 up, keeps what it gave each
// MAC, and counts what it was asked.
type fakeLeaser struct {
	next                       byte
	byMAC                      map[string]netip.Addr
	acquired, renewed, release int
	prior                      netip.Addr
	hostname                   string
}

func (f *fakeLeaser) Acquire(_ context.Context, _ string, c lanlease.Client, prior netip.Addr) (lanlease.Lease, error) {
	f.acquired++
	f.prior, f.hostname = prior, c.Hostname
	a, ok := f.byMAC[c.MAC.String()]
	if !ok {
		a = netip.AddrFrom4([4]byte{192, 168, 1, 150 + f.next})
		f.next++
		f.byMAC[c.MAC.String()] = a
	}
	return lanlease.Lease{Address: a, Server: netip.MustParseAddr("192.168.1.1"), Duration: time.Hour}, nil
}

func (f *fakeLeaser) Renew(_ context.Context, _ string, c lanlease.Client, l lanlease.Lease) (lanlease.Lease, error) {
	f.renewed++
	return lanlease.Lease{Address: l.Address, Server: l.Server, Duration: time.Hour}, nil
}

func (f *fakeLeaser) Release(_ string, c lanlease.Client, l lanlease.Lease) error {
	f.release++
	delete(f.byMAC, c.MAC.String())
	return nil
}

func TestLeaseLifecycle(t *testing.T) {
	st, err := storetest.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	seg := LanSegment{Interface: "eth0", Subnet: netip.MustParsePrefix("192.168.1.0/24"),
		Gateway: netip.MustParseAddr("192.168.1.1"), Host: netip.MustParseAddr("192.168.1.10")}
	f := &fakeLeaser{byMAC: map[string]netip.Addr{}}
	e := &Engine{Store: st, Log: discardLog(), LanLeaser: f, LanSegment: func() (LanSegment, error) { return seg, nil }}
	app, _ := st.CreateApp("den")
	spec := leasedSpec()
	b, _ := json.Marshal(spec)
	rev, _ := st.CreateRevision(app.ID, string(b), "", "t")
	st.SetAppCurrentRev(app.ID, rev.Rev)

	first, err := e.leaseFor(t.Context(), "den", spec, "runtime", seg)
	if err != nil {
		t.Fatal(err)
	}
	if first.Address != "192.168.1.150" || f.acquired != 1 || f.hostname != "den" {
		t.Fatalf("lease = %+v after %d asks, hostname %q", first, f.acquired, f.hostname)
	}
	// A lease that still runs is the one the next deploy uses: the router
	// isn't asked again.
	again, _ := e.leaseFor(t.Context(), "den", spec, "runtime", seg)
	if again != first || f.acquired != 1 {
		t.Fatalf("second deploy = %+v, asked %d times", again, f.acquired)
	}

	// Half its time gone: the loop renews it.
	rec, _ := st.LanLease(app.ID, "runtime")
	rec.ExpiresAt = time.Now().Add(20 * time.Minute).UTC().Format(time.RFC3339)
	rec.RenewedAt = time.Now().Add(-40 * time.Minute).UTC().Format(time.RFC3339)
	st.SetLanLease(*rec)
	e.RenewLeases(t.Context())
	if f.renewed != 1 {
		t.Fatalf("renewed %d times, want 1", f.renewed)
	}
	e.RenewLeases(t.Context())
	if f.renewed != 1 {
		t.Fatalf("a fresh lease was renewed again")
	}

	// Expired while fog was down: asked for afresh, the same address
	// wanted back, under the same MAC.
	rec, _ = st.LanLease(app.ID, "runtime")
	rec.ExpiresAt = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	st.SetLanLease(*rec)
	back, _ := e.leaseFor(t.Context(), "den", spec, "runtime", seg)
	if back != first || f.acquired != 2 || f.prior.String() != "192.168.1.150" {
		t.Fatalf("after expiry = %+v, prior %s", back, f.prior)
	}

	// The checkbox off: the address goes back, the MAC stays the service's.
	off := leasedSpec()
	off.Processes[1].Lan = nil
	off.AcknowledgeLanAccess = nil
	e.releaseUnused("den", off)
	rec, _ = st.LanLease(app.ID, "runtime")
	if f.release != 1 || rec.Address != "" || rec.MAC != first.MAC {
		t.Fatalf("after release: %d releases, record %+v", f.release, rec)
	}
	// Nothing left to give back the second time.
	e.releaseUnused("den", off)
	if f.release != 1 {
		t.Fatalf("released %d times", f.release)
	}
}

// The switch on an app's page: on leases a place and acknowledges it, off
// takes it away — a fixed address and its acknowledgement too — and a
// switch already where it's asked to go changes nothing.
func TestSetHomeNetwork(t *testing.T) {
	spec := leasedSpec()
	spec.Processes[1].Lan = nil
	spec.AcknowledgeLanAccess = nil
	if changed, err := SetHomeNetwork(spec, "runtime", true); err != nil || !changed {
		t.Fatalf("on: %v, %v", changed, err)
	}
	if err := spec.validateLanAndDevices(); err != nil {
		t.Fatalf("the spec the switch wrote: %v", err)
	}
	if changed, _ := SetHomeNetwork(spec, "runtime", true); changed {
		t.Error("on twice changed the spec")
	}
	if changed, _ := SetHomeNetwork(spec, "runtime", false); !changed || spec.Processes[1].Lan != nil || spec.AcknowledgeLanAccess != nil {
		t.Errorf("off left %+v, %v", spec.Processes[1].Lan, spec.AcknowledgeLanAccess)
	}
	fixed := lanSpec()
	if changed, _ := SetHomeNetwork(fixed, "adapters", false); !changed || fixed.AcknowledgeLanAccess != nil {
		t.Errorf("off left the fixed address acknowledged: %v", fixed.AcknowledgeLanAccess)
	}
	if _, err := SetHomeNetwork(spec, "nope", true); err == nil {
		t.Error("a process the app doesn't have was given a place")
	}
}
