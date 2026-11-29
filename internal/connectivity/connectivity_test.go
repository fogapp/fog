package connectivity

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gitea.lan/matthew/fog/internal/store"
	"gitea.lan/matthew/fog/internal/store/storetest"
)

// world is the network a test monitor probes.
type world struct {
	mu   sync.Mutex
	mode string // "up", "down", "dns"
}

func (w *world) set(mode string) {
	w.mu.Lock()
	w.mode = mode
	w.mu.Unlock()
}

func (w *world) dial(_ context.Context, addr string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	host, _, _ := net.SplitHostPort(addr)
	literal := net.ParseIP(host) != nil
	switch {
	case w.mode == "up":
		return nil
	case w.mode == "dns" && literal:
		return nil
	case w.mode == "dns":
		return &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	return errors.New("network is unreachable")
}

func newMonitor(t *testing.T) (*Monitor, *world, *store.Store) {
	t.Helper()
	st, err := storetest.Open(filepath.Join(t.TempDir(), "fog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	w := &world{mode: "up"}
	return &Monitor{Store: st, Dial: w.dial}, w, st
}

func rounds(m *Monitor, n int) {
	for range n {
		m.round(context.Background())
	}
}

// One bad round is a slow destination, not an outage; three are an outage;
// and one good round is not yet the end of it.
func TestHysteresis(t *testing.T) {
	m, w, st := newMonitor(t)
	var seen []Change
	m.Subscribe(func(c Change) { seen = append(seen, c) })

	rounds(m, 2)
	if m.State() != Online {
		t.Fatalf("with the Internet up: %s", m.State())
	}
	w.set("down")
	rounds(m, 2)
	if m.State() != Online {
		t.Fatalf("two failed rounds flipped the state to %s", m.State())
	}
	w.set("up")
	rounds(m, 1)
	w.set("down")
	rounds(m, 2)
	if m.State() != Online {
		t.Fatalf("failures that were not consecutive counted: %s", m.State())
	}
	rounds(m, 1)
	if !m.Offline() || m.Status().Since == "" {
		t.Fatalf("three failed rounds: %+v", m.Status())
	}
	if o, ok, _ := st.OpenOutage(); !ok || o.StartedAt != m.Status().Since {
		t.Fatalf("the outage was not recorded: %+v %v", o, ok)
	}

	w.set("up")
	rounds(m, 1)
	if !m.Offline() {
		t.Fatal("one good round ended the outage")
	}
	rounds(m, 1)
	if m.State() != Online || m.Status().Since != "" {
		t.Fatalf("two good rounds: %+v", m.Status())
	}
	if _, ok, _ := st.OpenOutage(); ok {
		t.Fatal("the outage is still open")
	}
	if list, _ := st.RecentOutages(10); len(list) != 1 || list[0].EndedAt == "" {
		t.Fatalf("outage history: %+v", list)
	}
	if len(seen) != 2 || seen[0].To != Offline || seen[1].To != Online || seen[1].Outage.EndedAt == "" {
		t.Fatalf("subscribers heard %+v", seen)
	}
}

// Addresses answering while names do not is its own state, and pauses
// nothing.
func TestDNSFailingIsNotOffline(t *testing.T) {
	m, w, _ := newMonitor(t)
	w.set("dns")
	rounds(m, 3)
	if m.State() != DNSFailing || m.Offline() {
		t.Fatalf("names failing: %s", m.State())
	}
	w.set("up")
	rounds(m, 1)
	if m.State() != Online {
		t.Fatalf("names back: %s", m.State())
	}
}

// The state is online again only after the catch-up run, and a drop in the
// middle of the run cancels it and leaves the same outage open.
func TestCatchUpRunsBeforeOnline(t *testing.T) {
	m, w, st := newMonitor(t)
	release := make(chan struct{})
	var runs, cancelled atomic.Int32
	m.CatchUp = func(ctx context.Context, o store.Outage) {
		runs.Add(1)
		if o.StartedAt == "" {
			t.Error("the catch-up run was not told which outage")
		}
		select {
		case <-release:
		case <-ctx.Done():
			cancelled.Add(1)
		}
	}
	w.set("down")
	rounds(m, 3)
	first, _, _ := st.OpenOutage()

	w.set("up")
	rounds(m, 2)
	if m.State() != CatchingUp {
		t.Fatalf("back, run not finished: %s", m.State())
	}
	// Drops again mid-run.
	w.set("down")
	rounds(m, 3)
	if !m.Offline() {
		t.Fatalf("dropped during catch-up: %s", m.State())
	}
	waitFor(t, func() bool { return cancelled.Load() == 1 })
	if o, ok, _ := st.OpenOutage(); !ok || o.ID != first.ID {
		t.Fatalf("the outage did not stay open across the failed recovery: %+v %v", o, ok)
	}

	// Back for good: a fresh run, from the top, then online.
	w.set("up")
	rounds(m, 2)
	if m.State() != CatchingUp {
		t.Fatalf("second recovery: %s", m.State())
	}
	waitFor(t, func() bool { return runs.Load() == 2 })
	close(release)
	waitFor(t, func() bool { return m.State() == Online })
	if _, ok, _ := st.OpenOutage(); ok {
		t.Fatal("the outage is still open after the catch-up run")
	}
}

// A fogd restarted in the middle of an outage knows it is in one.
func TestRestartInsideAnOutage(t *testing.T) {
	m, w, st := newMonitor(t)
	st.BeginOutage("2026-11-12T14:02:00Z")
	w.set("down")
	m.Interval = 5 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.Run(ctx)
	waitFor(t, func() bool { return m.Offline() })
	if got := m.Status().Since; got != "2026-11-12T14:02:00Z" {
		t.Fatalf("the outage's start was forgotten: %q", got)
	}
	done := make(chan error, 1)
	go func() { done <- m.WaitOnline(ctx) }()
	select {
	case <-done:
		t.Fatal("WaitOnline returned while offline")
	case <-time.After(30 * time.Millisecond):
	}
	w.set("up")
	if err := <-done; err != nil || m.Offline() {
		t.Fatalf("WaitOnline: %v, state %s", err, m.State())
	}
}

func TestNilMonitorIsOnline(t *testing.T) {
	var m *Monitor
	if m.State() != Online || m.Offline() || m.WaitOnline(context.Background()) != nil || m.Status().State != Online {
		t.Fatal("a missing monitor must behave as online")
	}
	m.Kick()
	m.NoteSuccess()
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// What stays reachable in an outage is whatever is on the home network.
func TestLocalTargets(t *testing.T) {
	for target, want := range map[string]bool{
		"ssh://gitea@192.168.1.98/matthew/net.git": true,
		"git@gitea.lan:matthew/fog.git":            true,
		"http://nas:9000":                          true,
		"https://minio.home.arpa/bucket":           true,
		"10.0.0.7:5000":                            true,
		"registry.lan:5000":                        true,
		"https://ntfy.home.example":                true, // under the household's domain
		"100.101.102.103":                          true, // a tailnet peer
		"[fe80::1]:22":                             true,
		"localhost:8080":                           true,
		"https://github.com/fogapp/fog":            false,
		"git@github.com:fogapp/fog.git":            false,
		"https://s3.us-west-004.backblazeb2.com":   false,
		"ghcr.io":                                  false,
		"1.1.1.1:443":                              false,
		"https://ntfy.sh":                          false,
		"https://nothome.example":                  false,
		"":                                         false,
		"http://[::":                               false,
	} {
		if got := Local(target, "home.example"); got != want {
			t.Errorf("Local(%q) = %v, want %v", target, got, want)
		}
	}
	m, w, _ := newMonitor(t)
	if m.Unreachable("https://github.com") {
		t.Error("online, nothing is unreachable")
	}
	w.set("down")
	rounds(m, 3)
	if !m.Unreachable("https://github.com") || m.Unreachable("ssh://gitea@192.168.1.98/x.git") {
		t.Error("offline: the Internet is unreachable and the LAN is not")
	}
}

// The household is told once that the Internet is down, and the notice
// comes down by itself when it is back.
func TestOutageNotice(t *testing.T) {
	m, w, st := newMonitor(t)
	m.Subscribe(Notices(st, time.UTC))
	titles := func() map[string]string {
		list, _ := st.ActiveNotices()
		out := map[string]string{}
		for _, n := range list {
			out[n.Kind] = n.Title + "\n" + n.Body
		}
		return out
	}
	w.set("dns")
	rounds(m, 3)
	if _, ok := titles()[NoticeDNS]; !ok {
		t.Fatalf("names failing raised no notice: %v", titles())
	}
	w.set("down")
	rounds(m, 3)
	got := titles()
	if text, ok := got[NoticeOffline]; !ok || len(got) != 1 || !strings.HasPrefix(text, "The Internet has been unreachable since ") || !strings.Contains(text, Paused[0]) {
		t.Fatalf("offline notices: %v", got)
	}
	w.set("up")
	rounds(m, 2)
	if got := titles(); len(got) != 0 {
		t.Fatalf("notices left up after the outage: %v", got)
	}

	now := time.Date(2026, 11, 12, 18, 0, 0, 0, time.UTC)
	for at, want := range map[string]string{
		"2026-11-12T14:02:00Z": "14:02",
		"2026-11-10T09:30:00Z": "Tue 09:30",
		"2026-10-01T09:30:00Z": "1 Oct 09:30",
		"garbage":              "some time ago",
	} {
		if got := Clock(at, now, time.UTC); got != want {
			t.Errorf("Clock(%s) = %q, want %q", at, got, want)
		}
	}
}

// The anchors are a setting: a household can point the probes at hosts of
// its own, and a list that does not parse is never used.
func TestAnchorsSetting(t *testing.T) {
	m, _, st := newMonitor(t)
	if got := m.anchors(); len(got) != len(DefaultAnchors) {
		t.Fatalf("with no setting: %v", got)
	}
	st.SetSetting(SettingAnchors, "192.168.1.1:443, probe.home.example:80")
	got := m.anchors()
	if len(got) != 2 || !got[0].Literal || got[1].Literal || got[1].Addr != "probe.home.example:80" {
		t.Fatalf("from the setting: %+v", got)
	}
	for v, ok := range map[string]bool{"": true, "1.1.1.1:443": true, "a:1 b:2,c:3": true, "no-port": false, "1.1.1.1:443, nonsense": false, ":443": false} {
		if _, got := ParseAnchors(v); got != ok {
			t.Errorf("ParseAnchors(%q) ok = %v, want %v", v, got, ok)
		}
	}
	st.SetSetting(SettingAnchors, "nonsense")
	if got := m.anchors(); len(got) != len(DefaultAnchors) {
		t.Fatalf("an unreadable setting was used: %v", got)
	}
}
