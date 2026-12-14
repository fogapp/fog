package homedns

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/miekg/dns"

	"gitea.lan/matthew/fog/internal/connectivity"
	"gitea.lan/matthew/fog/internal/store"
)

// Server is the household's DNS server. Run keeps it matching the saved
// config; the zero value with a Store and DataDir serves nothing until a
// config with Enabled is saved and Apply is called.
type Server struct {
	Store   *store.Store
	DataDir string
	Log     *slog.Logger
	// LANIP answers this machine's address on the home network: where the
	// household's names point, and the address the server binds, so that
	// the system's own stub resolver on 127.0.0.53 is left alone.
	LANIP func() string
	// Domain answers the household's domain; "" before one is set.
	Domain func() string
	// Offline, when set, reports that the Internet is down
	// (connectivity.Monitor.Offline): upstreams are then not tried at all,
	// since each would cost its timeout on every query.
	Offline func() bool
	// Unreachable is the per-destination form, for blocklist fetches.
	Unreachable func(target string) bool
	// Listen overrides the address to bind, port included (tests).
	Listen string
	// Now is time.Now unless a test says otherwise.
	Now func() time.Time

	mu        sync.RWMutex
	cfg       Config
	filter    *filter
	upstreams []resolver
	local     resolver
	lan       string // this machine's LAN address, as last known
	want      string // the address Apply last set out to bind
	bound     string // the address the listeners are on; "" when down
	udp       *dns.Server
	tcp       *dns.Server
	bindErr   string
	applied   bool                  // Apply has run at least once
	lists     map[string]ListStatus // by list id: last fetch outcome

	applyMu sync.Mutex // one Apply at a time
	cache   cache
	qlog    queryLog
	wake    chan struct{}
	once    sync.Once
}

// upstreamTimeout bounds one upstream's answer. Short: a second resolver
// is behind it, and behind that a client that will ask again.
const upstreamTimeout = 3 * time.Second

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Server) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func (s *Server) wakes() chan struct{} {
	s.once.Do(func() { s.wake = make(chan struct{}, 1) })
	return s.wake
}

// Status is the server as Settings › Network › DNS shows it.
type Status struct {
	Enabled bool `json:"enabled"`
	// Listening is the address devices should use as their DNS server; ""
	// when the server is off or could not bind.
	Listening string `json:"listening"`
	// Error is why an enabled server is not listening.
	Error string `json:"error,omitempty"`
	// Domain is the household's domain, whose names are answered here.
	Domain string `json:"domain"`
	// Address is where those names are answered to.
	Address string `json:"address"`
	// Paused reports blocking switched off for now.
	Paused bool         `json:"paused"`
	Lists  []ListStatus `json:"lists"`
	// Counts are queries by result since Since.
	Counts map[string]int64 `json:"counts"`
	Since  string           `json:"since,omitempty"`
	Cached int              `json:"cached"`
}

// Status reports the server's state.
func (s *Server) Status() Status {
	s.mu.RLock()
	cfg, bound, bindErr := s.cfg, s.bound, s.bindErr
	lists := make([]ListStatus, 0, len(cfg.Blocklists))
	for _, b := range cfg.Blocklists {
		st := s.lists[b.ID]
		st.Blocklist = b
		if st.FetchedAt == "" {
			if info, err := os.Stat(s.listPath(b.ID)); err == nil {
				st.FetchedAt = info.ModTime().UTC().Format(time.RFC3339)
			}
		}
		lists = append(lists, st)
	}
	s.mu.RUnlock()
	for i := range lists {
		if lists[i].Rules == 0 {
			lists[i].Rules = countRules(s.listPath(lists[i].ID))
		}
	}
	counts, since := s.qlog.totals()
	st := Status{
		Enabled: cfg.Enabled, Error: bindErr, Lists: lists, Counts: counts,
		Paused: s.paused(cfg), Cached: s.cache.size(),
	}
	if bound != "" {
		st.Listening, _, _ = net.SplitHostPort(bound)
	}
	if s.Domain != nil {
		st.Domain = s.Domain()
	}
	s.mu.RLock()
	st.Address = s.lan
	s.mu.RUnlock()
	if !since.IsZero() {
		st.Since = since.UTC().Format(time.RFC3339)
	}
	return st
}

// Recent lists the latest queries, newest first.
func (s *Server) Recent(limit int, onlyBlocked bool) []Query {
	if limit <= 0 || limit > logSize {
		limit = logSize
	}
	return s.qlog.recent(limit, onlyBlocked)
}

