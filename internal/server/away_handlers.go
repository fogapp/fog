// Away access: which road a visit came by, and whether the tunnel answers.
//
// fog has three ways in from outside the house — a forwarded port, the
// operator's tailnet, a Cloudflare Tunnel — and the one honest test of any
// of them is a request that travelled it. The beacon (domain_handlers.go)
// is that request's landing place; here fogd works out which road each
// visit took, keeps the last sighting on each, and — for the tunnel, the
// one road fogd can travel itself — sends a request out to Cloudflare and
// watches it come back.
package server

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"gitea.lan/matthew/fog/internal/proxy"
	"gitea.lan/matthew/fog/internal/store"
	"gitea.lan/matthew/fog/internal/tunnel"
	"gitea.lan/matthew/fog/internal/wan"
)

// The roads a beacon visit can arrive by.
const (
	roadInternet  = "internet"   // a public address, straight to :443: the forwarded port
	roadLAN       = "lan"        // a device at home
	roadTailnet   = "tailnet"    // a device on the operator's tailnet, as itself
	roadTunnel    = "tunnel"     // the Cloudflare Tunnel, through Caddy's tunnel socket
	roadTunnel443 = "tunnel-443" // the Cloudflare Tunnel, pointed at :443
	// roadHost is a visit from one of this machine's own addresses with
	// nothing to say who is behind it: something on the host, or a tailnet
	// device whose address the host rewrote on the way in. fog signs no one
	// in from there (fromContainerNet).
	roadHost = "host"
)

// settingAwaySeen holds the last sighting on each road but the first two,
// which the DNS keeper records as its own proof (dnssync.RecordBeacon).
const settingAwaySeen = "away_seen"

// tailnets are the addresses Tailscale gives its devices.
var tailnets = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("fd7a:115c:a1e0::/48"),
}

type awaySighting struct {
	At time.Time `json:"at"`
	IP string    `json:"ip"`
}

// awayStatus is what the Away access page needs beyond each method's own
// status: the link to open from outside, and what has arrived by it.
type awayStatus struct {
	// BeaconURL is empty until fog has a domain.
	BeaconURL string        `json:"beaconUrl,omitempty"`
	Tailnet   *awaySighting `json:"tailnet,omitempty"`
	Tunnel    *awaySighting `json:"tunnel,omitempty"`
	Tunnel443 *awaySighting `json:"tunnel443,omitempty"`
	Host      *awaySighting `json:"host,omitempty"`
}

var awaySeenMu sync.Mutex

func (s *Server) awaySeen() awayStatus {
	var st awayStatus
	if raw, _ := s.store.GetSetting(settingAwaySeen); raw != "" {
		json.Unmarshal([]byte(raw), &st)
	}
	st.BeaconURL = ""
	return st
}

// beaconRoad says which road a request reached fogd by. Caddy's word on
// the listener and the client is believed only with the proxy secret
// (dropUnprovenForwarding).
func (s *Server) beaconRoad(r *http.Request) (road, ip string) {
	ip = s.clientIP(r)
	if r.Header.Get(proxy.HeaderVia) == proxy.ViaTunnel {
		return roadTunnel, ip
	}
	a, ok := parseClientAddr(ip)
	if !ok {
		return roadLAN, ip
	}
	if s.signinLimits().isHostAddr(net.IP(a.AsSlice())) || s.fromContainerNet(r) {
		if cf := r.Header.Get("Cf-Connecting-Ip"); cf != "" {
			return roadTunnel443, ip
		}
		return roadHost, ip
	}
	for _, p := range tailnets {
		if p.Contains(a) {
			return roadTailnet, ip
		}
	}
	if wan.Classify(a.String()) == wan.KindPublic {
		return roadInternet, ip
	}
	return roadLAN, ip
}

