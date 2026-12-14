package homedns

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"

	"gitea.lan/matthew/fog/internal/store"
	"gitea.lan/matthew/fog/internal/store/storetest"
)

// upstreamStub is a resolver that answers every A question with one
// address and counts what it is asked.
type upstreamStub struct {
	addr  string
	asked atomic.Int32
	down  atomic.Bool
	srv   *dns.Server
}

func newUpstream(t *testing.T) *upstreamStub {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	u := &upstreamStub{addr: pc.LocalAddr().String()}
	u.srv = &dns.Server{PacketConn: pc, Handler: dns.HandlerFunc(func(w dns.ResponseWriter, r *dns.Msg) {
		u.asked.Add(1)
		if u.down.Load() {
			return // silence: the Internet is gone
		}
		m := new(dns.Msg)
		m.SetReply(r)
		if r.Question[0].Qtype == dns.TypeA {
			m.Answer = append(m.Answer, &dns.A{
				Hdr: dns.RR_Header{Name: r.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 300},
				A:   net.IPv4(93, 184, 216, 34),
			})
		}
		w.WriteMsg(m)
	})}
	go u.srv.ActivateAndServe()
	t.Cleanup(func() { u.srv.Shutdown() })
	return u
}

func newServer(t *testing.T, cfg Config) (*Server, *store.Store) {
	t.Helper()
	dir := t.TempDir()
	st, err := storetest.Open(filepath.Join(dir, "fog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := Save(st, cfg); err != nil {
		t.Fatal(err)
	}
	s := &Server{Store: st, DataDir: dir, Listen: "127.0.0.1:0",
		LANIP:  func() string { return "192.168.1.50" },
		Domain: func() string { return "home.example" },
	}
	s.Apply(context.Background())
	t.Cleanup(s.stop)
	return s, st
}

// ask resolves name through the pipeline and returns the addresses, the
// response code and how it was answered.
func ask(t *testing.T, s *Server, name string, qtype uint16) ([]string, int, Query) {
	t.Helper()
	req := new(dns.Msg)
	req.SetQuestion(dns.Fqdn(name), qtype)
	resp, q := s.Answer(context.Background(), req, "192.168.1.7")
	if resp == nil {
		t.Fatalf("%s: no response", name)
	}
	var out []string
	for _, rr := range resp.Answer {
		switch v := rr.(type) {
		case *dns.A:
			out = append(out, v.A.String())
		case *dns.AAAA:
			out = append(out, v.AAAA.String())
		}
	}
	return out, resp.Rcode, q
}

func TestPipeline(t *testing.T) {
	up := newUpstream(t)
	offline := false
	s, _ := newServer(t, Config{
		Enabled:   true,
		Upstreams: []string{up.addr},
		Rewrites: []Rewrite{
			{Name: "nas.lan", Answer: "192.168.1.20"},
			{Name: "*.lab.example", Answer: "10.0.0.1"},
			{Name: "*.deep.lab.example", Answer: "10.0.0.2"},
			{Name: "exact.lab.example", Answer: "10.0.0.3"},
			{Name: "exact.lab.example", Answer: "fd00::3"},
		},
		Rules: []string{"||ads.example^", "||tracker.test^", "@@||good.ads.example^"},
	})
	s.Offline = func() bool { return offline }

	for _, tc := range []struct {
		name   string
		qtype  uint16
		want   string
		result string
	}{
		// The household's own names, to the LAN address, whatever is under them.
		{"home.example", dns.TypeA, "192.168.1.50", ResultFog},
		{"photos.home.example", dns.TypeA, "192.168.1.50", ResultFog},
		{"a.b.home.example", dns.TypeA, "192.168.1.50", ResultFog},
		{"Photos.Home.Example", dns.TypeA, "192.168.1.50", ResultFog},
		{"photos.home.example", dns.TypeAAAA, "", ResultFog},
		// Rewrites: exact over wildcard, longer wildcard over shorter.
		{"nas.lan", dns.TypeA, "192.168.1.20", ResultRewrite},
		{"x.lab.example", dns.TypeA, "10.0.0.1", ResultRewrite},
		{"x.deep.lab.example", dns.TypeA, "10.0.0.2", ResultRewrite},
		{"exact.lab.example", dns.TypeA, "10.0.0.3", ResultRewrite},
		{"exact.lab.example", dns.TypeAAAA, "fd00::3", ResultRewrite},
		// Blocking, and the allow rule through it.
		{"ads.example", dns.TypeA, "0.0.0.0", ResultBlocked},
		{"cdn.ads.example", dns.TypeA, "0.0.0.0", ResultBlocked},
		{"ads.example", dns.TypeAAAA, "::", ResultBlocked},
		{"good.ads.example", dns.TypeA, "93.184.216.34", ResultForwarded},
		// Everything else goes upstream, once.
		{"example.org", dns.TypeA, "93.184.216.34", ResultForwarded},
		{"example.org", dns.TypeA, "93.184.216.34", ResultCached},
	} {
		got, rc, q := ask(t, s, tc.name, tc.qtype)
		if rc != dns.RcodeSuccess || strings.Join(got, ",") != tc.want || q.Result != tc.result {
			t.Errorf("%s %s: %v rcode %d via %s; want %q via %s", tc.name, dns.TypeToString[tc.qtype], got, rc, q.Result, tc.want, tc.result)
		}
	}
	if _, _, q := ask(t, s, "ads.example", dns.TypeA); q.Rule != "||ads.example^" || q.List != "Your rules" {
		t.Errorf("a blocked query does not say what blocked it: %+v", q)
	}

	// Home-only names never reach the public upstream.
	before := up.asked.Load()
	for _, name := range []string{"printer", "tv.local", "1.1.168.192.in-addr.arpa"} {
		qtype := uint16(dns.TypeA)
		if strings.HasSuffix(name, ".arpa") {
			qtype = dns.TypePTR
		}
		if _, rc, q := ask(t, s, name, qtype); rc != dns.RcodeNameError || q.Result != ResultLocal {
			t.Errorf("%s: rcode %d via %s, want no-such-name answered locally", name, rc, q.Result)
		}
	}
	if up.asked.Load() != before {
		t.Error("a home-only name was sent to the public upstream")
	}

	// The Internet goes. What the house needs still answers; a name looked
	// up before is answered from what was learned; a new one fails at
	// once, without waiting on an upstream that cannot answer.
	offline = true
	up.down.Store(true)
	before = up.asked.Load()
	s.cache.mu.Lock()
	for k, e := range s.cache.m { // age the cache past its TTL
		e.expires = time.Now().Add(-time.Minute)
		s.cache.m[k] = e
	}
	s.cache.mu.Unlock()
	if got, _, q := ask(t, s, "photos.home.example", dns.TypeA); len(got) != 1 || q.Result != ResultFog {
		t.Errorf("offline, the household's names: %v via %s", got, q.Result)
	}
	if got, _, q := ask(t, s, "ads.example", dns.TypeA); len(got) != 1 || q.Result != ResultBlocked {
		t.Errorf("offline, blocking: %v via %s", got, q.Result)
	}
	if got, rc, q := ask(t, s, "example.org", dns.TypeA); rc != dns.RcodeSuccess || len(got) != 1 || q.Result != ResultStale {
		t.Errorf("offline, a name seen before: %v rcode %d via %s", got, rc, q.Result)
	}
	began := time.Now()
	if _, rc, q := ask(t, s, "never-seen.example", dns.TypeA); rc != dns.RcodeServerFailure || q.Result != ResultFailed {
		t.Errorf("offline, a new name: rcode %d via %s", rc, q.Result)
	}
	if took := time.Since(began); took > time.Second {
		t.Errorf("offline, a new name took %s: it must not wait on the upstream", took)
	}
	if up.asked.Load() != before {
		t.Error("the upstream was tried while offline")
	}
}

// Blocking pauses until a time, and comes back by itself.
func TestPause(t *testing.T) {
	s, st := newServer(t, Config{Enabled: true, Upstreams: []string{"127.0.0.1:1"}, Rules: []string{"||ads.example^"}})
	now := time.Date(2026, 11, 12, 12, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	s.Offline = func() bool { return true }
	cfg := Load(st)
	cfg.PausedUntil = now.Add(time.Hour).Format(time.RFC3339)
	Save(st, cfg)
	s.Apply(context.Background())
	if _, _, q := ask(t, s, "ads.example", dns.TypeA); q.Result == ResultBlocked || !s.Status().Paused {
		t.Fatalf("paused, yet blocked: %+v", q)
	}
	now = now.Add(2 * time.Hour)
	if _, _, q := ask(t, s, "ads.example", dns.TypeA); q.Result != ResultBlocked || s.Status().Paused {
		t.Fatalf("the pause did not end: %+v", q)
	}
}

// A subscribed list is fetched to disk, loaded, and names the list in the
// log; devices reach the server over UDP and TCP.
func TestListsAndListeners(t *testing.T) {
	served := "! Title: test list\n||blocked.test^\n0.0.0.0 hosts-style.test\n"
	lists := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(served)) }))
	defer lists.Close()
	s, _ := newServer(t, Config{Enabled: true, Upstreams: []string{"127.0.0.1:1"},
		Blocklists: []Blocklist{{Name: "Test list", URL: lists.URL + "/list.txt", Enabled: true}}})
	s.Offline = func() bool { return true }

	if _, _, q := ask(t, s, "blocked.test", dns.TypeA); q.Result == ResultBlocked {
		t.Fatal("blocked before the list was ever fetched")
	}
	s.RefreshLists(context.Background(), false)
	for _, name := range []string{"blocked.test", "sub.blocked.test", "hosts-style.test"} {
		if got, _, q := ask(t, s, name, dns.TypeA); q.Result != ResultBlocked || q.List != "Test list" || len(got) != 1 || got[0] != "0.0.0.0" {
			t.Errorf("%s: %v via %+v", name, got, q)
		}
	}
	st := s.Status()
	if len(st.Lists) != 1 || st.Lists[0].Rules != 2 || st.Lists[0].FetchedAt == "" || st.Lists[0].Error != "" {
		t.Fatalf("list status: %+v", st.Lists)
	}
	// Not due again for a day; a failing server must not cost the list.
	served = ""
	s.RefreshLists(context.Background(), true)
	if _, _, q := ask(t, s, "blocked.test", dns.TypeA); q.Result != ResultBlocked {
		t.Fatal("a failed refresh emptied the list")
	}
	if st := s.Status(); st.Lists[0].Error == "" {
		t.Fatal("a failed refresh was not reported")
	}

	addr := s.Addr()
	if addr == "" || st.Listening != "127.0.0.1" {
		t.Fatalf("not listening: %q, status %+v", addr, st)
	}
	for _, network := range []string{"udp", "tcp"} {
		c := &dns.Client{Net: network, Timeout: 2 * time.Second}
		req := new(dns.Msg)
		req.SetQuestion("photos.home.example.", dns.TypeA)
		resp, _, err := c.Exchange(req, addr)
		if err != nil || len(resp.Answer) != 1 || resp.Answer[0].(*dns.A).A.String() != "192.168.1.50" {
			t.Fatalf("%s query: %v %v", network, resp, err)
		}
	}
	if recent := s.Recent(10, false); len(recent) != 2 || recent[0].Client != "127.0.0.1" || recent[0].Name != "photos.home.example" {
		t.Fatalf("the queries devices made are not in the log: %+v", recent)
	}
	if blocked := s.Recent(10, true); len(blocked) != 0 {
		t.Fatalf("Recent(blocked) returned what was not blocked: %+v", blocked)
	}

	// Switched off, nothing listens.
	cfg := Load(s.Store)
	cfg.Enabled = false
	Save(s.Store, cfg)
	s.Apply(context.Background())
	if s.Addr() != "" || s.Status().Listening != "" {
		t.Fatal("still listening after being switched off")
	}
}

