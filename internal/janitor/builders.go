package janitor

// Build cache across builders. Each git app builds on a BuildKit builder of
// its own (build.BuilderName), whose cache is that builder's alone — so
// pruning Docker's default builder, as the janitor once did, left every
// app's cache to grow without bound. The cap is now one budget, sized from
// the disk, shared by every builder fog made, and a builder whose app is
// gone goes with its network.
//
// The budget is shared by need, not split evenly. Most builders hold far
// less than an even share (a Go app's is a few hundred MB), and an even
// split stranded what they left: with sixteen builders on a 200GB disk each
// was cut to 2.9GB, just under what a Rails build with a Node stage and its
// cache mounts holds, so every sweep took layers its next build ran again.
// Each builder is measured first; one under its share keeps what it has and
// isn't touched, and what it leaves goes to the ones that hold more.

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/build"
	"gitea.lan/matthew/fog/internal/fsx"
)

// The build cache budget is what every builder fog made may hold between
// them: the default one and each app's own. It is sized from the disk
// Docker keeps its data on — a third of it, but never more than half of
// what would be free without the caches, so a filling disk takes the caches
// down with it — and is never less than minBuildCacheBudget.
//
// "Without the caches": the caches' own bytes are space a prune can give
// back, not space that is gone. Measured as plain free space, the budget
// shrank as the caches grew into it. With seventeen builders holding about
// 49GB on a 193GB disk, half of what was free came to 45GB, and every sweep
// cut the largest builders back below their working set. A quarter of the
// disk was just as tight. The layers a sweep evicts first are the ones a
// cache hit further down does not mark as used: the apt and bundle layers
// that are the slowest to build again. A fixed 5GB, split sixteen ways, cut
// every builder below what one Rails build uses (about 3GB with its
// exported blobs), and each prune then evicted the very apt and bundle
// layers the next build needed.
const minBuildCacheBudget int64 = 5 << 30

// builderFloor is the least one builder is cut to, however many share the
// budget: below it a rebuild loses its base layers and dependency caches,
// and each build pays the whole download again. With many large builders
// the floor wins and the total goes over the budget — slower builds would
// cost more than the disk.
const builderFloor int64 = 1 << 30

// builderCeiling is the most one builder keeps, however large the disk and
// however little the others hold: a heavy build's working set (a Rails app
// with a Node stage, its exported blobs and its cache mounts) is 3 to 5GB,
// and past twice that a builder only holds layers of builds long gone.
const builderCeiling int64 = 8 << 30

// cacheBudget sizes the budget from the filesystem's size, its free bytes,
// and what the build caches hold now.
func cacheBudget(size, free, held int64) int64 {
	return max(min(size/3, (free+held)/2), minBuildCacheBudget)
}

// unmeasured is the usage of a builder whose cache couldn't be sized: it is
// counted as holding the ceiling, and pruned to whatever share that earns.
const unmeasured int64 = -1

// builderShares divides budget between builders by what each holds (used,
// in bytes, unmeasured for one that couldn't be sized), answering each
// one's cap in the same order. The smallest are served first: a builder
// holding less than an even split of what is left keeps exactly that, and
// the rest of its split passes to the ones after it. So the builders that
// hold the most divide what the small ones leave, evenly, between the
// floor and the ceiling.
func builderShares(budget int64, used []int64) []int64 {
	want := func(i int) int64 {
		if used[i] == unmeasured {
			return builderCeiling
		}
		return min(used[i], builderCeiling)
	}
	order := make([]int, len(used))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return want(order[a]) < want(order[b]) })
	out := make([]int64, len(used))
	left := budget
	for n, i := range order {
		even := max(left/int64(len(order)-n), builderFloor)
		// Cut, if it holds more, to the even split: never under the floor,
		// and never over the ceiling, which want already keeps to.
		out[i] = min(want(i), even)
		left = max(left-out[i], 0)
	}
	return out
}

// buildCacheBudget sizes the budget from the disk under Docker's data root
// as it is now; when that can't be read, the least budget.
func (j *Janitor) buildCacheBudget(ctx context.Context, held int64) int64 {
	root, err := j.docker(ctx, "info", "--format", "{{.DockerRootDir}}")
	if root = strings.TrimSpace(root); err != nil || root == "" {
		return minBuildCacheBudget
	}
	space := func(path string) (int64, int64, error) {
		total, avail, err := fsx.DiskSpace(path)
		return int64(total), int64(avail), err
	}
	if j.diskSpace != nil {
		space = j.diskSpace
	}
	size, free, err := space(root)
	if err != nil {
		j.Log.Warn("sizing the build cache budget", "root", root, "err", err)
		return minBuildCacheBudget
	}
	return cacheBudget(size, free, held)
}

// sizeArg renders bytes the way docker's size flags read them.
func sizeArg(b int64) string { return fmt.Sprintf("%dMB", b>>20) }

// fogBuilders names every builder fog made: what buildx lists, and what the
// builders' labelled networks say, so a builder whose container is gone but
// whose network stayed is still found and removed with its app.
func (j *Janitor) fogBuilders(ctx context.Context) []string {
	seen := map[string]bool{}
	var out []string
	add := func(lines string) {
		for _, name := range strings.Fields(lines) {
			name = strings.TrimSuffix(name, "*") // buildx marks the current builder
			if strings.HasPrefix(name, build.BuilderPrefix) && !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
	}
	if s, err := j.docker(ctx, "buildx", "ls", "--format", "{{.Name}}"); err == nil {
		add(s)
	} else {
		j.Log.Warn("listing builders", "err", err)
	}
	if s, err := j.docker(ctx, "network", "ls", "--filter", "label="+build.BuilderLabel, "--format", "{{.Name}}"); err == nil {
		add(s)
	}
	return out
}

// duTotalRE finds the total in buildx du's listing: "Total:  2.646GB".
var duTotalRE = regexp.MustCompile(`(?m)^Total:\s+([0-9.]+)\s*([kKMGT]?)(i?)B\s*$`)

// duTotal reads the bytes a builder's cache holds from buildx du's output.
func duTotal(out string) (int64, bool) {
	m := duTotalRE.FindStringSubmatch(out)
	if m == nil {
		return 0, false
	}
	n, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, false
	}
	// Docker prints decimal units (GB); a binary one (GiB) is read as such.
	base := 1000.0
	if m[3] == "i" {
		base = 1024
	}
	exp := map[string]float64{"": 0, "k": 1, "m": 2, "g": 3, "t": 4}[strings.ToLower(m[2])]
	return int64(n * math.Pow(base, exp)), true
}

