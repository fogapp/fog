package janitor

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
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