// recordRoad keeps a beacon visit as the last sighting on its road.
func (s *Server) recordRoad(road, ip string) {
	seen := &awaySighting{At: time.Now().UTC().Truncate(time.Second), IP: ip}
	awaySeenMu.Lock()
	defer awaySeenMu.Unlock()
	st := s.awaySeen()
	switch road {
	case roadTailnet:
		st.Tailnet = seen
	case roadTunnel:
		st.Tunnel = seen
	case roadTunnel443:
		st.Tunnel443 = seen
	case roadHost:
		st.Host = seen
	default:
		return
	}
	if raw, err := json.Marshal(st); err == nil {
		s.store.SetSetting(settingAwaySeen, string(raw))
	}
	s.store.Audit("system", "away.beacon", ip, road)
}

// beaconWords is what the visitor is told: the road, and whether it is one
// fog will sign them in on.
func beaconWords(road string) (ok bool, where string) {
	switch road {
	case roadInternet:
		return true, "from outside your home network"
	case roadTailnet:
		return true, "over Tailscale"
	case roadTunnel:
		return true, "through your Cloudflare Tunnel"
	case roadTunnel443:
		return false, "through your Cloudflare Tunnel, but on port 443, where fog can't tell one visitor from another and signs nobody in. Point the tunnel at fog's socket: Settings › Network › Away access shows how"
	case roadHost:
		return false, "from the server's own address, so fog can't tell whose device this is and won't sign it in. If you came over Tailscale, it is hiding your device's address from fog"
	}
	return true, "from inside your home network — turn Wi-Fi off and open this link again to test from outside"
}

func (s *Server) handleAwayStatus(w http.ResponseWriter, r *http.Request) {
	st := s.awaySeen()
	if url, err := s.keeper().BeaconURL(); err == nil {
		st.BeaconURL = url
	}
	writeJSON(w, http.StatusOK, st)
}

// ---- the tunnel, tested from here ----

// tunnelTestResult is one of the tunnel's hostnames, asked for from the
// internet's side.
type tunnelTestResult struct {
	Hostname string `json:"hostname"`
	Service  string `json:"service"`
	Points   string `json:"points" ts:"\"proxy\" | \"port443\" | \"elsewhere\""`
	// Address is what public DNS answers for the name.
	Address string `json:"address,omitempty"`
	// Status is the HTTP status that came back, 0 when nothing did.
	Status int `json:"status,omitempty"`
	// Road is how the request reached fogd, for the hostname fog itself
	// answers: proof of the whole path, not only of an answer.
	Road string `json:"road,omitempty"`
	OK   bool   `json:"ok"`
	// Problem is what is wrong, in a sentence, when OK is false.
	Problem string `json:"problem,omitempty"`
}

type tunnelTest struct {
	At      time.Time          `json:"at"`
	Results []tunnelTestResult `json:"results"`
}

// maxTunnelTestHosts bounds one test: a tunnel with more hostnames than
// this is tested on its first ones.
const maxTunnelTestHosts = 32

// handleTunnelTest asks for every hostname the tunnel carries the way a
// phone on cellular would — the address public DNS gives, Cloudflare's
// edge, the tunnel, Caddy — and says what came back. For fog's own
// hostname the request lands on the beacon, which names the road it
// arrived by.
func (s *Server) handleTunnelTest(w http.ResponseWriter, r *http.Request) {
	st := s.tunnel.Status()
	if !st.Running {
		badRequest(w, "the tunnel isn't running")
		return
	}
	live, ok := s.tunnel.Live(r.Context(), s.tunnelService())
	if !ok || !live.ConfigKnown {
		badRequest(w, "the connector didn't answer; give it a few seconds after starting and try again")
		return
	}
	if len(live.Hostnames) == 0 {
		badRequest(w, "the tunnel has no public hostnames yet")
		return
	}
	hosts := live.Hostnames
	if len(hosts) > maxTunnelTestHosts {
		hosts = hosts[:maxTunnelTestHosts]
	}
	domain, _ := s.store.GetSetting(store.SettingBaseDomain)
	beacon := ""
	if url, err := s.keeper().BeaconURL(); err == nil && domain != "" {
		beacon = strings.TrimPrefix(url, "https://fog."+domain)
	}
	own := map[string]bool{}
	if ks := s.keeper().Status(); ks.PublicIP != "" {
		own[ks.PublicIP] = true
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	out := tunnelTest{At: time.Now().UTC().Truncate(time.Second), Results: make([]tunnelTestResult, len(hosts))}
	var wg sync.WaitGroup
	for i, h := range hosts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			path := "/"
			if beacon != "" && h.Hostname == "fog."+domain {
				path = beacon
			}
			out.Results[i] = testTunnelHost(ctx, h, path, own)
		}()
	}
	wg.Wait()
	s.audit(r, "tunnel.test", "", nil)
	writeJSON(w, http.StatusOK, out)
}

