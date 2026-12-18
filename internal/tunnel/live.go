package tunnel

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// What cloudflared says about itself. The tunnel's public hostnames live in
// Cloudflare's dashboard, and fog holds no token that can read them there —
// but the connector is handed them, and answers for them on its metrics
// listener: /ready counts its connections to Cloudflare's edge, /config is
// the ingress rules it is serving. fogd starts cloudflared with that
// listener on a loopback port of its own choosing (command), so the page
// can say which hostnames the tunnel carries and where each one points
// without the operator reading it off a dashboard.

// Hostname is one public hostname of the tunnel, as cloudflared holds it.
type Hostname struct {
	Hostname string `json:"hostname"`
	// Service is where cloudflared sends it: "unix:/…/caddy.sock",
	// "https://localhost:443", "http://localhost:20012".
	Service string `json:"service"`
	// Points is Service judged against fog's tunnel socket: "proxy" (the
	// socket: every visitor is their own, sign-in works), "port443" (fog's
	// proxy by its port: every visitor looks like this machine, and fog
	// signs none of them in), or "elsewhere" (not fog's proxy at all — an
	// app's direct port, another machine).
	Points string `json:"points" ts:"\"proxy\" | \"port443\" | \"elsewhere\""`
}

// Live is cloudflared's own account of the tunnel, read just now.
type Live struct {
	// Connections is how many connections to Cloudflare's edge are up. A
	// running process with none carries nothing.
	Connections int `json:"connections"`
	// ConfigKnown says Hostnames is a reading: an empty list then means the
	// tunnel has no public hostnames, not that fogd couldn't ask.
	ConfigKnown bool       `json:"configKnown"`
	Hostnames   []Hostname `json:"hostnames,omitempty"`
}

// liveTTL is how long one reading answers every open tab's poll.
const liveTTL = 5 * time.Second

var liveClient = &http.Client{Timeout: 2 * time.Second}

// pickMetricsAddr finds a loopback port for cloudflared's metrics listener.
// cloudflared's own defaults (20241–20245) sit inside the window fog hands
// out to apps as direct ports, so fogd names one the kernel says is free.
func pickMetricsAddr() string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return ""
	}
	addr := l.Addr().String()
	l.Close()
	return addr
}

// Live asks the running connector, at most once per liveTTL. ok is false
// when there is nothing to ask or it didn't answer.
func (m *Manager) Live(ctx context.Context, service string) (Live, bool) {
	m.liveMu.Lock()
	defer m.liveMu.Unlock()
	addr := m.metricsAddr
	if addr == "" {
		return Live{}, false
	}
	if m.live != nil && m.liveFor == addr+service && time.Since(m.liveAt) < liveTTL {
		return *m.live, true
	}
	live, ok := readLive(ctx, "http://"+addr, service)
	if !ok {
		m.live = nil
		return Live{}, false
	}
	m.live, m.liveAt, m.liveFor = &live, time.Now(), addr+service
	return live, true
}

func readLive(ctx context.Context, base, service string) (Live, bool) {
	var ready struct {
		ReadyConnections int `json:"readyConnections"`
	}
	// /ready answers 503 with the same body while no connection is up.
	if !getJSON(ctx, base+"/ready", &ready) {
		return Live{}, false
	}
	live := Live{Connections: ready.ReadyConnections}
	var cfg struct {
		Config struct {
			Ingress []struct {
				Hostname string          `json:"hostname"`
				Service  json.RawMessage `json:"service"`
			} `json:"ingress"`
		} `json:"config"`
	}
	if getJSON(ctx, base+"/config", &cfg) {
		live.ConfigKnown = true
		for _, rule := range cfg.Config.Ingress {
			// The rule with no hostname is the catch-all every tunnel ends
			// with (http_status:404).
			if rule.Hostname == "" {
				continue
			}
			var svc string
			if json.Unmarshal(rule.Service, &svc) != nil {
				svc = strings.Trim(string(rule.Service), `"`)
			}
			live.Hostnames = append(live.Hostnames, Hostname{
				Hostname: rule.Hostname, Service: svc, Points: Judge(svc, service),
			})
		}
	}
	return live, true
}

func getJSON(ctx context.Context, u string, into any) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return false
	}
	resp, err := liveClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(into) == nil
}

// Judge says where a tunnel hostname's service points, against want — fog's
// tunnel socket ("unix:/…/caddy.sock").
func Judge(service, want string) string {
	if want != "" && service == want {
		return "proxy"
	}
	u, err := url.Parse(service)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "elsewhere"
	}
	port := u.Port()
	if port == "" && u.Scheme == "https" {
		port = "443"
	}
	if port == "" {
		port = "80"
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1", "host.docker.internal":
		if port == "443" || port == "80" {
			return "port443"
		}
	}
	return "elsewhere"
}