func (s *Server) paused(cfg Config) bool {
	if cfg.PausedUntil == "" {
		return false
	}
	until, err := time.Parse(time.RFC3339, cfg.PausedUntil)
	return err == nil && s.now().Before(until)
}

// Run applies the saved config, then keeps the server right: lists are
// refreshed daily, and a Kick (the network changed, a setting was saved)
// re-applies at once. It returns when ctx ends, with the listeners closed.
func (s *Server) Run(ctx context.Context) {
	defer s.stop()
	s.Apply(ctx)
	// The first refresh is soon after boot only for lists never fetched;
	// the rest wait their day.
	refresh := time.NewTimer(time.Minute)
	defer refresh.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wakes():
			s.Apply(ctx)
			// A list just subscribed to has never been fetched.
			s.RefreshLists(ctx, false)
		case <-refresh.C:
			s.RefreshLists(ctx, false)
			refresh.Reset(time.Hour)
		}
	}
}

// WaitServing waits, for at most max, until the server has applied its
// config and is answering when switched on. It says whether this machine's
// lookups can go ahead: true at once when the server is off or already up,
// false when it never came up in time.
func (s *Server) WaitServing(ctx context.Context, max time.Duration) bool {
	deadline := time.NewTimer(max)
	defer deadline.Stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		s.mu.RLock()
		applied, enabled, bound := s.applied, s.cfg.Enabled, s.bound
		s.mu.RUnlock()
		if applied && (!enabled || bound != "") {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-deadline.C:
			return false
		case <-tick.C:
		}
	}
}

// Kick asks Run to re-apply the config now.
func (s *Server) Kick() {
	select {
	case s.wakes() <- struct{}{}:
	default:
	}
}

// Apply makes the running server match the saved config: listeners up on
// the LAN address or down, upstreams and the filter rebuilt.
func (s *Server) Apply(ctx context.Context) {
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	// Whatever this pass ends in, the server is now what its config says
	// (WaitServing).
	defer func() {
		s.mu.Lock()
		s.applied = true
		s.mu.Unlock()
	}()
	cfg := Load(s.Store)
	// The address is remembered: LANIP asks the routing table, and a
	// machine whose uplink has just gone may have no route to ask about —
	// which is exactly when the house most needs its names answered.
	if s.LANIP != nil {
		if ip := s.LANIP(); net.ParseIP(ip) != nil {
			s.mu.Lock()
			s.lan = ip
			s.mu.Unlock()
		}
	}

	ups := make([]resolver, 0, len(cfg.Upstreams))
	for _, addr := range cfg.Upstreams {
		u, err := newResolver(addr)
		if err != nil {
			s.log().Warn("dns: an upstream cannot be used", "upstream", addr, "err", err)
			continue
		}
		ups = append(ups, u)
	}
	var local resolver
	if cfg.LocalUpstream != "" {
		if u, err := newResolver(cfg.LocalUpstream); err == nil {
			local = u
		} else {
			s.log().Warn("dns: the local upstream cannot be used", "upstream", cfg.LocalUpstream, "err", err)
		}
	}
	f, err := s.buildFilter(cfg)
	if err != nil {
		s.log().Error("dns: building the filter; blocking is off until it loads", "err", err)
	}

	s.mu.Lock()
	oldUps, oldLocal, oldFilter := s.upstreams, s.local, s.filter
	s.cfg, s.upstreams, s.local, s.filter = cfg, ups, local, f
	s.mu.Unlock()
	for _, u := range oldUps {
		u.close()
	}
	if oldLocal != nil {
		oldLocal.close()
	}
	oldFilter.close()
	// A changed upstream or rule can change any answer.
	s.cache.clear()

	want := ""
	if cfg.Enabled {
		want = s.listenAddr()
	}
	s.mu.RLock()
	same := want == s.want && (want == "" || s.bound != "")
	s.mu.RUnlock()
	if same {
		return // already listening there, or already down
	}
	s.stop()
	s.mu.Lock()
	s.want = want
	s.mu.Unlock()
	if want == "" {
		s.setBind("", s.whyNoAddress(cfg))
		return
	}
	if err := s.listen(want); err != nil {
		s.log().Error("dns: cannot listen", "addr", want, "err", err)
		s.setBind("", explainBind(want, err))
		return
	}
	s.log().Info("dns: answering the house", "addr", want)
}

