package pgwatch

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitea.lan/matthew/fog/internal/store"
	"gitea.lan/matthew/fog/internal/store/storetest"
)

// rig is a watcher over a scripted cluster and a hand-turned clock.
type rig struct {
	w      *Watcher
	st     *store.Store
	now    time.Time
	r      Reading
	pushes []string
	states []string
}

var boot = time.Date(2026, 12, 4, 3, 0, 0, 0, time.UTC)

func newRig(t *testing.T, st *store.Store) *rig {
	t.Helper()
	if st == nil {
		var err error
		st, err = storetest.Open(filepath.Join(t.TempDir(), "test.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
	}
	g := &rig{st: st, now: boot, r: Reading{Found: true, Up: true, StartedAt: boot.Add(-24 * time.Hour)}}
	g.w = &Watcher{
		Store:   st,
		Log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		Probe:   func(context.Context) (Reading, error) { return g.r, nil },
		Now:     func() time.Time { return g.now },
		Notify:  func(title, _ string, _ bool) { g.pushes = append(g.pushes, title) },
		Publish: func(state string, _ map[string]any) { g.states = append(g.states, state) },
		Loc:     time.UTC,
	}
	return g
}

// run advances the clock in Interval steps, looking each time.
func (g *rig) run(d time.Duration) {
	for end := g.now.Add(d); g.now.Before(end); {
		g.now = g.now.Add(Interval)
		g.w.Look(context.Background())
	}
}

func (g *rig) notice(t *testing.T) *store.Notice {
	t.Helper()
	list, err := g.st.ActiveNotices()
	if err != nil {
		t.Fatal(err)
	}
	for i := range list {
		if list[i].Kind == NoticeKind {
			return &list[i]
		}
	}
	return nil
}

func TestUnplannedOutageIsToldOnceWithItsErrors(t *testing.T) {
	t.Parallel()
	g := newRig(t, nil)
	g.run(10 * time.Second)

	// 03:28 the cluster falls over; Docker has it back two minutes later.
	g.r.Up = false
	g.run(30 * time.Second)
	if len(g.pushes) != 0 {
		t.Fatalf("a short outage is not reported while it lasts: %v", g.pushes)
	}
	id, ok := g.w.Covering(g.now)
	if !ok {
		t.Fatal("an error during the outage is covered")
	}
	g.w.Absorb(id, "hub")
	g.w.Absorb(id, "hub")
	g.w.Absorb(id, "clerk")

	g.run(time.Minute)
	if len(g.pushes) != 1 || !strings.Contains(g.pushes[0], "unreachable since") {
		t.Fatalf("past AlertAfter the household hears once: %v", g.pushes)
	}
	g.run(time.Minute)
	if len(g.pushes) != 1 {
		t.Fatalf("and only once: %v", g.pushes)
	}

	g.r.Up, g.r.StartedAt = true, g.now
	g.run(Interval)
	// Reconnect errors keep arriving after it is back.
	if id2, ok := g.w.Covering(g.now.Add(time.Minute)); !ok || id2 != id {
		t.Fatal("an error a minute after recovery still belongs to the outage")
	}
	g.w.Absorb(id, "devop")
	if len(g.pushes) != 1 {
		t.Fatal("the summary waits for the stragglers")
	}
	g.run(Grace)
	if len(g.pushes) != 2 || !strings.Contains(g.pushes[1], "was unreachable for") {
		t.Fatalf("summary after Grace: %v", g.pushes)
	}
	n := g.notice(t)
	if n == nil || !strings.Contains(n.Title, "was unreachable for") || !strings.Contains(n.Body, "4 in all (hub 2, clerk 1, devop 1)") {
		t.Fatalf("one notice, rewritten into the summary: %+v", n)
	}
	if strings.Join(g.states, ",") != "down,up" {
		t.Fatalf("event stream: %v", g.states)
	}

	// Later, a lost connection with no outage is news.
	g.run(10 * time.Minute)
	if _, ok := g.w.Covering(g.now); ok {
		t.Fatal("no outage now")
	}
}

func TestPlannedOutageIsRecordedButNotTold(t *testing.T) {
	t.Parallel()
	g := newRig(t, nil)
	g.run(Interval)

	done := g.w.Expect("bringing the cluster up to its compose file")
	g.run(Interval)
	g.r = Reading{} // the container is being recreated
	g.run(5 * time.Minute)
	done()
	g.r = Reading{Found: true, Up: true, StartedAt: g.now}
	g.run(Grace + time.Minute)

	if len(g.pushes) != 0 || g.notice(t) != nil {
		t.Fatalf("fog's own doing tells nobody: pushes=%v", g.pushes)
	}
	list, _ := g.st.RecentPGOutages(5)
	if len(list) != 1 || !list[0].Planned || list[0].EndedAt == "" {
		t.Fatalf("recorded as planned: %+v", list)
	}
}

func TestRestartBetweenLooksIsStillAnOutage(t *testing.T) {
	t.Parallel()
	g := newRig(t, nil)
	g.run(Interval)

	// Down and back inside one interval: the only trace is a new start.
	g.r.StartedAt = g.now.Add(2 * time.Second)
	g.run(Interval)
	list, _ := g.st.RecentPGOutages(5)
	if len(list) != 1 || list[0].EndedAt == "" || list[0].Planned {
		t.Fatalf("a quick restart is an outage: %+v", list)
	}
	if _, ok := g.w.Covering(g.now.Add(-3 * time.Second)); !ok {
		t.Fatal("errors from the restart are covered")
	}
	g.run(Interval)
	if list, _ := g.st.RecentPGOutages(5); len(list) != 1 {
		t.Fatalf("filed once: %+v", list)
	}
}

func TestCoveringLooksWhenNothingIsOnRecord(t *testing.T) {
	t.Parallel()
	g := newRig(t, nil)
	g.run(Interval)

	// The first error arrives before the loop's next look.
	g.now = g.now.Add(3 * time.Second)
	g.r.Up = false
	if _, ok := g.w.Covering(g.now); !ok {
		t.Fatal("Covering looks for itself rather than waiting for the loop")
	}
}

func TestRestartWhileFogWasStoppedIsFiledOnce(t *testing.T) {
	t.Parallel()
	g := newRig(t, nil)
	g.run(Interval)

	// fogd stops; the host reboots; fogd starts again.
	g2 := newRig(t, g.st)
	g2.now = boot.Add(time.Hour)
	g2.r.StartedAt = g2.now.Add(-20 * time.Second)
	g2.run(3 * Interval)
	list, _ := g2.st.RecentPGOutages(5)
	if len(list) != 1 || !list[0].Planned || list[0].Reason != "restarted while fog was stopped" {
		t.Fatalf("filed once, as planned: %+v", list)
	}
	if len(g2.pushes) != 0 {
		t.Fatalf("not told: %v", g2.pushes)
	}
}

func TestNoClusterYetIsNoOutage(t *testing.T) {
	t.Parallel()
	g := newRig(t, nil)
	g.r = Reading{} // fresh install: no database-backed app, no container
	g.run(time.Minute)
	if list, _ := g.st.RecentPGOutages(5); len(list) != 0 {
		t.Fatalf("a cluster never started has not gone down: %+v", list)
	}
}

func TestDuration(t *testing.T) {
	t.Parallel()
	for d, want := range map[time.Duration]string{
		40 * time.Second:               "40s",
		2*time.Minute + 10*time.Second: "2m 10s",
		3 * time.Minute:                "3m",
		time.Hour + 5*time.Minute:      "1h 5m",
	} {
		if got := Duration(d); got != want {
			t.Errorf("Duration(%v) = %q, want %q", d, got, want)
		}
	}
}
