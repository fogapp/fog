package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"gitea.lan/matthew/fog/internal/homedns"
)

// Settings › Network › DNS over the API: the config is saved and
// validated, a name can be looked up through fog's pipeline before the
// server is ever switched on, and none of it is open to a stranger.
func TestDNSSettings(t *testing.T) {
	srv, h := newTestServer(t)
	if w := do(t, h, "GET", "/api/dns", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/dns with no session: %d", w.Code)
	}
	setup := do(t, h, "POST", "/api/setup", `{"username":"admin","password":"correct horse battery","baseDomain":"home.example.com"}`)
	if setup.Code != http.StatusOK {
		t.Fatalf("setup: %d %s", setup.Code, setup.Body)
	}
	c := withCookie(sessionCookie(t, setup))
	srv.homeDNS.Domain = func() string { return "home.example.com" }
	srv.homeDNS.LANIP = func() string { return "192.168.1.50" }
	srv.homeDNS.Offline = func() bool { return true } // no upstream in a test
	srv.homeDNS.Listen = "127.0.0.1:0"

	var view dnsView
	w := do(t, h, "GET", "/api/dns", "", c)
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &view) != nil {
		t.Fatalf("GET /api/dns: %d %s", w.Code, w.Body)
	}
	// The page maps over every list in the answer: before anything is
	// saved they are empty, never null.
	if strings.Contains(w.Body.String(), "null") {
		t.Fatalf("the default view has a null in it: %s", w.Body)
	}
	if view.Config.Enabled || len(view.Config.Upstreams) == 0 || len(view.Config.Blocklists) != 1 || view.Status.Listening != "" {
		t.Fatalf("the default view: %+v", view)
	}

	if w := do(t, h, "PUT", "/api/dns", `{"enabled":true,"rewrites":[{"name":"nas.lan","answer":"not an address"}]}`, c); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "IP address") {
		t.Fatalf("a bad rewrite: %d %s", w.Code, w.Body)
	}
	if saved := homedns.Load(srv.store); saved.Enabled {
		t.Fatal("a refused config was saved")
	}

	w = do(t, h, "PUT", "/api/dns", `{"enabled":true,"blocklists":[],"rewrites":[{"name":"NAS.lan","answer":"192.168.1.20"}],"rules":["||ads.example^"]}`, c)
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &view) != nil {
		t.Fatalf("PUT /api/dns: %d %s", w.Code, w.Body)
	}
	t.Cleanup(func() {
		off := homedns.Load(srv.store)
		off.Enabled = false
		homedns.Save(srv.store, off)
		srv.homeDNS.Apply(t.Context())
	})
	if !view.Config.Enabled || view.Config.Rewrites[0].Name != "nas.lan" || view.Status.Listening != "127.0.0.1" || view.Status.Error != "" {
		t.Fatalf("after enabling: %+v", view)
	}

	var look dnsLookup
	for name, want := range map[string]string{
		"photos.home.example.com": homedns.ResultFog,
		"nas.lan":                 homedns.ResultRewrite,
		"cdn.ads.example":         homedns.ResultBlocked,
	} {
		w = do(t, h, "POST", "/api/dns/lookup", `{"name":"`+name+`"}`, c)
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &look) != nil || look.Fog.Result != want || len(look.Fog.Answers) != 1 {
			t.Errorf("lookup %s: %d %s", name, w.Code, w.Body)
		}
	}
	if w := do(t, h, "POST", "/api/dns/lookup", `{"name":"not a name"}`, c); w.Code != http.StatusBadRequest {
		t.Errorf("lookup of a non-name: %d", w.Code)
	}
	if w := do(t, h, "GET", "/api/dns/queries?limit=5", "", c); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"queries":[`) {
		t.Errorf("queries: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "POST", "/api/dns/import/adguard", `{"url":"nonsense"}`, c); w.Code != http.StatusBadRequest {
		t.Errorf("import from a non-address: %d %s", w.Code, w.Body)
	}
}
