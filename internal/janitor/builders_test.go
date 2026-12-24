package janitor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"gitea.lan/matthew/fog/internal/build"
)

const gb = int64(1) << 30

// fakeBuildx answers docker the way it does for fog's builders. What matters
// most: like the real buildx, it sizes and prunes only a running builder. A
// fake that answered for a stopped one hid for weeks that the janitor could
// do neither.
type fakeBuildx struct {
	t        *testing.T
	held     map[string]int64 // by builder
	running  map[string]bool
	networks []string
	def      int64 // the default builder's
	calls    []string
}

func (f *fakeBuildx) run(_ context.Context, args ...string) (string, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	total := func(n int64) string { return fmt.Sprintf("Reclaimable:\t0B\nTotal:\t\t%dB\n", n) }
	needRunning := func(name string) error {
		if !f.running[name] {
			return errors.New("ERROR: Error response from daemon: container " + name + " is not running")
		}
		return nil
	}
	switch {
	case slices.Equal(args[:2], []string{"buildx", "ls"}):
		out := "default*\n"
		for name := range f.held {
			out += name + "\n"
		}
		return out, nil
	case slices.Equal(args[:2], []string{"network", "ls"}):
		return strings.Join(f.networks, "\n"), nil
	case slices.Equal(args[:2], []string{"buildx", "inspect"}):
		name := args[len(args)-1]
		if _, ok := f.held[name]; !ok {
			return "", errors.New("ERROR: no builder " + name)
		}
		if args[2] == "--bootstrap" {
			f.running[name] = true
		}
		status := "stopped"
		if f.running[name] {
			status = "running"
		}
		return "Name:   " + name + "\nStatus:    " + status + "\n", nil
	case slices.Equal(args[:2], []string{"buildx", "stop"}):
		f.running[args[2]] = false
	case slices.Equal(args, []string{"buildx", "du"}):
		return total(f.def), nil
	case slices.Equal(args[:2], []string{"buildx", "du"}):
		if err := needRunning(args[3]); err != nil {
			return "", err
		}
		return total(f.held[args[3]]), nil
	case slices.Equal(args[:2], []string{"buildx", "prune"}):
		if err := needRunning(args[3]); err != nil {
			return "", err
		}
		mb, err := strconv.ParseInt(strings.TrimSuffix(args[len(args)-1], "MB"), 10, 64)
		if err != nil {
			f.t.Errorf("prune to %q", args[len(args)-1])
		}
		f.held[args[3]] = min(f.held[args[3]], mb<<20)
	case args[0] == "info":
		return "/var/lib/docker\n", nil
	}
	return "", nil
}

func (f *fakeBuildx) called(prefix string) (out []string) {
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			out = append(out, c)
		}
	}
	return out
}

// builderFixture has git apps by name with builders holding so much, all of
// them stopped, on a disk of size with free left.
func builderFixture(t *testing.T, held map[string]int64, size, free int64) (*reclaimFixture, *fakeBuildx) {
	t.Helper()
	f := newReclaimFixture(t)
	d := &fakeBuildx{t: t, held: map[string]int64{}, running: map[string]bool{}}
	for app, n := range held {
		f.app(app, `{"source":{"type":"git","repo":"https://example.com/x.git"}}`)
		d.held[build.BuilderName(app)] = n
	}
	f.j.runDocker = d.run
	f.j.diskSpace = func(path string) (int64, int64, error) {
		if path != "/var/lib/docker" {
			t.Errorf("sized %q, not Docker's data root", path)
		}
		return size, free, nil
	}
	return f, d
}

// built is app's builder finishing a build that left it holding n.
func (f *fakeBuildx) built(j *Janitor, app string, n int64) {
	name := build.BuilderName(app)
	f.running[name], f.held[name] = true, n
	j.TrimBuilder(context.Background(), app)
	f.running[name] = false
}

// Builders that all fit keep everything; the builder of an app that is gone,
// or no longer built from git, is removed with its network. A stopped one is
// booted to be sized, once, and stopped again.
func TestPruneBuildersWithinBudget(t *testing.T) {
	f, d := builderFixture(t, map[string]int64{"web": gb, "big": 5 * gb}, 200*gb, 120*gb)
	f.app("img", imageSpec)
	d.held["fog-build-gone"], d.held["fog-build-img"] = gb, gb
	d.networks = []string{"fog-build-web", "fog-build-orphan"}

	f.j.pruneBuilders(context.Background())
	for _, gone := range []string{"gone", "img", "orphan"} {
		for _, w := range []string{"buildx rm --force fog-build-" + gone, "network rm fog-build-" + gone} {
			if !slices.Contains(d.calls, w) {
				t.Errorf("missing %q in %q", w, d.calls)
			}
		}
	}
	for _, app := range []string{"web", "big"} {
		if slices.Contains(d.calls, "buildx rm --force fog-build-"+app) {
			t.Errorf("removed %s, a live git app's builder", app)
		}
		if d.running["fog-build-"+app] {
			t.Errorf("%s was left running", app)
		}
	}
	if p := append(d.called("buildx prune"), d.called("builder prune")...); len(p) != 0 {
		t.Errorf("pruned builders that fit: %q", p)
	}
	if got := f.j.builderRecords(); got["web"].Bytes != gb || got["big"].Bytes != 5*gb {
		t.Errorf("sizes kept = %+v", got)
	}

	d.calls = nil
	f.j.pruneBuilders(context.Background())
	if b := d.called("buildx inspect --bootstrap"); len(b) != 0 {
		t.Errorf("booted builders whose size is known: %q", b)
	}
}

