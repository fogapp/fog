// Package connectivity is the one place fog decides whether the Internet
// can be reached. Every feature that needs it asks here, so none decides
// for itself that a failure is an outage: without that, each one reports
// its own symptom — a token "revoked", a repository to "re-check", a peer
// to "re-pair" — and the household is told a dozen wrong things in place
// of the one true one.
//
// The monitor probes a few anchors on a tick and moves between states with
// hysteresis, so one slow destination never flips it:
//
//	online ──(every anchor fails, 3 rounds)──▶ offline
//	offline ──(any anchor answers, 2 rounds)──▶ catching up ──▶ online
//
// Catching up is the ordered run that follows an outage (CatchUp): names
// first, bulk transfers last. The state is online again only once it has
// finished, and a drop in the middle of it goes straight back to offline.
package connectivity

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"gitea.lan/matthew/fog/internal/loop"
	"gitea.lan/matthew/fog/internal/store"
)

// State is what the monitor currently believes.
type State string

const (
	// Online: the Internet answers. Also the state before the first
	// verdict — a fogd that has just started assumes the best, since
	// assuming the worst would pause everything on every boot.
	Online State = "online"
	// Offline: nothing outside the house has answered for about 90 seconds.
	Offline State = "offline"
	// DNSFailing: addresses are reachable but names do not resolve. The
	// link is up; the resolver this machine uses is not. Nothing pauses —
	// the remedy is different, and so is what the household is told.
	DNSFailing State = "dns-failing"
	// CatchingUp: the Internet is back and the catch-up run is under way.
	CatchingUp State = "catching-up"
)

// Paused reports whether work that needs the Internet should hold off.
func (s State) Paused() bool { return s == Offline }

const (
	// Interval is the time between probe rounds.
	Interval = 30 * time.Second
	// probeTimeout bounds one anchor in one round.
	probeTimeout = 5 * time.Second
	// offlineAfter and onlineAfter are the hysteresis: consecutive rounds
	// with every anchor failing before the state goes offline, and with
	// any anchor answering before it comes back.
	offlineAfter = 3
	onlineAfter  = 2
)

// Anchor is one destination a round tries: a TCP connection, opened and
// closed. Literal marks an address that needs no name lookup, which is how
// "the link is down" is told from "names are not resolving".
type Anchor struct {
	Addr    string // host:port
	Literal bool
}

// DefaultAnchors are the three hosts fog already contacts to learn its
// public address (internal/wan): no third party hears from fog that did
// not before.
var DefaultAnchors = []Anchor{
	{Addr: "1.1.1.1:443", Literal: true},
	{Addr: "www.cloudflare.com:443"},
	{Addr: "api.ipify.org:443"},
}

// Event is the type of the event each change of state goes out as on the
// household event stream (docs/events-contract.md).
const Event = "fog.connectivity"

// SettingAnchors, when set, replaces DefaultAnchors: host:port pairs
// separated by commas or spaces. A household that wants its probes to go
// somewhere of its own choosing — or nowhere outside its control — names
// those hosts here. An anchor that is an address is a literal one.
const SettingAnchors = "connectivity_anchors"

// ParseAnchors reads the setting. It reports false when any entry is not
// host:port, so a mistyped list is refused when saved instead of silently
// leaving the monitor with nothing to probe.
func ParseAnchors(v string) ([]Anchor, bool) {
	var out []Anchor
	for _, f := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' }) {
		host, port, err := net.SplitHostPort(f)
		if err != nil || host == "" || port == "" {
			return nil, false
		}
		out = append(out, Anchor{Addr: f, Literal: net.ParseIP(host) != nil})
	}
	return out, true
}

// anchors is what a round probes: the test seam, else the setting, else
// the defaults.
func (m *Monitor) anchors() []Anchor {
	if len(m.Anchors) > 0 {
		return m.Anchors
	}
	if m.Store != nil {
		if v, _ := m.Store.GetSetting(SettingAnchors); v != "" {
			if list, ok := ParseAnchors(v); ok && len(list) > 0 {
				return list
			}
		}
	}
	return DefaultAnchors
}

// EnvOverride forces the state for development and tests: "offline" or
// "online". Anything else is ignored.
const EnvOverride = "FOG_CONNECTIVITY"

// Status is the monitor's state as the API and the UI read it.
type Status struct {
	State State `json:"state"`
	// Since is when the Internet was last known to work, for offline and
	// catching up: the start of the outage. Empty otherwise.
	Since string `json:"since,omitempty"`
}

// Change is one transition, handed to subscribers in order.
type Change struct {
	From, To State
	// Outage is the outage this transition belongs to: just begun (to
	// offline), being recovered from (to catching up), or just closed (to
	// online, after one). Zero for transitions that involve none.
	Outage store.Outage
}