func (s *Server) setBind(bound, errText string) {
	s.mu.Lock()
	s.bound, s.bindErr = bound, errText
	s.mu.Unlock()
}

func (s *Server) whyNoAddress(cfg Config) string {
	if cfg.Enabled {
		return "This server has no address on the home network yet, so there is nowhere to answer from. Fog starts answering as soon as it has one."
	}
	return ""
}

// listenAddr is where to bind: the LAN address, port 53. The wildcard
// address would collide with the system's stub resolver on 127.0.0.53.
func (s *Server) listenAddr() string {
	if s.Listen != "" {
		return s.Listen
	}
	s.mu.RLock()
	ip := s.lan
	s.mu.RUnlock()
	if ip == "" {
		return ""
	}
	return net.JoinHostPort(ip, "53")
}

func explainBind(addr string, err error) string {
	if errors.Is(err, os.ErrPermission) {
		return "Fog is not allowed to use port 53 on this machine. It needs to run as root, or with the right to bind low ports."
	}
	msg := err.Error()
	if strings.Contains(msg, "address already in use") {
		return "Something else on this machine is already answering DNS on " + addr + " — another DNS server, or an app that publishes port 53 (AdGuard Home, Pi-hole). Stop it, or remove its port, and save this page again."
	}
	return "Fog could not start answering on " + addr + ": " + msg
}

// listen binds UDP and TCP on addr and starts serving.
func (s *Server) listen(addr string) error {
	// With port 0 (tests) TCP must take the port UDP was given, and the
	// kernel picks that port among free UDP ports only: something else may
	// hold it in TCP. Then another port is as good, so try again.
	tries := 1
	if _, port, err := net.SplitHostPort(addr); err == nil && port == "0" {
		tries = 10
	}
	var pc net.PacketConn
	var ln net.Listener
	for i := 1; ; i++ {
		var err error
		pc, err = net.ListenPacket("udp", addr)
		if err != nil {
			return err
		}
		ln, err = net.Listen("tcp", pc.LocalAddr().String())
		if err == nil {
			break
		}
		pc.Close()
		if i >= tries || !errors.Is(err, syscall.EADDRINUSE) {
			return err
		}
	}
	h := dns.HandlerFunc(s.serve)
	udp := &dns.Server{PacketConn: pc, Handler: h, UDPSize: 1232}
	tcp := &dns.Server{Listener: ln, Handler: h, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second}
	go func() {
		if err := udp.ActivateAndServe(); err != nil {
			s.log().Debug("dns: udp listener ended", "err", err)
		}
	}()
	go func() {
		if err := tcp.ActivateAndServe(); err != nil {
			s.log().Debug("dns: tcp listener ended", "err", err)
		}
	}()
	s.mu.Lock()
	s.udp, s.tcp, s.bound, s.bindErr = udp, tcp, pc.LocalAddr().String(), ""
	s.mu.Unlock()
	return nil
}

func (s *Server) stop() {
	s.mu.Lock()
	udp, tcp := s.udp, s.tcp
	s.udp, s.tcp, s.bound = nil, nil, ""
	s.mu.Unlock()
	if udp != nil {
		udp.Shutdown()
	}
	if tcp != nil {
		tcp.Shutdown()
	}
}

// Addr is the address the server is answering on, "" when it is not.
func (s *Server) Addr() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.bound
}

// serve answers one query from a device.
func (s *Server) serve(w dns.ResponseWriter, req *dns.Msg) {
	client := ""
	if addr := w.RemoteAddr(); addr != nil {
		client, _, _ = net.SplitHostPort(addr.String())
	}
	resp, q := s.Answer(context.Background(), req, client)
	if q.Name != "" {
		s.qlog.add(q)
	}
	if resp == nil {
		return
	}
	// A UDP answer too large for the client is cut and marked, so the
	// client asks again over TCP.
	if _, udp := w.RemoteAddr().(*net.UDPAddr); udp {
		size := 512
		if opt := req.IsEdns0(); opt != nil && opt.UDPSize() > 512 {
			size = int(opt.UDPSize())
		}
		resp.Truncate(size)
	}
	w.WriteMsg(resp)
}