// When the caches don't fit, the builder idle the longest gives up its own
// and the ones just used keep all of theirs.
func TestPruneBuildersCutsTheIdleFirst(t *testing.T) {
	// 60GB disk: a budget of 20GB, 18GB once it has to cut.
	f, d := builderFixture(t, map[string]int64{"old": 0, "mid": 0, "new": 0}, 60*gb, 60*gb)
	for _, app := range []string{"old", "mid", "new"} {
		d.built(f.j, app, 7*gb)
		f.now = f.now.Add(24 * time.Hour)
	}
	d.calls = nil
	f.j.pruneBuilders(context.Background())
	want := map[string]int64{"fog-build-new": 7 * gb, "fog-build-mid": 7 * gb, "fog-build-old": 4 * gb}
	for name, n := range want {
		if d.held[name] > n || d.held[name] < n-(1<<20) {
			t.Errorf("%s holds %d, want %d", name, d.held[name], n)
		}
		if d.running[name] {
			t.Errorf("%s was left running", name)
		}
	}
	if b := d.called("buildx inspect --bootstrap"); !slices.Equal(b, []string{"buildx inspect --bootstrap fog-build-old"}) {
		t.Errorf("booted %q, want only the one it cut", b)
	}

	// It built again: now it is the one to keep.
	d.built(f.j, "old", 7*gb)
	f.j.pruneBuilders(context.Background())
	if d.held["fog-build-old"] != 7*gb || d.held["fog-build-mid"] >= 7*gb {
		t.Errorf("after old built again: %v", d.held)
	}
}

// A build's own trim holds it to the ceiling while it runs, and asks for a
// pass over the rest.
func TestTrimBuilder(t *testing.T) {
	f, d := builderFixture(t, map[string]int64{"web": 0}, 200*gb, 120*gb)
	d.built(f.j, "web", 12*gb)
	if d.held["fog-build-web"] != builderCeiling {
		t.Errorf("holds %d, want the ceiling", d.held["fog-build-web"])
	}
	r := f.j.builderRecords()["web"]
	if r.Bytes != builderCeiling || r.built().IsZero() {
		t.Errorf("record = %+v", r)
	}
	select {
	case <-f.j.buildersKick():
	default:
		t.Error("asked for no pass over the builders")
	}
	if len(d.called("buildx stop")) != 0 {
		t.Error("stopped a builder that is the build's to stop")
	}
}

// The app built again while the pass waited for its lock: the cut decided
// before that is not made.
func TestPruneBuildersLeavesOneThatJustBuilt(t *testing.T) {
	f, d := builderFixture(t, map[string]int64{"old": 0, "new": 0}, 30*gb, 30*gb)
	d.built(f.j, "old", 7*gb)
	f.now = f.now.Add(time.Hour)
	d.built(f.j, "new", 7*gb)
	f.now = f.now.Add(time.Hour)
	f.j.AppLock = func(app string, fn func() error) error {
		if app == "old" {
			d.built(f.j, "old", 7*gb)
		}
		return fn()
	}
	f.j.pruneBuilders(context.Background())
	if p := d.called("buildx prune"); len(p) != 0 {
		t.Errorf("cut a builder that had just built: %q", p)
	}
}

func TestBuilderShares(t *testing.T) {
	eq := func(name string, got, want []int64) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %v, want %v", name, got, want)
		}
	}
	eq("all fit", builderShares(50*gb, []int64{5 * gb, gb, 0}), []int64{5 * gb, gb, 0})
	eq("nobody keeps more than the ceiling", builderShares(50*gb, []int64{20 * gb, gb}), []int64{builderCeiling, gb})
	eq("the last ones give way", builderShares(10*gb, []int64{4 * gb, 4 * gb, 4 * gb, gb}), []int64{4 * gb, 4 * gb, gb, 0})
	eq("the newest keeps the floor", builderShares(0, []int64{4 * gb, 4 * gb}), []int64{builderFloor, 0})
	eq("an unmeasured one counts as the ceiling", builderShares(10*gb, []int64{unmeasured, 2 * gb}), []int64{builderCeiling, 2 * gb})
}

// Passes that fail are counted from the first, and one that goes through
// ends the count; fog stopping in the middle of one is not a failure.
func TestBuildersFailing(t *testing.T) {
	f, d := builderFixture(t, map[string]int64{"web": gb}, 200*gb, 120*gb)
	broken := func(ctx context.Context, args ...string) (string, error) {
		if len(args) > 2 && args[2] == "--bootstrap" {
			return "", errors.New("ERROR: cannot start")
		}
		return d.run(ctx, args...)
	}
	f.j.runDocker = broken
	stopping, cancel := context.WithCancel(context.Background())
	cancel()
	f.j.pruneBuilders(stopping)
	if !f.j.BuildersFailing().IsZero() {
		t.Fatal("counted a pass cut short by fog stopping")
	}
	first := f.now
	f.j.pruneBuilders(context.Background())
	f.now = f.now.Add(48 * time.Hour)
	f.j.pruneBuilders(context.Background())
	if got := f.j.BuildersFailing(); got.Unix() != first.Unix() {
		t.Fatalf("failing since %v, want %v", got, first)
	}
	f.j.runDocker = d.run
	f.j.pruneBuilders(context.Background())
	if got := f.j.BuildersFailing(); !got.IsZero() {
		t.Fatalf("still failing since %v", got)
	}
}
