package janitor

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gitea.lan/matthew/fog/internal/pg"
	"gitea.lan/matthew/fog/internal/store"
	"gitea.lan/matthew/fog/internal/store/storetest"
)

type reclaimFixture struct {
	t       *testing.T
	st      *store.Store
	dataDir string
	backups string
	j       *Janitor
	now     time.Time
}

func newReclaimFixture(t *testing.T) *reclaimFixture {
	t.Helper()
	st, err := storetest.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	f := &reclaimFixture{t: t, st: st, dataDir: t.TempDir(), now: time.Now()}
	f.backups = filepath.Join(f.dataDir, "backups")
	f.j = &Janitor{
		Store:       st,
		DataDir:     f.dataDir,
		BackupsRoot: func() string { return f.backups },
		Log:         slog.New(slog.NewTextHandler(os.Stderr, nil)),
		now:         func() time.Time { return f.now },
	}
	return f
}

func (f *reclaimFixture) mk(parts ...string) string {
	f.t.Helper()
	p := filepath.Join(parts...)
	if err := os.MkdirAll(p, 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p, "f"), []byte("data"), 0o644); err != nil {
		f.t.Fatal(err)
	}
	return p
}

func (f *reclaimFixture) app(name, spec string) *store.App {
	f.t.Helper()
	a, err := f.st.CreateApp(name)
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.st.CreateRevision(a.ID, spec, "", "t"); err != nil {
		f.t.Fatal(err)
	}
	return a
}

// backup records a backup of app with its files on disk, verified or not.
func (f *reclaimFixture) backup(a *store.App, at time.Time, ok bool) string {
	f.t.Helper()
	dir := f.mk(f.backups, a.Name, at.UTC().Format("20060102T150405"))
	if err := os.WriteFile(filepath.Join(dir, "artifact.tar"), []byte("tar"), 0o600); err != nil {
		f.t.Fatal(err)
	}
	id, err := f.st.CreateArtifactBackupAt(a.ID, "manual", dir, 3, "fog-backup/1", "", "", at.UTC().Format(time.RFC3339))
	if err != nil {
		f.t.Fatal(err)
	}
	if ok {
		if err := f.st.SetBackupVerified(id); err != nil {
			f.t.Fatal(err)
		}
	}
	return dir
}

