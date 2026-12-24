package apps

import (
	"errors"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"gitea.lan/matthew/fog/internal/store"
)

func lanSpec() *AppSpec {
	return &AppSpec{
		Source: Source{Type: "git", Repo: "ssh://git@example.com/homehub.git"},
		Processes: []Process{
			{Name: "worker", Command: []string{"./bin/jobs"}},
			{Name: "adapters", Command: []string{"./bin/adapters"}, Lan: &LanAccess{Address: "192.168.1.240"}},
		},
		Aux: []AuxService{{
			Name: "zigbee", Image: "ghcr.io/koenkk/zigbee2mqtt:2.14.3",
			Devices: []Device{{Path: "/dev/serial/by-id/usb-Nabu_Casa_SkyConnect_v1.0_abc-if00-port0", Mount: "/dev/ttyACM0"}},
		}},
		AcknowledgeLanAccess: []string{"192.168.1.240"},
		AcknowledgeDevices:   []string{"/dev/serial/by-id/usb-Nabu_Casa_SkyConnect_v1.0_abc-if00-port0"},
	}
}

func TestValidateLanAndDevices(t *testing.T) {
	if err := lanSpec().Validate(); err != nil {
		t.Fatalf("a spec that acknowledges what it asks for: %v", err)
	}
	cases := []struct {
		name string
		edit func(*AppSpec)
		want string
	}{
		{"LAN address not acknowledged", func(s *AppSpec) { s.AcknowledgeLanAccess = nil }, "acknowledgeLanAccess"},
		{"acknowledged address nobody takes", func(s *AppSpec) { s.AcknowledgeLanAccess = append(s.AcknowledgeLanAccess, "192.168.1.241") }, "no process or sidecar asks for"},
		{"public address", func(s *AppSpec) {
			s.Processes[1].Lan.Address = "8.8.8.8"
			s.AcknowledgeLanAccess = []string{"8.8.8.8"}
		}, "not a private address"},
		{"not an address", func(s *AppSpec) {
			s.Processes[1].Lan.Address = "192.168.1.240/24"
			s.AcknowledgeLanAccess = []string{"192.168.1.240/24"}
		}, "must be an IPv4 address"},
		{"IPv6", func(s *AppSpec) {
			s.Processes[1].Lan.Address = "fd00::5"
			s.AcknowledgeLanAccess = []string{"fd00::5"}
		}, "must be an IPv4 address"},
		{"two services, one address", func(s *AppSpec) { s.Aux[0].Lan = &LanAccess{Address: "192.168.1.240"} }, "each needs its own"},
		{"sealed", func(s *AppSpec) { s.Network = NetworkSealed }, "sealed app"},
		{"device not acknowledged", func(s *AppSpec) { s.AcknowledgeDevices = nil }, "acknowledgeDevices"},
		{"acknowledged device nobody is handed", func(s *AppSpec) { s.AcknowledgeDevices = append(s.AcknowledgeDevices, "/dev/ttyUSB3") }, "no process or sidecar is handed"},
		{"a disk", func(s *AppSpec) {
			s.Aux[0].Devices[0].Path = "/dev/sda"
			s.AcknowledgeDevices = []string{"/dev/sda"}
		}, "not one fog hands to an app"},
		{"a path out of by-id", func(s *AppSpec) {
			s.Aux[0].Devices[0].Path = "/dev/serial/by-id/../../sda"
			s.AcknowledgeDevices = []string{"/dev/serial/by-id/../../sda"}
		}, "plain path"},
		{"mount outside /dev", func(s *AppSpec) { s.Aux[0].Devices[0].Mount = "/etc/passwd" }, "under /dev"},
		{"mount read as two paths", func(s *AppSpec) { s.Aux[0].Devices[0].Mount = "/dev/tty:rwm" }, "under /dev"},
		{"one device, two services", func(s *AppSpec) {
			s.Processes[0].Devices = []Device{{Path: s.Aux[0].Devices[0].Path}}
		}, "a device goes to one service"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := lanSpec()
			tc.edit(s)
			if err := s.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want it to say %q", err, tc.want)
			}
		})
	}
}