// Answer resolves one request the way a device's query is resolved, and
// reports how. It is the whole pipeline, with no listener: the settings
// page's "look a name up" uses it directly.
func (s *Server) Answer(ctx context.Context, req *dns.Msg, client string) (*dns.Msg, Query) {
	began := s.now()
	if len(req.Question) != 1 {
		m := new(dns.Msg)
		m.SetRcode(req, dns.RcodeFormatError)
		return m, Query{}
	}
	q := req.Question[0]
	host := strings.ToLower(strings.TrimSuffix(q.Name, "."))
	entry := Query{At: began, Client: client, Name: host, Type: dns.TypeToString[q.Qtype]}
	if entry.Type == "" {
		entry.Type = fmt.Sprintf("TYPE%d", q.Qtype)
	}
	resp := s.resolve(ctx, req, q, host, &entry)
	entry.Ms = float64(s.now().Sub(began).Microseconds()) / 1000
	return resp, entry
}

func (s *Server) resolve(ctx context.Context, req *dns.Msg, q dns.Question, host string, entry *Query) *dns.Msg {
	s.mu.RLock()
	cfg, f, ups, local := s.cfg, s.filter, s.upstreams, s.local
	s.mu.RUnlock()

	if q.Qclass != dns.ClassINET {
		entry.Result = ResultFailed
		return rcode(req, dns.RcodeNotImplemented)
	}
	// 1. The household's own names: fog knows where they are.
	if ip, ok := s.fogName(host); ok {
		entry.Result = ResultFog
		return addressAnswer(req, []net.IP{ip}, 60)
	}
	// 2. Rewrites, the most specific name first.
	if ips, ok := rewriteFor(cfg.Rewrites, host); ok {
		entry.Result = ResultRewrite
		return addressAnswer(req, ips, 60)
	}
	// 3. Blocking, unless paused.
	if !s.paused(cfg) {
		if rule, list, blocked := f.match(host); blocked {
			entry.Result, entry.Rule, entry.List = ResultBlocked, rule, list
			zero := net.IPv4zero
			if q.Qtype == dns.TypeAAAA {
				zero = net.IPv6zero
			}
			return addressAnswer(req, []net.IP{zero}, 10)
		}
	}
	// 4. Names only a home resolver knows never go to a public one.
	if homeOnly(q, host) {
		entry.Result = ResultLocal
		if local == nil {
			return rcode(req, dns.RcodeNameError)
		}
		if resp, err := exchange(ctx, local, req); err == nil {
			return resp
		}
		return rcode(req, dns.RcodeServerFailure)
	}
	// 5. The cache, then upstream; and when upstream cannot be reached, an
	// answer past its TTL beats none.
	now := s.now()
	cached, fresh, have := s.cache.get(q, now)
	if have && fresh {
		entry.Result = ResultCached
		return reply(req, cached)
	}
	if s.Offline == nil || !s.Offline() {
		for _, u := range ups {
			resp, err := exchange(ctx, u, req)
			if err != nil {
				continue
			}
			s.cache.put(q, resp, now)
			entry.Result = ResultForwarded
			return resp
		}
	}
	if have {
		entry.Result = ResultStale
		return reply(req, cached)
	}
	entry.Result = ResultFailed
	return rcode(req, dns.RcodeServerFailure)
}

// fogName answers the household's domain and everything under it with
// this machine's LAN address.
func (s *Server) fogName(host string) (net.IP, bool) {
	if s.Domain == nil {
		return nil, false
	}
	domain := strings.ToLower(strings.TrimSuffix(s.Domain(), "."))
	if domain == "" || (host != domain && !strings.HasSuffix(host, "."+domain)) {
		return nil, false
	}
	s.mu.RLock()
	ip := net.ParseIP(s.lan)
	s.mu.RUnlock()
	return ip, ip != nil
}

// rewriteFor finds host's rewrite: an exact name wins over a wildcard, and
// a longer wildcard over a shorter. Both an IPv4 and an IPv6 answer may be
// set for one name.
func rewriteFor(rewrites []Rewrite, host string) ([]net.IP, bool) {
	var exact, wild []net.IP
	best := -1
	for _, r := range rewrites {
		ip := net.ParseIP(r.Answer)
		if ip == nil {
			continue
		}
		if rest, isWild := strings.CutPrefix(r.Name, "*."); isWild {
			if strings.HasSuffix(host, "."+rest) {
				switch {
				case len(rest) > best:
					best, wild = len(rest), []net.IP{ip}
				case len(rest) == best:
					wild = append(wild, ip)
				}
			}
		} else if r.Name == host {
			exact = append(exact, ip)
		}
	}
	if len(exact) > 0 {
		return exact, true
	}
	return wild, len(wild) > 0
}