func (f *reclaimFixture) sweep() {
	f.t.Helper()
	list, specs, err := f.j.live()
	if err != nil {
		f.t.Fatal(err)
	}
	f.j.autoReclaim(list, specs)
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

const imageSpec = `{"source":{"type":"image","image":"x:1"}}`

// A deleted app's build checkout goes 30 days after it was first seen; its
// data goes then only if a verified backup of it is still on disk, which
// the janitor remembered from while the app lived. Its backups, and a
// volume dropped from a live app, are never removed automatically.
func TestAutoReclaimAppOrphans(t *testing.T) {
	f := newReclaimFixture(t)
	keep := f.app("keep", `{"source":{"type":"image","image":"x:1"},"volumes":[{"name":"config","mount":"/config"}]}`)
	backed := f.app("backed", imageSpec)
	bare := f.app("bare", imageSpec)
	f.backup(backed, f.now.Add(-time.Hour), true)
	f.backup(bare, f.now.Add(-time.Hour), false) // never verified

	dropped := f.mk(f.dataDir, "data", "keep", "olddisk")
	checkout := f.mk(f.dataDir, "builds", "gone")
	backedData := f.mk(f.dataDir, "data", "backed")
	bareData := f.mk(f.dataDir, "data", "bare")
	_ = keep

	f.sweep() // remembers backed's verified backup; nothing is an orphan yet but two
	for _, a := range []*store.App{backed, bare} {
		if err := f.st.DeleteApp(a.ID); err != nil {
			t.Fatal(err)
		}
	}
	f.sweep() // the deleted apps' data is seen now

	orphans, err := f.j.Orphans()
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range orphans {
		if o.FirstSeen == "" {
			t.Errorf("%s has no first-seen time", o.Path)
		}
		if wantAuto := o.Kind == "builds" || o.Kind == "data"; wantAuto != (o.RemoveAfter != "") {
			t.Errorf("%s (%s): removeAfter %q", o.Path, o.Kind, o.RemoveAfter)
		}
	}

	f.now = f.now.Add(29 * 24 * time.Hour)
	f.sweep()
	for _, p := range []string{checkout, backedData, bareData, dropped} {
		if !exists(p) {
			t.Fatalf("%s went before its 30 days", p)
		}
	}

	f.now = f.now.Add(2 * 24 * time.Hour)
	f.sweep()
	if exists(checkout) {
		t.Error("the build checkout outlived its 30 days")
	}
	if exists(backedData) {
		t.Error("data with a verified backup outlived its 30 days")
	}
	if !exists(bareData) {
		t.Error("data with no verified backup was removed")
	}
	if !exists(dropped) {
		t.Error("a volume dropped from a live app was removed")
	}
	if !exists(filepath.Join(f.backups, "backed")) {
		t.Error("a deleted app's backups were removed")
	}
	// Restarting is reading the setting again: the clocks were kept there.
	if seen := f.j.loadState().Seen; seen[bareData] == "" || seen[dropped] == "" {
		t.Errorf("first-seen times not kept: %v", seen)
	}
	if _, ok := f.j.loadState().Verified["backed"]; ok {
		t.Error("a deleted app's backup is still remembered after its data went")
	}
}

// The verified backup that vouches for a deleted app's data must still be
// there when the data goes: one removed since vouches for nothing.
func TestAutoReclaimNeedsBackupOnDisk(t *testing.T) {
	f := newReclaimFixture(t)
	a := f.app("gone", imageSpec)
	dir := f.backup(a, f.now.Add(-time.Hour), true)
	data := f.mk(f.dataDir, "data", "gone")
	f.sweep()
	f.st.DeleteApp(a.ID)
	f.sweep()
	os.RemoveAll(dir)
	f.now = f.now.Add(31 * 24 * time.Hour)
	f.sweep()
	if !exists(data) {
		t.Fatal("data was removed with its backup gone")
	}
}

// A backup that graduated to the incremental store keeps no directory of
// its own: its snapshot in the store is what vouches for the deleted app's
// data, for as long as the store still holds it.
func TestAutoReclaimTrustsABackupInTheStore(t *testing.T) {
	for _, held := range []bool{true, false} {
		f := newReclaimFixture(t)
		f.j.StoreHas = func(id string) bool { return held && id == "snap-1" }
		a := f.app("gone", imageSpec)
		at := f.now.Add(-time.Hour).UTC().Format(time.RFC3339)
		id, err := f.st.CreateArtifactBackupAt(a.ID, "manual", filepath.Join(f.backups, "gone", "retired"), 3, "fog-backup/1", "", "", at)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.st.SetBackupStore(id, "snap-1", at, ""); err != nil {
			t.Fatal(err)
		}
		data := f.mk(f.dataDir, "data", "gone")
		f.sweep()
		f.st.DeleteApp(a.ID)
		f.sweep()
		f.now = f.now.Add(31 * 24 * time.Hour)
		f.sweep()
		if exists(data) == held {
			t.Fatalf("store holds the snapshot = %v, data still there = %v", held, exists(data))
		}
	}
}

// markComplete writes what a finished upgrade leaves in the cluster it set
// aside (pg.markUpgradeComplete).
func markComplete(t *testing.T, dir string, at time.Time) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "fog-upgrade-complete"), []byte(at.UTC().Format(time.RFC3339)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := pg.UpgradeCompletedAt(dir); !ok {
		t.Fatal("pg doesn't read the marker this test writes")
	}
}