func TestConfigValidation(t *testing.T) {
	ok := Config{
		Upstreams:     []string{"9.9.9.9", "https://dns.quad9.net/dns-query", "tls://1.1.1.1", "[2620:fe::fe]:53"},
		LocalUpstream: "192.168.1.1",
		Rewrites:      []Rewrite{{Name: " NAS.lan. ", Answer: "192.168.1.20"}, {Name: "*.home.example", Answer: "fd00::1"}},
		Blocklists:    []Blocklist{{URL: "https://lists.example/a.txt"}},
	}.normalized()
	if err := ok.Validate(); err != nil {
		t.Fatalf("a good config refused: %v", err)
	}
	if ok.Rewrites[0].Name != "nas.lan" || ok.Blocklists[0].ID == "" || ok.Blocklists[0].Name == "" {
		t.Fatalf("not normalized: %+v", ok)
	}
	for name, bad := range map[string]Config{
		"an upstream that is a sentence": {Upstreams: []string{"use google please"}},
		"an ftp upstream":                {Upstreams: []string{"ftp://1.1.1.1"}},
		"a rewrite to a name":            {Rewrites: []Rewrite{{Name: "a.lan", Answer: "b.lan"}}},
		"a rewrite of nothing":           {Rewrites: []Rewrite{{Name: "*.", Answer: "1.2.3.4"}}},
		"a rewrite with a space":         {Rewrites: []Rewrite{{Name: "my nas.lan", Answer: "1.2.3.4"}}},
		"the same rewrite twice":         {Rewrites: []Rewrite{{Name: "a.lan", Answer: "1.2.3.4"}, {Name: "a.lan", Answer: "1.2.3.5"}}},
		"a blocklist that is a path":     {Blocklists: []Blocklist{{URL: "/etc/hosts"}}},
		"the same blocklist twice":       {Blocklists: []Blocklist{{URL: "https://l.example/a"}, {URL: "https://l.example/a"}}},
	} {
		if err := bad.normalized().Validate(); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if d := (Config{}).normalized(); len(d.Upstreams) != len(DefaultUpstreams) {
		t.Errorf("an empty upstream list did not fall back to the defaults: %v", d.Upstreams)
	}
}

// The LAN address is remembered. When the uplink goes the routing table
// may have no answer, and that is when the names matter most.
func TestLANAddressIsRemembered(t *testing.T) {
	s, _ := newServer(t, Config{Enabled: true, Upstreams: []string{"127.0.0.1:1"}})
	s.Offline = func() bool { return true }
	addr := s.Addr()
	s.LANIP = func() string { return "" } // no route to ask about
	s.Apply(context.Background())
	if s.Addr() != addr {
		t.Fatalf("lost the listener when the address could not be read: %q → %q", addr, s.Addr())
	}
	if got, _, q := ask(t, s, "photos.home.example", dns.TypeA); len(got) != 1 || got[0] != "192.168.1.50" || q.Result != ResultFog {
		t.Fatalf("the household's names stopped answering: %v via %s", got, q.Result)
	}
	// A new lease: the names follow the box.
	s.LANIP = func() string { return "192.168.1.77" }
	s.Apply(context.Background())
	if got, _, _ := ask(t, s, "photos.home.example", dns.TypeA); len(got) != 1 || got[0] != "192.168.1.77" {
		t.Fatalf("the names did not follow the new address: %v", got)
	}
}

// Moving from AdGuard Home: its rewrites, lists, rules and upstreams come
// across through its API; what cannot is named, not dropped silently; and
// nothing already in fog's config is overwritten.
func TestAdGuardImport(t *testing.T) {
	adguard := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "admin" || p != "secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/control/rewrite/list":
			w.Write([]byte(`[{"domain":"NAS.lan","answer":"192.168.1.20"},{"domain":"*.home.example","answer":"192.168.1.50"},{"domain":"alias.lan","answer":"nas.lan"},{"domain":"gitea.lan","answer":"192.168.1.98"}]`))
		case "/control/filtering/status":
			w.Write([]byte(`{"filters":[{"url":"https://adguardteam.github.io/AdGuardSDNSFilter/Filters/filter.txt","name":"AdGuard DNS filter","enabled":true},{"url":"https://lists.example/extra.txt","name":"Extra","enabled":false},{"url":"/opt/adguardhome/local.txt","name":"Local file","enabled":true}],"user_rules":["||ads.example^","! a comment","@@||ok.example^",""]}`))
		case "/control/dns_info":
			w.Write([]byte(`{"upstream_dns":["https://dns.quad9.net/dns-query","[/lan/]192.168.1.1","# note"]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer adguard.Close()

	if _, err := FetchAdGuard(context.Background(), adguard.URL, "admin", "wrong"); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("a wrong password: %v", err)
	}
	if _, err := FetchAdGuard(context.Background(), "192.168.1.11", "", ""); err == nil {
		t.Fatal("an address with no scheme was accepted")
	}
	imp, err := FetchAdGuard(context.Background(), adguard.URL, "admin", "secret")
	if err != nil {
		t.Fatal(err)
	}
	if len(imp.Rewrites) != 3 || imp.Rewrites[0] != (Rewrite{"nas.lan", "192.168.1.20"}) ||
		len(imp.Blocklists) != 2 || imp.Blocklists[1].Enabled ||
		len(imp.Rules) != 2 || len(imp.Upstreams) != 1 || len(imp.Skipped) != 3 {
		t.Fatalf("import: %+v", imp)
	}

	have := Default()
	have.Rewrites = []Rewrite{{Name: "nas.lan", Answer: "192.168.1.99"}} // the household's own choice stands
	merged := have.Merge(imp)
	if err := merged.Validate(); err != nil {
		t.Fatalf("the merged config does not validate: %v", err)
	}
	if len(merged.Rewrites) != 3 || merged.Rewrites[0].Answer != "192.168.1.99" {
		t.Errorf("rewrites after the merge: %+v", merged.Rewrites)
	}
	if len(merged.Blocklists) != 2 { // the default list is the same list AdGuard had
		t.Errorf("blocklists after the merge: %+v", merged.Blocklists)
	}
	if len(merged.Upstreams) != 1 || merged.Upstreams[0] != "https://dns.quad9.net/dns-query" {
		t.Errorf("upstreams after the merge: %v", merged.Upstreams)
	}
	// Chosen upstreams are not replaced by an import.
	have.Upstreams = []string{"9.9.9.9"}
	if got := have.Merge(imp).Upstreams; len(got) != 1 || got[0] != "9.9.9.9" {
		t.Errorf("an import replaced upstreams the household chose: %v", got)
	}
}

// The side-by-side check: what fog would answer, and what another server
// does, for the same name.
func TestLookupSideBySide(t *testing.T) {
	up := newUpstream(t)
	s, _ := newServer(t, Config{Upstreams: []string{up.addr}, Rules: []string{"||ads.example^"}}) // not even enabled
	if s.Addr() != "" {
		t.Fatal("a disabled server is listening")
	}
	if got := s.Lookup(context.Background(), "photos.home.example", dns.TypeA); got.Status != "ok" || got.Result != ResultFog || len(got.Answers) != 1 {
		t.Errorf("fog's own answer: %+v", got)
	}
	if got := s.Lookup(context.Background(), "ads.example", dns.TypeA); got.Result != ResultBlocked || got.Rule == "" {
		t.Errorf("a blocked name: %+v", got)
	}
	if got := LookupAt(context.Background(), up.addr, "example.org", dns.TypeA); got.Status != "ok" || len(got.Answers) != 1 || got.Answers[0] != "93.184.216.34" {
		t.Errorf("the other server's answer: %+v", got)
	}
	if got := LookupAt(context.Background(), "127.0.0.1:1", "example.org", dns.TypeA); got.Error == "" || got.Status != "no answer" {
		t.Errorf("a server that is not there: %+v", got)
	}
}

// The upstream forms Settings accepts each reach a resolver: plain DNS
// with the TCP retry for a cut answer, and DNS over HTTPS.
func TestUpstreamForms(t *testing.T) {
	up := newUpstream(t)
	for _, addr := range []string{up.addr, "udp://" + up.addr} {
		r, err := newResolver(addr)
		if err != nil {
			t.Fatalf("%s: %v", addr, err)
		}
		req := new(dns.Msg)
		req.SetQuestion("example.org.", dns.TypeA)
		resp, err := r.exchange(context.Background(), req)
		if err != nil || len(resp.Answer) != 1 {
			t.Fatalf("%s: %v %v", addr, resp, err)
		}
	}
	for addr, want := range map[string]string{"tls://1.1.1.1": "1.1.1.1:853", "tls://dns.example:8853": "dns.example:8853", "tcp://9.9.9.9": "9.9.9.9:53", "[2620:fe::fe]": "[2620:fe::fe]:53"} {
		r, err := newResolver(addr)
		if err != nil {
			t.Fatalf("%s: %v", addr, err)
		}
		if got := r.(*plainResolver).addr; got != want {
			t.Errorf("%s dials %s, want %s", addr, got, want)
		}
	}
	if _, err := newResolver("quic://1.1.1.1"); err == nil {
		t.Error("a protocol fog does not speak was accepted")
	}

	doh := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/dns-message" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		body := make([]byte, r.ContentLength)
		r.Body.Read(body)
		q := new(dns.Msg)
		if q.Unpack(body) != nil || q.Id != 0 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		m := new(dns.Msg)
		m.SetReply(q)
		m.Answer = append(m.Answer, &dns.A{Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60}, A: net.IPv4(1, 2, 3, 4)})
		wire, _ := m.Pack()
		w.Header().Set("Content-Type", "application/dns-message")
		w.Write(wire)
	}))
	defer doh.Close()
	r := &dohResolver{url: doh.URL + "/dns-query", client: doh.Client()}
	req := new(dns.Msg)
	req.SetQuestion("example.org.", dns.TypeA)
	req.Id = 4242
	resp, err := exchange(context.Background(), r, req)
	if err != nil || len(resp.Answer) != 1 || resp.Id != 4242 || resp.Answer[0].(*dns.A).A.String() != "1.2.3.4" {
		t.Fatalf("DNS over HTTPS: %v %v", resp, err)
	}
}

// A release check right after a restart waits for the server, which this
// machine looks names up through: until the config is applied and the
// listeners are up, and no longer than it is given.
func TestWaitServing(t *testing.T) {
	ctx := context.Background()
	s, st := newServer(t, Config{Enabled: true, Upstreams: []string{"127.0.0.1:1"}})
	if !s.WaitServing(ctx, time.Second) {
		t.Fatal("an applied, listening server was not ready")
	}

	// Before the first Apply nothing is known, so it waits.
	fresh := &Server{Store: st, DataDir: t.TempDir(), Listen: "127.0.0.1:0"}
	t.Cleanup(fresh.stop)
	start := time.Now()
	if fresh.WaitServing(ctx, 150*time.Millisecond) {
		t.Fatal("ready before it was ever applied")
	}
	if time.Since(start) < 150*time.Millisecond {
		t.Fatal("gave up before its time")
	}
	go func() {
		time.Sleep(50 * time.Millisecond)
		fresh.Apply(ctx)
	}()
	if !fresh.WaitServing(ctx, 2*time.Second) {
		t.Fatal("did not see the server come up")
	}

	// Switched off, there is nothing to wait for.
	cfg := Load(st)
	cfg.Enabled = false
	Save(st, cfg)
	s.Apply(ctx)
	if !s.WaitServing(ctx, time.Second) {
		t.Fatal("waited on a server that is switched off")
	}
}
