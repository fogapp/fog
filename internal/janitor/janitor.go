// Package janitor reclaims disk the rest of Fog no longer references:
// dangling images superseded by re-pulls, unbounded build cache, abandoned
// backup uploads, and orphaned directories left behind by deleted apps or
// edited specs.
// Orphans are reported for the operator to reclaim, and the few that are
// provably safe to lose go on their own after a grace period (reclaim.go).
package janitor

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/backup"
	"gitea.lan/matthew/fog/internal/execx"
	"gitea.lan/matthew/fog/internal/fsx"
	"gitea.lan/matthew/fog/internal/loop"
	"gitea.lan/matthew/fog/internal/store"
)

type Janitor struct {
	Store       *store.Store
	DataDir     string
	BackupsRoot func() string // backup manager owns the layout (it's a setting)
	Log         *slog.Logger
	// PGUpgrading reports a Postgres major upgrade in flight: the cluster it
	// sets aside may yet be put back, so the janitor leaves it alone.
	PGUpgrading func() bool
	// AppLock, when set, runs fn holding the named app's lock — the one a
	// deploy (and so a build) holds. Pruning an app's builder takes it, so
	// the janitor never stops a builder a build has just started on.
	AppLock func(app string, fn func() error) error
	// StoreHas reports whether the backups' incremental store still holds
	// the named snapshot. Nil means no store: only a backup's own directory
	// can vouch for it.
	StoreHas func(snapshot string) bool

	// runDocker, diskSpace and now stand in for docker, statfs and the
	// clock in tests.
	runDocker func(ctx context.Context, args ...string) (string, error)
	diskSpace func(path string) (size, free int64, err error)
	now       func() time.Time

	// recordsMu guards the builders' sizes (builders.go); kick asks for a
	// pass over the builders before the next is due.
	recordsMu sync.Mutex
	kickOnce  sync.Once
	kick      chan struct{}
}

func (j *Janitor) docker(ctx context.Context, args ...string) (string, error) {
	if j.runDocker != nil {
		return j.runDocker(ctx, args...)
	}
	return execx.Output(ctx, "docker", args...)
}

// sweepTimeout bounds one sweep: a wedged docker daemon must not block
// CombinedOutput forever and silently stop the Loop from ever sweeping again.
const sweepTimeout = 5 * time.Minute

// Loop sweeps docker-side garbage on an interval. The first sweep fires a
// few minutes after boot — a daily interval on a box that restarts daily
// would otherwise never reach its first tick, and never prune.
func (j *Janitor) Loop(ctx context.Context, interval time.Duration) {
	loop.Every(ctx, 3*time.Minute, interval, j.sweep)
}

// LoopBuilders holds the builders' caches to their budget: on an interval,
// and after every build (TrimBuilder). It is a loop of its own because a
// builder's turn can wait out a deploy, and the sweep's time limit must not
// be spent on that.
func (j *Janitor) LoopBuilders(ctx context.Context, interval time.Duration) {
	loop.Run(ctx, 3*time.Minute, j.buildersKick(), func(ctx context.Context) time.Duration {
		j.pruneBuilders(ctx)
		return interval
	})
}

func (j *Janitor) sweep(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, sweepTimeout)
	defer cancel()
	j.removeDangling(ctx)
	list, specs, err := j.live()
	if err != nil {
		j.Log.Warn("listing apps", "err", err)
		return
	}
	j.sweepUploads()
	// A count is enough for the log. Sizing every orphan walks whole trees —
	// backup trees on the NAS among them — and only the UI, which shows the
	// sizes, needs to pay for that.
	if count := j.autoReclaim(list, specs); count > 0 {
		j.Log.Info("orphaned directories present", "count", count)
	}
}

// removeDangling deletes the images nothing names any more: what a re-pulled
// :latest/:release tag leaves behind. Docker refuses to touch one a container
// still uses, which is not worth a warning.
//
// One at a time, and not "docker image prune": with Docker's containerd image
// store (its default since 29) a prune ends every pull in progress with "lease
// does not exist". The first sweep is minutes after boot, when a new server is
// installing its first apps, and it took one of them with it.
func (j *Janitor) removeDangling(ctx context.Context) {
	out, err := j.docker(ctx, "image", "ls", "--quiet", "--no-trunc", "--filter", "dangling=true")
	if err != nil {
		j.Log.Warn("listing dangling images", "err", err)
		return
	}
	for _, id := range strings.Fields(out) {
		if _, err := j.docker(ctx, "image", "rm", id); err != nil {
			j.Log.Debug("dangling image kept", "image", id, "err", err)
		}
	}
}

// uploadMaxAge bounds how long a backup upload may sit unconsumed. The
// upload endpoint streams GB-scale artifacts into <data>/uploads, and only
// the create/restore that consumes one deletes it — an upload followed by a
// closed tab would otherwise leak the file forever.
const uploadMaxAge = 24 * time.Hour

// sweepUploads removes abandoned backup uploads: plain files directly under
// <data>/uploads whose mtime is older than uploadMaxAge. Only what the
// upload handler itself writes is eligible — directories and anything
// nested are left alone, and an upload still being streamed keeps a fresh
// mtime, so in-flight files survive.
func (j *Janitor) sweepUploads() {
	dir := filepath.Join(j.DataDir, "uploads")
	ents, err := os.ReadDir(dir)
	if err != nil {
		return // no uploads dir yet — nothing to leak
	}
	cutoff := time.Now().Add(-uploadMaxAge)
	for _, e := range ents {
		if !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		path := filepath.Join(dir, e.Name())
		if err := os.Remove(path); err != nil {
			j.Log.Warn("upload sweep", "path", path, "err", err)
		} else {
			j.Log.Info("removed abandoned upload", "path", path, "bytes", info.Size())
		}
	}
}