// A cluster an upgrade set aside and marked complete goes once every app
// on the cluster has a verified backup taken after it was first seen, or
// after 14 days without one — and never while an upgrade runs.
func TestAutoReclaimPostgres(t *testing.T) {
	f := newReclaimFixture(t)
	pgSpec := `{"source":{"type":"image","image":"x:1"},"needs":{"postgres":{"databases":["db"]}}}`
	one := f.app("one", pgSpec)
	two := f.app("two", pgSpec)
	retired := f.mk(f.dataDir, "postgres", "data.pg16")
	markComplete(t, retired, f.now)

	upgrading := true
	f.j.PGUpgrading = func() bool { return upgrading }
	f.sweep()
	if _, ok := f.j.loadState().Seen[retired]; ok {
		t.Fatal("the clock started on a cluster mid-upgrade")
	}
	upgrading = false
	f.sweep()

	f.now = f.now.Add(time.Hour)
	f.backup(one, f.now, true)
	f.backup(two, f.now, false) // two's isn't verified yet
	f.sweep()
	if !exists(retired) {
		t.Fatal("removed with one app's backup unverified")
	}
	f.backup(two, f.now.Add(time.Minute), true)
	upgrading = true
	f.sweep()
	if !exists(retired) {
		t.Fatal("removed while an upgrade runs")
	}
	upgrading = false
	f.sweep()
	if exists(retired) || exists(retired+".reclaiming") {
		t.Fatal("still there with every app backed up and verified since")
	}

	// With no verified backup since, the clock alone decides.
	again := f.mk(f.dataDir, "postgres", "data.pg17")
	markComplete(t, again, f.now)
	f.sweep()
	f.now = f.now.Add(13 * 24 * time.Hour)
	f.sweep()
	if !exists(again) {
		t.Fatal("removed before 14 days")
	}
	f.now = f.now.Add(2 * 24 * time.Hour)
	f.sweep()
	if exists(again) {
		t.Fatal("still there after 14 days")
	}
}

// A cluster with no completion mark is never reclaimed on its own: an
// upgrade interrupted after setting it aside leaves the live cluster to be
// recreated empty, so it may hold the only copy, and newer backups (of the
// empty databases) vouch for nothing. A failed attempt a rollback moved
// aside has no mark either.
func TestAutoReclaimPostgresNeedsACompletedUpgrade(t *testing.T) {
	f := newReclaimFixture(t)
	pgSpec := `{"source":{"type":"image","image":"x:1"},"needs":{"postgres":{"databases":["db"]}}}`
	one := f.app("one", pgSpec)
	interrupted := f.mk(f.dataDir, "postgres", "data.pg16")
	failed := f.mk(f.dataDir, "postgres", "data.pg17.failed-20260101-000000")
	f.sweep()
	f.now = f.now.Add(time.Hour)
	f.backup(one, f.now, true)
	f.sweep()
	f.now = f.now.Add(60 * 24 * time.Hour)
	f.sweep()
	if !exists(interrupted) || !exists(failed) {
		t.Fatal("an unmarked cluster was reclaimed without the operator")
	}
}