// publicResolvers answer for the name as the internet sees it. The
// machine's own resolver may be fog's (internal/homedns), which answers
// the household's names with LAN addresses.
var publicResolvers = []string{"1.1.1.1:53", "8.8.8.8:53"}

func resolvePublic(ctx context.Context, host string) (string, error) {
	var last error
	for _, server := range publicResolvers {
		res := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, network, server)
		}}
		c, cancel := context.WithTimeout(ctx, 4*time.Second)
		ips, err := res.LookupIP(c, "ip4", host)
		cancel()
		if err == nil && len(ips) > 0 {
			return ips[0].String(), nil
		}
		if err == nil {
			err = errors.New("no address")
		}
		last = err
	}
	return "", last
}

func testTunnelHost(ctx context.Context, h tunnel.Hostname, path string, own map[string]bool) tunnelTestResult {
	res := tunnelTestResult{Hostname: h.Hostname, Service: h.Service, Points: h.Points}
	if strings.Contains(h.Hostname, "*") {
		res.Problem = "A wildcard hostname: fog keeps *.<domain> for itself, and can't test this one by name."
		return res
	}
	addr, err := resolvePublic(ctx, h.Hostname)
	if err != nil {
		res.Problem = "Public DNS has no address for this name yet. Cloudflare adds the record when the hostname is saved; it can take a minute."
		return res
	}
	res.Address = addr
	if wan.Classify(addr) != wan.KindPublic || own[addr] {
		res.Problem = fmt.Sprintf("Public DNS sends this name to %s, not to Cloudflare, so it doesn't travel the tunnel. Its DNS record should be the proxied CNAME Cloudflare makes for a tunnel hostname.", addr)
		return res
	}
	client := &http.Client{
		Timeout: 10 * time.Second,
		// The address public DNS gave, whatever this machine's resolver says.
		Transport: &http.Transport{
			DisableKeepAlives: true,
			TLSClientConfig:   &tls.Config{ServerName: h.Hostname},
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, net.JoinHostPort(addr, "443"))
			},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+h.Hostname+path, nil)
	if err != nil {
		res.Problem = err.Error()
		return res
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "fog-tunnel-test")
	resp, err := client.Do(req)
	if err != nil {
		res.Problem = "No answer through Cloudflare: " + err.Error()
		return res
	}
	defer resp.Body.Close()
	res.Status = resp.StatusCode
	if resp.Header.Get("Cf-Ray") == "" {
		res.Problem = "Something answered, but not Cloudflare: this name doesn't travel the tunnel."
		return res
	}
	if path != "/" && resp.StatusCode == http.StatusOK {
		var b struct {
			Road string `json:"road"`
		}
		json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 4096)).Decode(&b)
		res.Road = b.Road
	}
	switch {
	case h.Points == "port443" || res.Road == roadTunnel443:
		res.Problem = "It answers, but the tunnel sends it to fog's proxy on port 443. Every visitor looks like this machine there, and fog signs none of them in."
	case resp.StatusCode >= 500:
		res.Problem = fmt.Sprintf("Cloudflare answered %d: the tunnel couldn't reach %s.", resp.StatusCode, h.Service)
	case res.Road != "" && res.Road != roadTunnel:
		res.Problem = "It answers, but the request didn't come back through the tunnel."
	default:
		res.OK = true
	}
	return res
}