// Monitor watches the Internet. The zero value with a Store is usable;
// Run does the watching.
type Monitor struct {
	Store   *store.Store
	Log     *slog.Logger
	Anchors []Anchor // overrides the setting and the defaults (tests)
	// CatchUp, when set, is the run that follows an outage. It is given a
	// context that ends if the connection drops again, and the outage it
	// is recovering from. The state stays CatchingUp until it returns.
	CatchUp func(ctx context.Context, outage store.Outage)

	// LocalDomain answers the household's domain: names under it point at
	// this machine, so they are reachable whatever the Internet is doing.
	LocalDomain func() string

	// Seams for tests.
	Dial     func(ctx context.Context, addr string) error
	Now      func() time.Time
	Interval time.Duration

	mu       sync.Mutex
	state    State
	outage   store.Outage
	fails    int // consecutive rounds with every anchor failing
	oks      int // consecutive rounds with any anchor answering
	dnsBad   int // consecutive rounds reachable by address only
	subs     []func(Change)
	waiters  []chan struct{}
	kick     chan struct{}
	kickOnce sync.Once
	stopCU   context.CancelFunc // ends a catch-up run in progress
}

func (m *Monitor) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *Monitor) log() *slog.Logger {
	if m.Log != nil {
		return m.Log
	}
	return slog.Default()
}

func (m *Monitor) kicks() chan struct{} {
	m.kickOnce.Do(func() { m.kick = make(chan struct{}, 1) })
	return m.kick
}

// State is the current state. A nil Monitor is online, so code handed none
// (tests, tools) behaves as it always did.
func (m *Monitor) State() State {
	if m == nil {
		return Online
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state == "" {
		return Online
	}
	return m.state
}

// Offline reports whether work that needs the Internet should hold off.
func (m *Monitor) Offline() bool { return m.State().Paused() }

// Status is the state with the outage's start.
func (m *Monitor) Status() Status {
	if m == nil {
		return Status{State: Online}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st := Status{State: m.state}
	if st.State == "" {
		st.State = Online
	}
	if st.State == Offline || st.State == CatchingUp {
		st.Since = m.outage.StartedAt
	}
	return st
}

// Subscribe registers fn to hear every transition, in order, from the
// monitor's own goroutine: fn must not block for long.
func (m *Monitor) Subscribe(fn func(Change)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.subs = append(m.subs, fn)
}

// WaitOnline blocks while the state is offline and returns nil once it is
// not, or ctx's error.
func (m *Monitor) WaitOnline(ctx context.Context) error {
	if m == nil {
		return nil
	}
	for {
		m.mu.Lock()
		if !m.state.Paused() {
			m.mu.Unlock()
			return nil
		}
		ch := make(chan struct{})
		m.waiters = append(m.waiters, ch)
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ch:
		}
	}
}

// Kick asks for a probe round now instead of at the next tick: the network
// changed, or something just reached the Internet while the state said it
// could not.
func (m *Monitor) Kick() {
	if m == nil {
		return
	}
	select {
	case m.kicks() <- struct{}{}:
	default:
	}
}

// NoteSuccess is for a caller that has just had an answer from the
// Internet. While the state is offline it brings the next round forward;
// the round still decides, since one caller's success may be a LAN host.
func (m *Monitor) NoteSuccess() {
	if m.Offline() {
		m.Kick()
	}
}

// Run probes until ctx ends. A fogd restarted in the middle of an outage
// starts offline: the open outage row says so, and the first good rounds
// end it.
func (m *Monitor) Run(ctx context.Context) {
	switch os.Getenv(EnvOverride) {
	case string(Offline):
		m.log().Warn("connectivity forced offline by " + EnvOverride)
		o, _ := m.Store.BeginOutage(m.now().UTC().Format(time.RFC3339))
		m.set(ctx, Offline, o)
		<-ctx.Done()
		return
	case string(Online):
		m.log().Warn("connectivity forced online by " + EnvOverride)
		<-ctx.Done()
		return
	}
	if o, ok, err := m.Store.OpenOutage(); err == nil && ok {
		m.mu.Lock()
		m.state, m.outage, m.fails = Offline, o, offlineAfter
		m.mu.Unlock()
		m.log().Info("starting inside an outage", "since", o.StartedAt)
	}
	interval := m.Interval
	if interval <= 0 {
		interval = Interval
	}
	loop.Run(ctx, 0, m.kicks(), func(ctx context.Context) time.Duration {
		m.round(ctx)
		return interval
	})
}

// result is what one round learned.
type result struct {
	reach   bool // some anchor answered
	dnsOnly bool // a literal answered and every named anchor failed to resolve
}

func (m *Monitor) probe(ctx context.Context) result {
	anchors := m.anchors()
	dial := m.Dial
	if dial == nil {
		dial = dialTCP
	}
	errs := make([]error, len(anchors))
	var wg sync.WaitGroup
	for i, a := range anchors {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pctx, cancel := context.WithTimeout(ctx, probeTimeout)
			defer cancel()
			errs[i] = dial(pctx, a.Addr)
		}()
	}
	wg.Wait()
	var r result
	literalOK, named, namedDNS := false, 0, 0
	for i, a := range anchors {
		if errs[i] == nil {
			r.reach = true
			literalOK = literalOK || a.Literal
		}
		if !a.Literal {
			named++
			var dns *net.DNSError
			if errors.As(errs[i], &dns) {
				namedDNS++
			}
		}
	}
	r.dnsOnly = literalOK && named > 0 && namedDNS == named
	return r
}