// The builders share one budget by what each holds: one over its share is
// pruned to it and, if it was stopped, stopped again after; one within its
// share is left alone; and the builder of an app that is gone is removed
// with its network.
func TestPruneBuilders(t *testing.T) {
	f := newReclaimFixture(t)
	f.app("web", `{"source":{"type":"git","repo":"https://example.com/web.git"}}`)
	f.app("big", `{"source":{"type":"git","repo":"https://example.com/big.git"}}`)
	f.app("img", imageSpec)
	var mu sync.Mutex
	var calls []string
	f.j.runDocker = func(_ context.Context, args ...string) (string, error) {
		mu.Lock()
		calls = append(calls, strings.Join(args, " "))
		mu.Unlock()
		switch {
		case slices.Equal(args[:2], []string{"buildx", "ls"}):
			return "default*\nfog-build-web\nfog-build-big\nfog-build-gone\nfog-build-img", nil
		case slices.Equal(args[:2], []string{"network", "ls"}):
			return "fog-build-web\nfog-build-orphan", nil
		case slices.Equal(args[:2], []string{"buildx", "inspect"}):
			return "Name:   " + args[2] + "\nNodes:\nName:      " + args[2] + "0\nStatus:    stopped\n", nil
		case slices.Equal(args, []string{"buildx", "du", "--builder", "fog-build-web"}):
			return "ID\tRECLAIMABLE\tSIZE\tLAST ACCESSED\nabc\ttrue\t270.9MB\t5 days ago\nReclaimable:\t300MB\nTotal:\t\t300MB\n", nil
		case slices.Equal(args, []string{"buildx", "du", "--builder", "fog-build-big"}):
			return "Reclaimable:\t12GB\nTotal:\t\t12GB\n", nil
		case slices.Equal(args, []string{"buildx", "du"}):
			return "Reclaimable:\t0B\nTotal:\t\t0B\n", nil
		case args[0] == "info":
			return "/var/lib/docker\n", nil
		}
		return "", nil
	}
	// A 200GB disk with 120GB free: a quarter of it is the budget.
	f.j.diskSpace = func(path string) (int64, int64, error) {
		if path != "/var/lib/docker" {
			t.Errorf("sized %q, not Docker's data root", path)
		}
		return 200 << 30, 120 << 30, nil
	}
	_, specs, err := f.j.live()
	if err != nil {
		t.Fatal(err)
	}
	f.j.pruneBuilders(context.Background(), specs)

	ceiling := sizeArg(builderCeiling)
	want := []string{
		"buildx rm --force fog-build-gone", "network rm fog-build-gone",
		"buildx rm --force fog-build-img", "network rm fog-build-img",
		"buildx rm --force fog-build-orphan", "network rm fog-build-orphan",
		"buildx prune --builder fog-build-big -f --all --max-used-space " + ceiling,
		"buildx stop fog-build-big",
		// Sizing booted it too.
		"buildx stop fog-build-web",
	}
	for _, w := range want {
		if !slices.Contains(calls, w) {
			t.Errorf("missing %q in %q", w, calls)
		}
	}
	for _, c := range calls {
		if strings.Contains(c, "rm") && (strings.Contains(c, "fog-build-web") || strings.Contains(c, "fog-build-big")) {
			t.Errorf("removed a live git app's builder: %q", c)
		}
		if strings.Contains(c, "prune --builder fog-build-web") || strings.HasPrefix(c, "builder prune") {
			t.Errorf("pruned a builder within its share: %q", c)
		}
	}
}

// A builder whose cache can't be sized is still pruned, to the share the
// ceiling earns it.
func TestPruneBuildersUnmeasured(t *testing.T) {
	f := newReclaimFixture(t)
	f.app("web", `{"source":{"type":"git","repo":"https://example.com/web.git"}}`)
	var calls []string
	f.j.runDocker = func(_ context.Context, args ...string) (string, error) {
		calls = append(calls, strings.Join(args, " "))
		switch {
		case slices.Equal(args[:2], []string{"buildx", "ls"}):
			return "fog-build-web", nil
		case slices.Equal(args[:2], []string{"buildx", "inspect"}):
			return "Status:    running\n", nil
		case slices.Equal(args[:2], []string{"buildx", "du"}):
			return "", errors.New("du: unknown command")
		case args[0] == "info":
			return "/var/lib/docker\n", nil
		}
		return "", nil
	}
	f.j.diskSpace = func(string) (int64, int64, error) { return 200 << 30, 120 << 30, nil }
	_, specs, err := f.j.live()
	if err != nil {
		t.Fatal(err)
	}
	f.j.pruneBuilders(context.Background(), specs)
	ceiling := sizeArg(builderCeiling)
	for _, w := range []string{
		"builder prune -f --all --max-used-space " + ceiling,
		"buildx prune --builder fog-build-web -f --all --max-used-space " + ceiling,
	} {
		if !slices.Contains(calls, w) {
			t.Errorf("missing %q in %q", w, calls)
		}
	}
	if slices.Contains(calls, "buildx stop fog-build-web") {
		t.Error("stopped a builder that was running")
	}
}