// Orphan is a directory no current app accounts for.
type Orphan struct {
	Path      string `json:"path"`
	Kind      string `json:"kind"` // data | volume | backups | builds | postgres
	App       string `json:"app"`  // the (possibly deleted) app it belonged to
	SizeBytes int64  `json:"sizeBytes"`
	// FirstSeen is when the janitor first found it ("" before a sweep has);
	// RemoveAfter is when it goes on its own, if what it needs by then
	// holds (a verified backup, for an app's data), and "" for an orphan
	// only the operator removes.
	FirstSeen   string `json:"firstSeen,omitempty"`
	RemoveAfter string `json:"removeAfter,omitempty"`
}

// Orphans scans Fog's directories against the store and sizes each orphan
// tree for the UI. The sizing walks are the expensive half — an orphan can
// be a NAS-resident backup tree — so callers that only need the paths (see
// Reclaim) use scan directly.
func (j *Janitor) Orphans() ([]Orphan, error) {
	var out []Orphan
	seen := j.loadState().Seen
	err := j.scan(func(path, kind, app string) {
		o := Orphan{Path: path, Kind: kind, App: app, SizeBytes: fsx.DirSize(context.Background(), path), FirstSeen: seen[path]}
		o.RemoveAfter = removeAfter(kind, path, o.FirstSeen)
		out = append(out, o)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// scan enumerates orphaned directories against the store — app dirs without
// an app, volume subdirs no longer in their app's spec, backup and build
// trees for apps that are gone — calling add for each. Enumeration only:
// what an orphan costs on disk is the caller's business.
func (j *Janitor) scan(add func(path, kind, app string)) error {
	_, specs, err := j.live()
	if err != nil {
		return err
	}
	return j.scanSpecs(specs, add)
}

// live is every app with its spec, and the specs by app name.
func (j *Janitor) live() ([]apps.AppWithSpec, map[string]*apps.AppSpec, error) {
	list, err := apps.WithSpecs(j.Store)
	if err != nil {
		return nil, nil, err
	}
	specs := map[string]*apps.AppSpec{}
	for _, a := range list {
		// A spec that won't parse yields an empty one on purpose: the app still
		// exists, so its directories must not be reported as orphans and
		// offered for deletion.
		spec := a.Spec
		if spec == nil {
			spec = &apps.AppSpec{}
		}
		specs[a.Name] = spec
	}
	return list, specs, nil
}

// scanSpecs is scan against specs already read.
func (j *Janitor) scanSpecs(specs map[string]*apps.AppSpec, add func(path, kind, app string)) error {
	// data/<app>: volume data for deleted apps, then per-volume subdirs
	// dropped from a live app's spec.
	for _, ent := range readDir(filepath.Join(j.DataDir, "data")) {
		name := ent.Name()
		spec, live := specs[name]
		if !live {
			add(filepath.Join(j.DataDir, "data", name), "data", name)
			continue
		}
		managed := map[string]bool{}
		for _, v := range spec.AllVolumes() {
			if v.Managed() {
				managed[v.Name] = true
			}
		}
		for _, sub := range readDir(filepath.Join(j.DataDir, "data", name)) {
			if !managed[sub.Name()] {
				add(filepath.Join(j.DataDir, "data", name, sub.Name()), "volume", name)
			}
		}
	}

	// builds/<app>: checkouts for apps that are gone or no longer git-built.
	for _, ent := range readDir(filepath.Join(j.DataDir, "builds")) {
		name := ent.Name()
		if spec, live := specs[name]; !live || spec.Source.Type != "git" {
			add(filepath.Join(j.DataDir, "builds", name), "builds", name)
		}
	}

	// postgres/data.pg<N>: the cluster a Postgres major upgrade set aside.
	// Kept until a verified backup holds the migrated data, or for a while
	// after the upgrade (reclaim.go), unless the operator reclaims it first.
	for _, ent := range readDir(filepath.Join(j.DataDir, "postgres")) {
		if strings.HasPrefix(ent.Name(), "data.pg") {
			add(filepath.Join(j.DataDir, "postgres", ent.Name()), "postgres", "fog-postgres")
		}
	}

	// backups/<app>: snapshots for apps that are gone. The recovery kits and
	// Files snapshots share the root but are no app's, so never orphans.
	if j.BackupsRoot != nil {
		root := j.BackupsRoot()
		for _, ent := range readDir(root) {
			name := ent.Name()
			if backup.IsReservedDir(name) {
				continue
			}
			if _, live := specs[name]; !live {
				add(filepath.Join(root, name), "backups", name)
			}
		}
	}
	return nil
}

// Reclaim deletes one reported orphan. The path must match a fresh scan —
// this endpoint can only ever remove what the orphan scan itself identifies.
// Membership only: validating one path must not re-walk the size of every
// orphan tree (some live on the NAS).
func (j *Janitor) Reclaim(path string) error {
	known := false
	if err := j.scan(func(p, _, _ string) {
		if p == path {
			known = true
		}
	}); err != nil {
		return err
	}
	if !known {
		return fmt.Errorf("%q is not a known orphan", path)
	}
	return os.RemoveAll(path)
}

// readDir lists subdirectories, tolerating a missing parent.
func readDir(dir string) []os.DirEntry {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var dirs []os.DirEntry
	for _, e := range ents {
		if e.IsDir() {
			dirs = append(dirs, e)
		}
	}
	return dirs
}
