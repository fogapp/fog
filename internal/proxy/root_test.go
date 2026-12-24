package proxy

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitea.lan/matthew/fog/internal/store"
	"gitea.lan/matthew/fog/internal/store/storetest"
)

func rootStore(t *testing.T) (*store.Store, func(name, spec string)) {
	t.Helper()
	st, err := storetest.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st, func(name, spec string) {
		a, err := st.CreateApp(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.CreateRevision(a.ID, spec, "", "t"); err != nil {
			t.Fatal(err)
		}
	}
}

func rootOf(routes []route, domain string) *route {
	for i := range routes {
		if routes[i].Host == domain {
			return &routes[i]
		}
	}
	return nil
}

// The domain sends people on to the chosen app's own address — its first
// route, as served — and proxies nothing. With no app chosen it is no
// route at all.
func TestRootRouteRedirectsToTheAppsAddress(t *testing.T) {
	st, put := rootStore(t)
	put("stream", `{"source":{"type":"image","image":"x"},"routes":[{"port":80,"lanOnly":true},{"host":"tv","port":81}]}`)
	p := &Proxy{Store: st, FogUpstream: "fogd:8080"}

	routes, err := p.collectRoutes("home.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if r := rootOf(routes, "home.example.com"); r != nil {
		t.Fatalf("no app chosen, yet the domain has a route: %+v", r)
	}

	if err := st.SetSetting(store.SettingRootApp, "stream"); err != nil {
		t.Fatal(err)
	}
	routes, err = p.collectRoutes("home.example.com")
	if err != nil {
		t.Fatal(err)
	}
	r := rootOf(routes, "home.example.com")
	if r == nil || r.Redirect != "stream.home.example.com" || r.Upstream != "" || !r.LanOnly {
		t.Fatalf("root route = %+v, want a LAN-only redirect to stream.home.example.com", r)
	}
	to, why, err := p.RootRedirect()
	if err != nil || to != "" || why != "" {
		// No base domain is stored in this test.
		t.Fatalf("RootRedirect without a domain = %q, %q, %v", to, why, err)
	}
	if err := st.SetSetting(store.SettingBaseDomain, "home.example.com"); err != nil {
		t.Fatal(err)
	}
	if to, why, err := p.RootRedirect(); err != nil || to != "stream.home.example.com" || why != "" {
		t.Fatalf("RootRedirect = %q, %q, %v", to, why, err)
	}
}

// The redirect is a 302 — a browser keeps a 301 for good, and the domain
// may lead elsewhere tomorrow — keeping path and query. On the tunnel the
// visitor is on https whatever the socket speaks.
func TestRootRouteCaddyfile(t *testing.T) {
	p := &Proxy{FogUpstream: "fogd:8080", tunnelOn: true}
	routes := []route{
		{Host: "fog.home.example.com", Upstream: "fogd:8080", Fog: true},
		{Host: "home.example.com", App: "stream", Redirect: "stream.home.example.com"},
		{Host: "stream.home.example.com", App: "stream", Upstream: "stream.fog-app:80"},
	}
	for _, dns := range []bool{true, false} {
		cfg := p.caddyfile("home.example.com", routes, dns, "")
		if !strings.Contains(cfg, "redir {scheme}://stream.home.example.com{uri} 302") {
			t.Errorf("dns=%v: no edge redirect:\n%s", dns, cfg)
		}
		if !strings.Contains(cfg, "redir https://stream.home.example.com{uri} 302") {
			t.Errorf("dns=%v: no tunnel redirect:\n%s", dns, cfg)
		}
		if strings.Contains(cfg, " 301") || strings.Contains(cfg, "permanent") {
			t.Errorf("dns=%v: a permanent redirect:\n%s", dns, cfg)
		}
		if !dns && !strings.Contains(cfg, "http://home.example.com {") {
			t.Errorf("no plain-http block for the domain:\n%s", cfg)
		}
	}
}

// The domain redirects nowhere, and says why, when the app is gone, held,
// or routeless; and an app whose own route is the domain keeps it.
func TestRootRouteLeftOut(t *testing.T) {
	st, put := rootStore(t)
	if err := st.SetSetting(store.SettingBaseDomain, "home.example.com"); err != nil {
		t.Fatal(err)
	}
	put("worker", `{"source":{"type":"image","image":"x"}}`)
	p := &Proxy{Store: st, FogUpstream: "fogd:8080"}

	for _, name := range []string{"gone", "worker"} {
		if err := st.SetSetting(store.SettingRootApp, name); err != nil {
			t.Fatal(err)
		}
		routes, err := p.collectRoutes("home.example.com")
		if err != nil {
			t.Fatal(err)
		}
		if r := rootOf(routes, "home.example.com"); r != nil {
			t.Errorf("%s: domain routed: %+v", name, r)
		}
		if to, why, _ := p.RootRedirect(); to != "" || !strings.Contains(why, name) {
			t.Errorf("%s: RootRedirect = %q, %q", name, to, why)
		}
	}

	put("site", `{"source":{"type":"image","image":"x"},"routes":[{"host":"home.example.com","port":80}]}`)
	put("stream", `{"source":{"type":"image","image":"x"},"routes":[{"port":80}]}`)
	if err := st.SetSetting(store.SettingRootApp, "stream"); err != nil {
		t.Fatal(err)
	}
	routes, err := p.collectRoutes("home.example.com")
	if err != nil {
		t.Fatal(err)
	}
	r := rootOf(routes, "home.example.com")
	if r == nil || r.Redirect != "" || r.App != "site" {
		t.Fatalf("domain route = %+v, want site's own", r)
	}
	if to, why, _ := p.RootRedirect(); to != "" || !strings.Contains(why, "site's own address") {
		t.Errorf("RootRedirect = %q, %q", to, why)
	}
}

// Real Caddy takes the domain's route, and answers it with a 302 to the
// app's address that keeps the path and query, proxying nothing.
func TestLiveCaddyRedirectsTheDomain(t *testing.T) {
	if testing.Short() {
		t.Skip("live docker test")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not installed")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	docker := func(args ...string) (string, error) {
		out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	if _, err := docker("info"); err != nil {
		t.Skip("docker not reachable")
	}
	if _, err := docker("image", "inspect", liveCaddyImage); err != nil {
		if out, err := docker("pull", liveCaddyImage); err != nil {
			t.Skipf("cannot pull %s: %s", liveCaddyImage, out)
		}
	}
	p := &Proxy{FogUpstream: "localhost:9001"}
	cfg := "{\n\tauto_https off\n\tadmin localhost:2019\n}\n" + p.caddyfile("home.test", []route{
		{Host: "fog.home.test", Upstream: p.FogUpstream, Fog: true},
		{Host: "home.test", App: "stream", Redirect: "stream.home.test"},
		{Host: "stream.home.test", App: "stream", Upstream: "localhost:9000"},
	}, false, "")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Caddyfile"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	id, err := docker("create", "-p", "127.0.0.1::80", liveCaddyImage)
	if err != nil {
		t.Fatalf("docker create: %s", id)
	}
	t.Cleanup(func() { exec.Command("docker", "rm", "-f", id).Run() })
	if out, err := docker("cp", filepath.Join(dir, "Caddyfile"), id+":/etc/caddy/Caddyfile"); err != nil {
		t.Fatalf("docker cp: %s", out)
	}
	if out, err := docker("start", id); err != nil {
		t.Fatalf("docker start: %s", out)
	}
	hostPort, err := docker("port", id, "80/tcp")
	if err != nil {
		t.Fatalf("docker port: %s", hostPort)
	}
	hostPort = strings.Split(hostPort, "\n")[0]
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var last error
	for range 50 {
		req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+hostPort+"/watch/42?t=90", nil)
		req.Host = "home.test"
		resp, err := client.Do(req)
		if err != nil {
			last = err
			time.Sleep(100 * time.Millisecond)
			continue
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "http://stream.home.test/watch/42?t=90" {
			logs, _ := docker("logs", id)
			t.Fatalf("status %d, Location %q\n%s", resp.StatusCode, resp.Header.Get("Location"), logs)
		}
		return
	}
	logs, _ := docker("logs", id)
	t.Fatalf("no answer: %v\n%s", last, logs)
}