func TestBuilderShares(t *testing.T) {
	const gb = int64(1) << 30
	eq := func(name string, got, want []int64) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %v, want %v", name, got, want)
		}
	}
	// The box this was written for: sixteen builders and the default one
	// on a 50GB budget, an even split of 2.9GB, and one Rails app that
	// needs more. The small ones keep what they have; it keeps all of its.
	used := []int64{5 * gb}
	for range 16 {
		used = append(used, gb/2)
	}
	got := builderShares(50*gb, used)
	if got[0] != 5*gb || got[1] != gb/2 {
		t.Errorf("a large builder among small ones: got %d and %d, want all it holds and all they hold", got[0], got[1])
	}
	eq("nobody keeps more than the ceiling", builderShares(50*gb, []int64{20 * gb, gb}), []int64{builderCeiling, gb})
	eq("the large ones split what the small one leaves", builderShares(11*gb, []int64{7 * gb, gb, 6 * gb}), []int64{5 * gb, gb, 5 * gb})
	eq("the floor wins over the budget", builderShares(3*gb, []int64{4 * gb, 4 * gb, 4 * gb, 4 * gb}), []int64{gb, gb, gb, gb})
	eq("an unmeasured one counts as the ceiling", builderShares(10*gb, []int64{unmeasured, 2 * gb}), []int64{builderCeiling, 2 * gb})
	eq("an empty builder is cut to nothing", builderShares(10*gb, []int64{0}), []int64{0})
}

func TestDuTotal(t *testing.T) {
	for _, c := range []struct {
		out  string
		want int64
	}{
		{"abc\ttrue\t789.1MB\t5 days ago\nReclaimable:\t2.646GB\nTotal:\t\t2.646GB\n", 2646000000},
		{"Total:        270.9MB\n", 270900000},
		{"Total:\t12kB\n", 12000},
		{"Total:\t0B\n", 0},
		{"Total:\t1.5GiB\n", 3 << 29},
	} {
		if got, ok := duTotal(c.out); !ok || got != c.want {
			t.Errorf("%q: got %d (%v), want %d", c.out, got, ok, c.want)
		}
	}
	if _, ok := duTotal("ERROR: no builder\n"); ok {
		t.Error("read a total where there is none")
	}
}

func TestCacheBudget(t *testing.T) {
	for _, c := range []struct {
		name                   string
		size, free, held, want int64
	}{
		{"a third of a roomy disk", 300 << 30, 240 << 30, 0, 100 << 30},
		{"half of what is free on a fuller one", 200 << 30, 60 << 30, 0, 30 << 30},
		// What the caches hold could be freed, so it counts as free: the
		// budget does not shrink because the caches grew into it.
		{"the caches' own bytes count as free", 192 << 30, 91 << 30, 49 << 30, 64 << 30},
		{"never under the least budget", 32 << 30, 4 << 30, 0, minBuildCacheBudget},
	} {
		if got := cacheBudget(c.size, c.free, c.held); got != c.want {
			t.Errorf("%s: got %d, want %d", c.name, got, c.want)
		}
	}
}

// With Docker's data root unreadable, the budget is the least one.
func TestBuildCacheBudgetFallsBack(t *testing.T) {
	j := &Janitor{Log: slog.New(slog.DiscardHandler)}
	j.runDocker = func(context.Context, ...string) (string, error) { return "", errors.New("no daemon") }
	if got := j.buildCacheBudget(context.Background(), 0); got != minBuildCacheBudget {
		t.Errorf("got %d, want the least budget", got)
	}
	j.runDocker = func(context.Context, ...string) (string, error) { return "/var/lib/docker", nil }
	j.diskSpace = func(string) (int64, int64, error) { return 0, 0, errors.New("statfs") }
	if got := j.buildCacheBudget(context.Background(), 0); got != minBuildCacheBudget {
		t.Errorf("got %d, want the least budget", got)
	}
}