func dialTCP(ctx context.Context, addr string) error {
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	return c.Close()
}

// round runs one probe round and applies the hysteresis.
func (m *Monitor) round(ctx context.Context) {
	r := m.probe(ctx)
	if ctx.Err() != nil {
		return
	}
	m.mu.Lock()
	state := m.state
	if state == "" {
		state = Online
	}
	if r.reach {
		m.oks, m.fails = m.oks+1, 0
	} else {
		m.fails, m.oks = m.fails+1, 0
	}
	if r.dnsOnly {
		m.dnsBad++
	} else {
		m.dnsBad = 0
	}
	fails, oks, dnsBad := m.fails, m.oks, m.dnsBad
	m.mu.Unlock()

	switch {
	case state != Offline && fails >= offlineAfter:
		// The outage began when the first of these rounds failed, not now.
		interval := m.Interval
		if interval <= 0 {
			interval = Interval
		}
		started := m.now().Add(-time.Duration(fails-1) * interval).UTC().Format(time.RFC3339)
		o, err := m.Store.BeginOutage(started)
		if err != nil {
			m.log().Error("recording the outage", "err", err)
			o = store.Outage{StartedAt: started}
		}
		m.set(ctx, Offline, o)
	case state == Offline && oks >= onlineAfter:
		m.recover(ctx)
	case state == Online && dnsBad >= offlineAfter:
		m.set(ctx, DNSFailing, store.Outage{})
	case state == DNSFailing && r.reach && !r.dnsOnly:
		m.set(ctx, Online, store.Outage{})
	}
}

// recover leaves offline: straight to online with no catch-up run wired,
// through CatchingUp otherwise. The run has its own goroutine so the probes
// keep going, and a drop during it cancels it.
func (m *Monitor) recover(ctx context.Context) {
	m.mu.Lock()
	o := m.outage
	m.mu.Unlock()
	if m.CatchUp == nil {
		m.finish(ctx, o)
		return
	}
	cctx, cancel := context.WithCancel(ctx)
	m.mu.Lock()
	m.stopCU = cancel
	m.mu.Unlock()
	m.set(ctx, CatchingUp, o)
	go func() {
		defer cancel()
		m.CatchUp(cctx, o)
		if cctx.Err() != nil {
			return // dropped again, or shutting down: the outage stays open
		}
		m.finish(ctx, o)
	}()
}

// finish closes the outage and goes online.
func (m *Monitor) finish(ctx context.Context, o store.Outage) {
	if closed, ok, err := m.Store.EndOutage(m.now().UTC().Format(time.RFC3339)); err != nil {
		m.log().Error("closing the outage", "err", err)
	} else if ok {
		o = closed
	}
	m.set(ctx, Online, o)
}

// set moves to a state and tells everyone. Going offline ends a catch-up
// run in progress.
func (m *Monitor) set(ctx context.Context, to State, o store.Outage) {
	m.mu.Lock()
	from := m.state
	if from == "" {
		from = Online
	}
	if from == to {
		m.mu.Unlock()
		return
	}
	m.state = to
	switch to {
	case Offline:
		m.outage = o
		if m.stopCU != nil {
			m.stopCU()
			m.stopCU = nil
		}
	case CatchingUp:
		m.outage = o
	default:
		m.outage = store.Outage{}
		m.stopCU = nil
	}
	subs := append([]func(Change){}, m.subs...)
	var waiters []chan struct{}
	if !to.Paused() {
		waiters, m.waiters = m.waiters, nil
	}
	m.mu.Unlock()

	m.log().Info("connectivity", "from", from, "to", to, "outage_since", o.StartedAt)
	for _, w := range waiters {
		close(w)
	}
	ch := Change{From: from, To: to, Outage: o}
	for _, fn := range subs {
		fn(ch)
	}
}