func TestValidateDevicePath(t *testing.T) {
	for _, ok := range []string{"/dev/ttyUSB0", "/dev/ttyACM12", "/dev/dri/renderD128", "/dev/serial/by-id/usb-1a86_USB_Serial-if00-port0"} {
		if err := ValidateDevicePath(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "/dev", "/dev/sda1", "/dev/mem", "/dev/tty0", "/dev/ttyS0", "/dev/dri/card0", "/dev/serial/by-id/", "/dev/serial/by-id/a b", "/dev/serial/by-id/a$b", "/dev/serial/by-id/a:b", "/dev/ttyUSB0/", "dev/ttyUSB0"} {
		if err := ValidateDevicePath(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

// The main service is never on the LAN and never handed a device: a spec
// has nowhere to say so.
func TestRenderLanAndDevices(t *testing.T) {
	dir := t.TempDir()
	m := &Materializer{DataDir: dir, CheckDevice: func(p string) (HostDevice, error) { return HostDevice{GID: 20}, nil }}
	spec := lanSpec()
	nets := defaultNetworks("homehub", spec)
	nets.gatewayIP = "10.201.0.1"
	if err := m.RenderWith("homehub", spec, map[string]string{"A": "b"}, "fog/homehub:abc", "", nets, io.Discard); err != nil {
		t.Fatal(err)
	}
	compose, _ := os.ReadFile(filepath.Join(dir, "apps", "homehub", "compose.yaml"))
	var doc struct {
		Services map[string]struct {
			Networks   map[string]map[string]any `yaml:"networks"`
			ExtraHosts []string                  `yaml:"extra_hosts"`
			Devices    []string                  `yaml:"devices"`
			GroupAdd   []string                  `yaml:"group_add"`
			CapDrop    []string                  `yaml:"cap_drop"`
		} `yaml:"services"`
		Networks map[string]map[string]any `yaml:"networks"`
	}
	if err := yaml.Unmarshal(compose, &doc); err != nil {
		t.Fatal(err)
	}
	if n := doc.Networks["lan"]; n["external"] != true || n["name"] != LanNetworkName {
		t.Errorf("lan network = %v, want fog's external one", n)
	}
	ad := doc.Services["homehub-adapters"]
	if lan := ad.Networks["lan"]; lan["ipv4_address"] != "192.168.1.240" || lan["gw_priority"] != 1 {
		t.Errorf("adapters' lan attachment = %v", lan)
	}
	if _, own := ad.Networks["fog-app-homehub"]; !own {
		t.Errorf("adapters left the app's network: %v", ad.Networks)
	}
	// Its default route is the LAN's, so fog is reached by the app
	// network's gateway, never Docker's host-gateway.
	if len(ad.ExtraHosts) == 0 || ad.ExtraHosts[0] != "host.docker.internal:10.201.0.1" {
		t.Errorf("adapters' extra_hosts = %v", ad.ExtraHosts)
	}
	for _, svc := range []string{"homehub", "homehub-worker", "zigbee"} {
		if _, on := doc.Services[svc].Networks["lan"]; on {
			t.Errorf("%s is on the LAN, which only adapters asked for", svc)
		}
	}
	if h := doc.Services["homehub-worker"].ExtraHosts; len(h) == 0 || h[0] != "host.docker.internal:host-gateway" {
		t.Errorf("worker's extra_hosts = %v, want Docker's host-gateway", h)
	}
	z := doc.Services["zigbee"]
	if len(z.Devices) != 1 || z.Devices[0] != "/dev/serial/by-id/usb-Nabu_Casa_SkyConnect_v1.0_abc-if00-port0:/dev/ttyACM0:rw" {
		t.Errorf("zigbee devices = %v", z.Devices)
	}
	if len(z.GroupAdd) != 1 || z.GroupAdd[0] != "20" {
		t.Errorf("zigbee group_add = %v, want the device node's group", z.GroupAdd)
	}
	// A device changes nothing else a container gives up.
	if strings.Join(z.CapDrop, ",") != "MKNOD,NET_RAW" {
		t.Errorf("zigbee cap_drop = %v", z.CapDrop)
	}
	if len(doc.Services["homehub"].Devices) != 0 || len(ad.Devices) != 0 {
		t.Error("a service that asked for no device was handed one")
	}
}

func TestRenderWaitsForAnUnpluggedDevice(t *testing.T) {
	m := &Materializer{DataDir: t.TempDir(), CheckDevice: CheckHostDevice}
	spec := lanSpec()
	spec.Processes[1].Lan, spec.AcknowledgeLanAccess = nil, nil
	spec.Aux[0].Devices[0].Path = "/dev/serial/by-id/usb-not-plugged-in"
	spec.AcknowledgeDevices = []string{"/dev/serial/by-id/usb-not-plugged-in"}
	err := m.Render("homehub", spec, nil, "fog/homehub:abc", "", io.Discard)
	var nr notReadyError
	if !errors.As(err, &nr) || !strings.Contains(err.Error(), "not plugged in") {
		t.Errorf("err = %v, want a wait for the device", err)
	}
}

// A name under by-id is only a name: what it links to decides.
func TestCheckHostDeviceFollowsTheLink(t *testing.T) {
	if _, err := CheckHostDevice("/dev/sda"); err == nil {
		t.Error("a disk was handed out")
	}
}

func TestLanSegmentAdmit(t *testing.T) {
	seg := LanSegment{Interface: "eth0", Subnet: netip.MustParsePrefix("192.168.1.0/24"),
		Gateway: netip.MustParseAddr("192.168.1.1"), Host: netip.MustParseAddr("192.168.1.252")}
	if err := seg.Admit(netip.MustParseAddr("192.168.1.240")); err != nil {
		t.Errorf("a free address on the LAN: %v", err)
	}
	for addr, want := range map[string]string{
		"192.168.2.240": "not on this server's network",
		"192.168.1.252": "this server's own address",
		"192.168.1.1":   "the router's address",
		"192.168.1.0":   "network's own address",
		"192.168.1.255": "broadcast address",
	} {
		if err := seg.Admit(netip.MustParseAddr(addr)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", addr, err, want)
		}
	}
}

func TestDefaultRoute(t *testing.T) {
	table := "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n" +
		"docker0\t000011AC\t00000000\t0001\t0\t0\t0\t0000FFFF\t0\t0\t0\n" +
		"ens18\t00000000\t0101A8C0\t0003\t0\t0\t100\t00000000\t0\t0\t0\n" +
		"ens18\t0001A8C0\t00000000\t0001\t0\t0\t100\t00FFFFFF\t0\t0\t0\n"
	iface, gw, err := defaultRoute(table)
	if err != nil || iface != "ens18" || gw.String() != "192.168.1.1" {
		t.Errorf("defaultRoute = %s %s %v, want ens18 192.168.1.1", iface, gw, err)
	}
	if _, _, err := defaultRoute("Iface\tDestination\n"); err == nil {
		t.Error("a table with no default route answered one")
	}
}

// What the services ask for is what must be approved — an acknowledgement
// in the spec is only the asking.
func TestLanAndDevicesNeedApproval(t *testing.T) {
	spec := lanSpec()
	e := &Engine{}
	need := map[store.Approval]bool{}
	for _, a := range e.requiredApprovals("homehub", spec) {
		need[a] = true
	}
	for _, want := range []store.Approval{
		{Kind: ApproveLan, Value: "192.168.1.240"},
		{Kind: ApproveDevice, Value: "/dev/serial/by-id/usb-Nabu_Casa_SkyConnect_v1.0_abc-if00-port0"},
	} {
		if !need[want] {
			t.Errorf("deploying needs no approval of %v", want)
		}
	}
	asked := specApprovals(spec)
	if len(asked) != 2 || asked[0].Kind != ApproveLan || asked[1].Kind != ApproveDevice {
		t.Errorf("specApprovals = %v", asked)
	}
	moved := lanSpec()
	moved.Processes[1].Lan.Address = "192.168.1.241"
	moved.AcknowledgeLanAccess = []string{"192.168.1.241"}
	if SameAccessAs(spec, moved) {
		t.Error("a revision on another LAN address reads as the same access")
	}
}

func TestReviewShowsLanAndDevices(t *testing.T) {
	r := BuildReview("homehub", lanSpec())
	if len(r.Lan) != 1 || r.Lan[0] != "adapters at 192.168.1.240" {
		t.Errorf("review lan = %v", r.Lan)
	}
	if len(r.Devices) != 1 || !strings.HasPrefix(r.Devices[0], "zigbee: /dev/serial/by-id/") {
		t.Errorf("review devices = %v", r.Devices)
	}
	joined := strings.Join(r.Warnings, "\n")
	if !strings.Contains(joined, "joins your home network at 192.168.1.240") || !strings.Contains(joined, "is handed the device") {
		t.Errorf("warnings = %v", r.Warnings)
	}
}

// An address is one service's on the whole machine, and has to be on the
// LAN this machine is on; both are refused before Docker is asked anything.
func TestPrepareLanRefusals(t *testing.T) {
	seg := LanSegment{Interface: "eth0", Subnet: netip.MustParsePrefix("192.168.1.0/24"),
		Gateway: netip.MustParseAddr("192.168.1.1"), Host: netip.MustParseAddr("192.168.1.252")}
	e := &Engine{LanSegment: func() (LanSegment, error) { return seg, nil }}
	spec := lanSpec()
	other := lanSpec()
	_, err := e.prepareLan(t.Context(), "homehub", spec, map[string]*AppSpec{"homehub": spec, "matter": other})
	if err == nil || !strings.Contains(err.Error(), "which matter (adapters) already holds") {
		t.Errorf("err = %v, want the address refused as taken", err)
	}
	elsewhere := lanSpec()
	elsewhere.Processes[1].Lan.Address = "10.0.0.9"
	_, err = e.prepareLan(t.Context(), "homehub", elsewhere, map[string]*AppSpec{"homehub": elsewhere})
	if err == nil || !strings.Contains(err.Error(), "not on this server's network") {
		t.Errorf("err = %v, want an address off the LAN refused", err)
	}
	e.LanSegment = func() (LanSegment, error) { return LanSegment{}, errors.New("this server has no default route") }
	if _, err := e.prepareLan(t.Context(), "homehub", spec, map[string]*AppSpec{"homehub": spec}); err == nil || !strings.Contains(err.Error(), "can't find") {
		t.Errorf("err = %v, want the missing LAN reported", err)
	}
	// An app that asks for nothing is asked nothing.
	if _, err := (&Engine{}).prepareLan(t.Context(), "plain", &AppSpec{}, nil); err != nil {
		t.Errorf("an app with no LAN use: %v", err)
	}
}