// homeOnly reports whether a query is for something a public resolver has
// no business hearing: a home-only name, or the reverse lookup of a
// private address.
func homeOnly(q dns.Question, host string) bool {
	if q.Qtype == dns.TypePTR {
		if ip := ptrAddr(host); ip != nil {
			return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()
		}
	}
	return host != "" && connectivity.Local(host, "") && net.ParseIP(host) == nil
}

// ptrAddr reads the address out of an in-addr.arpa or ip6.arpa name.
func ptrAddr(host string) net.IP {
	if rest, ok := strings.CutSuffix(host, ".in-addr.arpa"); ok {
		parts := strings.Split(rest, ".")
		if len(parts) != 4 {
			return nil
		}
		return net.ParseIP(parts[3] + "." + parts[2] + "." + parts[1] + "." + parts[0])
	}
	if rest, ok := strings.CutSuffix(host, ".ip6.arpa"); ok {
		nibbles := strings.Split(rest, ".")
		if len(nibbles) != 32 {
			return nil
		}
		var b strings.Builder
		for i := 31; i >= 0; i-- {
			b.WriteString(nibbles[i])
			if i%4 == 0 && i != 0 {
				b.WriteByte(':')
			}
		}
		return net.ParseIP(b.String())
	}
	return nil
}

func exchange(ctx context.Context, u resolver, req *dns.Msg) (*dns.Msg, error) {
	ctx, cancel := context.WithTimeout(ctx, upstreamTimeout)
	defer cancel()
	resp, err := u.exchange(ctx, req)
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, errors.New("the upstream gave no answer")
	}
	resp.Id = req.Id
	return resp, nil
}

// reply fits a cached message to this request.
func reply(req, cached *dns.Msg) *dns.Msg {
	cached.Id = req.Id
	cached.Question = req.Question
	cached.RecursionDesired = req.RecursionDesired
	return cached
}

func rcode(req *dns.Msg, code int) *dns.Msg {
	m := new(dns.Msg)
	m.SetRcode(req, code)
	m.RecursionAvailable = true
	return m
}

// addressAnswer answers an A or AAAA question with the addresses of that
// family, and any other type — or a family with no address — with an
// empty success: the name exists, it has nothing of that kind.
func addressAnswer(req *dns.Msg, ips []net.IP, ttl uint32) *dns.Msg {
	m := new(dns.Msg)
	m.SetReply(req)
	m.RecursionAvailable = true
	q := req.Question[0]
	hdr := dns.RR_Header{Name: q.Name, Class: dns.ClassINET, Ttl: ttl}
	for _, ip := range ips {
		switch v4 := ip.To4(); {
		case q.Qtype == dns.TypeA && v4 != nil:
			hdr.Rrtype = dns.TypeA
			m.Answer = append(m.Answer, &dns.A{Hdr: hdr, A: v4})
		case q.Qtype == dns.TypeAAAA && v4 == nil:
			hdr.Rrtype = dns.TypeAAAA
			m.Answer = append(m.Answer, &dns.AAAA{Hdr: hdr, AAAA: ip})
		}
	}
	return m
}

// RefreshLists fetches every enabled list that is due — all of them with
// force — and rebuilds the filter when any changed. A list on the Internet
// is left as it is while the Internet is down.
func (s *Server) RefreshLists(ctx context.Context, force bool) {
	cfg := Load(s.Store)
	changed := false
	for _, b := range cfg.Blocklists {
		if !b.Enabled || ctx.Err() != nil {
			continue
		}
		info, err := os.Stat(s.listPath(b.ID))
		if !force && err == nil && s.now().Sub(info.ModTime()) < RefreshEvery {
			continue
		}
		if s.Unreachable != nil && s.Unreachable(b.URL) {
			continue // keeps the list as last fetched; no error to show
		}
		st := ListStatus{}
		if ferr := s.fetchList(ctx, b); ferr != nil {
			s.log().Warn("dns: fetching a blocklist", "list", b.Name, "err", ferr)
			st.Error = "Could not be fetched: " + ferr.Error()
		} else {
			st.FetchedAt = s.now().UTC().Format(time.RFC3339)
			st.Rules = countRules(s.listPath(b.ID))
			changed = true
		}
		s.mu.Lock()
		if s.lists == nil {
			s.lists = map[string]ListStatus{}
		}
		s.lists[b.ID] = st
		s.mu.Unlock()
	}
	if changed {
		s.Apply(ctx)
	}
}