// pruneBuilders holds the builders to one budget between them, shared by
// what each holds (builderShares), and removes the builders of apps that
// are gone or no longer built from git (the app delete removes its builder,
// but one that failed, or predates that, would otherwise sit there with its
// cache for good).
func (j *Janitor) pruneBuilders(ctx context.Context, specs map[string]*apps.AppSpec) {
	var keep []string
	for _, name := range j.fogBuilders(ctx) {
		app := strings.TrimPrefix(name, build.BuilderPrefix)
		if spec, live := specs[app]; live && spec.Source.Type == "git" {
			keep = append(keep, name)
			continue
		}
		j.docker(ctx, "buildx", "rm", "--force", name)
		if _, err := j.docker(ctx, "network", "rm", name); err == nil {
			j.Log.Info("removed the builder of an app that is gone", "builder", name)
		}
	}
	locked := func(name string, fn func()) {
		if j.AppLock != nil {
			j.AppLock(strings.TrimPrefix(name, build.BuilderPrefix), func() error { fn(); return nil })
		} else {
			fn()
		}
	}

	// What each holds: the apps' builders, then the default one (what a
	// build runs on when an app's own can't be had), last in used.
	used := make([]int64, len(keep)+1)
	for i, name := range keep {
		locked(name, func() { used[i] = j.builderUsage(ctx, name) })
	}
	used[len(keep)] = unmeasured
	if out, err := j.docker(ctx, "buildx", "du"); err == nil {
		if n, ok := duTotal(out); ok {
			used[len(keep)] = n
		}
	}
	// What they hold between them, counting what can't be sized as
	// nothing: overstating it could only grow the budget past the disk.
	var held int64
	for _, n := range used {
		held += max(n, 0)
	}
	shares := builderShares(j.buildCacheBudget(ctx, held), used)

	// One within its share is left alone: there is nothing to cut, and a
	// prune to a cap it is already under could only take what it needs.
	// Docker 29 renamed --keep-storage to --max-used-space; try new, then
	// old.
	if d := len(keep); used[d] == unmeasured || used[d] > shares[d] {
		share := sizeArg(shares[d])
		if _, err := j.docker(ctx, "builder", "prune", "-f", "--all", "--max-used-space", share); err != nil {
			if _, err2 := j.docker(ctx, "builder", "prune", "-f", "--all", "--keep-storage", share); err2 != nil {
				j.Log.Warn("builder prune", "err", err, "fallbackErr", err2)
			}
		}
	}
	for i, name := range keep {
		if used[i] != unmeasured && used[i] <= shares[i] {
			continue
		}
		locked(name, func() { j.pruneBuilder(ctx, name, sizeArg(shares[i])) })
	}
}

// runningRE finds a running node in buildx inspect's description.
var runningRE = regexp.MustCompile(`(?m)^Status:\s+running\s*$`)

// builderUsage sizes one app's builder's cache: 0 for one with no container
// (it holds nothing), unmeasured when buildx can't say. Like a prune, du
// boots a stopped builder, so one that was stopped is stopped again after.
// The caller holds the app's lock (AppLock).
func (j *Janitor) builderUsage(ctx context.Context, name string) int64 {
	inspect, err := j.docker(ctx, "buildx", "inspect", name)
	if err != nil {
		return 0
	}
	if !runningRE.MatchString(inspect) {
		defer j.docker(ctx, "buildx", "stop", name)
	}
	out, err := j.docker(ctx, "buildx", "du", "--builder", name)
	if err != nil {
		j.Log.Warn("sizing a builder's cache", "builder", name, "err", err)
		return unmeasured
	}
	n, ok := duTotal(out)
	if !ok {
		j.Log.Warn("sizing a builder's cache: no total in buildx du's output", "builder", name)
		return unmeasured
	}
	return n
}

// pruneBuilder cuts one app's builder down to share. buildx boots a stopped
// builder to prune it, so one that was stopped is stopped again after: the
// janitor must not leave a builder container running for every git app.
// The caller holds the app's lock (AppLock), so no build starts on the
// builder between the inspect and that stop.
func (j *Janitor) pruneBuilder(ctx context.Context, name, share string) {
	inspect, err := j.docker(ctx, "buildx", "inspect", name)
	if err != nil {
		return // no builder container any more: no cache to prune
	}
	wasRunning := runningRE.MatchString(inspect)
	// buildx's own prune takes the same pair of flags as docker builder
	// prune, renamed at the same point.
	if _, err := j.docker(ctx, "buildx", "prune", "--builder", name, "-f", "--all", "--max-used-space", share); err != nil {
		if _, err2 := j.docker(ctx, "buildx", "prune", "--builder", name, "-f", "--all", "--keep-storage", share); err2 != nil {
			j.Log.Warn("builder prune", "builder", name, "err", err, "fallbackErr", err2)
		}
	}
	if !wasRunning {
		j.docker(ctx, "buildx", "stop", name)
	}
}
