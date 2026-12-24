package janitor

// Build cache across builders. Each git app builds on a BuildKit builder of
// its own (build.BuilderName), whose cache is that builder's alone — so
// pruning Docker's default builder, as the janitor once did, left every
// app's cache to grow without bound. The cap is now one budget, sized from
// the disk, shared by every builder fog made, and a builder whose app is
// gone goes with its network.
//
// The budget goes to the apps built most recently. A cache is only worth its
// disk to the app that is about to build again, so when they don't all fit,
// the builder idle the longest loses its cache first, and the ones in use
// keep the whole of theirs.
//
// A builder is stopped between builds, and buildx neither sizes nor prunes a
// stopped one. So the size is taken when it is free to take: right after a
// build, while the builder still runs and the deploy holds the app's lock
// (TrimBuilder). It is kept in a setting, and since only a build makes a
// cache grow, it holds until the next one. The pass over all of them
// (pruneBuilders) then boots only a builder it must cut, or has no size for.

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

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

// builderFloor is what the builder built last keeps even when the budget is
// smaller: below it a rebuild loses its base layers and dependency caches,
// and each build pays the whole download again.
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
// counted as holding the ceiling.
const unmeasured int64 = -1

// builderTimeout bounds the work on one builder, so that one that hangs
// costs its own turn and not everyone's after it.
const builderTimeout = 2 * time.Minute

// buildersKey is the setting the builders' sizes are kept in.
const buildersKey = "janitor_builders"

// failingKey is the setting that holds since when every pass over the
// builders has failed in part, RFC3339; empty when the last one didn't.
const failingKey = "janitor_builders_failing"

// BuildersFailing is since when no pass over the builders has gone through
// whole, zero when the last one did.
func (j *Janitor) BuildersFailing() time.Time {
	raw, _ := j.Store.GetSetting(failingKey)
	t, _ := time.Parse(time.RFC3339, raw)
	return t
}

// passed keeps whether a pass over the builders went through whole.
func (j *Janitor) passed(ok bool) {
	since := j.BuildersFailing()
	val := ""
	switch {
	case ok == since.IsZero():
		return // no change
	case !ok:
		val = j.clock().UTC().Format(time.RFC3339)
	}
	if err := j.Store.SetSetting(failingKey, val); err != nil {
		j.Log.Warn("saving how the builders' pass went", "err", err)
	}
}

// builderRecord is what is known of one app's builder between builds.
type builderRecord struct {
	// Bytes is what its cache held when last sized, after a build or a cut.
	Bytes int64 `json:"bytes"`
	// BuiltAt is when it last built, RFC3339.
	BuiltAt string `json:"builtAt"`
}

func (r builderRecord) built() time.Time {
	t, _ := time.Parse(time.RFC3339, r.BuiltAt)
	return t
}

// builderRecords is every builder's record, by app.
func (j *Janitor) builderRecords() map[string]builderRecord {
	j.recordsMu.Lock()
	defer j.recordsMu.Unlock()
	return j.readRecords()
}

func (j *Janitor) readRecords() map[string]builderRecord {
	out := map[string]builderRecord{}
	if raw, err := j.Store.GetSetting(buildersKey); err == nil && raw != "" {
		json.Unmarshal([]byte(raw), &out)
	}
	return out
}

// updateRecords changes the records under their lock: a build finishing and
// the pass over all the builders both write them.
func (j *Janitor) updateRecords(change func(map[string]builderRecord)) {
	j.recordsMu.Lock()
	defer j.recordsMu.Unlock()
	recs := j.readRecords()
	change(recs)
	raw, _ := json.Marshal(recs)
	if err := j.Store.SetSetting(buildersKey, string(raw)); err != nil {
		j.Log.Warn("saving the builders' sizes", "err", err)
	}
}

// builderShares divides budget between builders by what each holds (used,
// in bytes, unmeasured for one that couldn't be sized), answering each
// one's cap in the same order. They are given newest build first, and each
// keeps all it holds, up to the ceiling, until the budget runs out: the
// ones idle the longest are left with what remains, or nothing. The first
// keeps the floor whatever the budget.
//
// When they don't all fit, the cut goes a tenth below the budget, so the
// next build's few hundred megabytes don't have another builder booted and
// cut again.
func builderShares(budget int64, used []int64) []int64 {
	out := make([]int64, len(used))
	var total int64
	for i, n := range used {
		out[i] = min(n, builderCeiling)
		if n == unmeasured {
			out[i] = builderCeiling
		}
		total += out[i]
	}
	if total <= budget {
		return out
	}
	left := budget - budget/10
	for i, want := range out {
		out[i] = min(want, left)
		if i == 0 {
			out[i] = min(want, max(left, builderFloor))
		}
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
// whose network stayed is still found and removed with its app. ok is false
// when buildx didn't answer.
func (j *Janitor) fogBuilders(ctx context.Context) (names []string, ok bool) {
	seen := map[string]bool{}
	add := func(lines string) {
		for _, name := range strings.Fields(lines) {
			name = strings.TrimSuffix(name, "*") // buildx marks the current builder
			if strings.HasPrefix(name, build.BuilderPrefix) && !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}
	}
	if s, err := j.docker(ctx, "buildx", "ls", "--format", "{{.Name}}"); err == nil {
		add(s)
		ok = true
	} else {
		j.Log.Warn("listing builders", "err", err)
	}
	if s, err := j.docker(ctx, "network", "ls", "--filter", "label="+build.BuilderLabel, "--format", "{{.Name}}"); err == nil {
		add(s)
	}
	return names, ok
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

// TrimBuilder sizes app's builder after a build, cutting it to the ceiling
// if it holds more, and has the pass over all the builders run soon. The
// caller holds the app's lock and the builder is running (build.Builder.Trim).
func (j *Janitor) TrimBuilder(ctx context.Context, app string) {
	name := build.BuilderName(app)
	n := j.builderUsage(ctx, name)
	if n > builderCeiling {
		n = j.cutBuilder(ctx, name, builderCeiling)
	}
	builtAt := j.clock().UTC().Format(time.RFC3339)
	j.updateRecords(func(recs map[string]builderRecord) {
		recs[app] = builderRecord{Bytes: n, BuiltAt: builtAt}
	})
	select {
	case j.buildersKick() <- struct{}{}:
	default: // one is already due
	}
}

func (j *Janitor) buildersKick() chan struct{} {
	j.kickOnce.Do(func() { j.kick = make(chan struct{}, 1) })
	return j.kick
}

// pruneBuilders holds the builders to one budget between them, newest build
// first (builderShares), and removes the builders of apps that are gone or
// no longer built from git (the app delete removes its builder, but one that
// failed, or predates that, would otherwise sit there with its cache for
// good). How it went is kept (BuildersFailing), unless fog is stopping.
func (j *Janitor) pruneBuilders(ctx context.Context) {
	ok := j.pruneBuildersOnce(ctx)
	if ctx.Err() == nil {
		j.passed(ok)
	}
}

// pruneBuildersOnce is the pass, answering whether all of it was done.
func (j *Janitor) pruneBuildersOnce(ctx context.Context) bool {
	// Listed before the apps are read: an app made in between then has a
	// builder this pass hasn't seen, not one that looks like nobody's.
	names, ok := j.fogBuilders(ctx)
	list, specs, err := j.live()
	if err != nil {
		j.Log.Warn("listing apps", "err", err)
		return false
	}
	var keep []string // app names
	for _, name := range names {
		app := strings.TrimPrefix(name, build.BuilderPrefix)
		if spec, live := specs[app]; live && spec.Source.Type == "git" {
			keep = append(keep, app)
			continue
		}
		j.docker(ctx, "buildx", "rm", "--force", name)
		if _, err := j.docker(ctx, "network", "rm", name); err == nil {
			j.Log.Info("removed the builder of an app that is gone", "builder", name)
		}
	}

	// One with no size yet (made by an older fog, or whose size couldn't be
	// read) is booted to take it. Its last deploy stands in for its last
	// build.
	recs := j.builderRecords()
	ids := map[string]int64{}
	for _, a := range list {
		ids[a.Name] = a.ID
	}
	for _, app := range keep {
		if r, ok := recs[app]; ok && r.Bytes != unmeasured {
			continue
		}
		builtAt := recs[app].BuiltAt
		if builtAt == "" {
			if d, err := j.Store.ListDeploySummaries(ids[app], 1, 1); err == nil && len(d) > 0 {
				builtAt = d[0].StartedAt
			}
		}
		if !j.onBuilder(ctx, app, recs[app], func(ctx context.Context, name string) int64 {
			return j.builderUsage(ctx, name)
		}, builtAt) {
			ok = false
		}
	}
	recs = j.builderRecords()
	j.updateRecords(func(all map[string]builderRecord) {
		for app := range all {
			if _, live := specs[app]; !live {
				delete(all, app)
			}
		}
	})

	sort.SliceStable(keep, func(a, b int) bool { return recs[keep[a]].built().After(recs[keep[b]].built()) })
	used := make([]int64, len(keep)+1)
	// What they hold between them, counting what can't be sized as
	// nothing: overstating it could only grow the budget past the disk.
	var held int64
	for i, app := range keep {
		used[i] = unmeasured
		if r, ok := recs[app]; ok {
			used[i] = r.Bytes
		}
		held += max(used[i], 0)
	}
	// The default builder (what a build runs on when an app's own can't be
	// had) comes after them all.
	last := len(keep)
	used[last] = j.defaultUsage(ctx)
	held += max(used[last], 0)
	shares := builderShares(j.buildCacheBudget(ctx, held), used)

	for i, app := range keep {
		if used[i] != unmeasured && used[i] <= shares[i] {
			continue
		}
		if !j.onBuilder(ctx, app, recs[app], func(ctx context.Context, name string) int64 {
			n := j.cutBuilder(ctx, name, shares[i])
			j.Log.Info("cut a builder's cache", "builder", name, "from", used[i], "to", n)
			return n
		}, recs[app].BuiltAt) {
			ok = false
		}
	}
	if used[last] == unmeasured || used[last] > shares[last] {
		ok = j.cutDefault(ctx, shares[last]) && ok
	}
	return ok
}

// defaultUsage sizes the default builder's cache.
func (j *Janitor) defaultUsage(ctx context.Context) int64 {
	ctx, cancel := context.WithTimeout(ctx, builderTimeout)
	defer cancel()
	if out, err := j.docker(ctx, "buildx", "du"); err == nil {
		if n, ok := duTotal(out); ok {
			return n
		}
	}
	return unmeasured
}

// cutDefault cuts the default builder's cache down to share. Docker 29
// renamed --keep-storage to --max-used-space; try new, then old.
func (j *Janitor) cutDefault(ctx context.Context, share int64) bool {
	ctx, cancel := context.WithTimeout(ctx, builderTimeout)
	defer cancel()
	if _, err := j.docker(ctx, "builder", "prune", "-f", "--all", "--max-used-space", sizeArg(share)); err != nil {
		if _, err2 := j.docker(ctx, "builder", "prune", "-f", "--all", "--keep-storage", sizeArg(share)); err2 != nil {
			j.Log.Warn("builder prune", "err", err, "fallbackErr", err2)
			return false
		}
	}
	return true
}

// runningRE finds a running node in buildx inspect's description.
var runningRE = regexp.MustCompile(`(?m)^Status:\s+running\s*$`)

// onBuilder runs work on app's builder and records the size it answers,
// with builtAt. It holds the app's lock, so no build starts on the builder
// meanwhile, and boots the builder for it: buildx answers for a stopped one
// only with an error. One that was stopped is stopped again after, for the
// janitor must not leave a builder container running for every git app.
//
// The lock can be a whole deploy in coming. If the builder built something
// since was read, what was decided from it is stale and nothing is done; the
// pass that build asked for decides again. It answers false when the work
// could not be done.
func (j *Janitor) onBuilder(ctx context.Context, app string, was builderRecord, work func(ctx context.Context, name string) int64, builtAt string) bool {
	name := build.BuilderName(app)
	ok := true
	do := func() error {
		if j.builderRecords()[app] != was {
			return nil
		}
		ctx, cancel := context.WithTimeout(ctx, builderTimeout)
		defer cancel()
		var n int64 // no builder any more holds nothing
		if inspect, err := j.docker(ctx, "buildx", "inspect", name); err == nil {
			if !runningRE.MatchString(inspect) {
				defer func() {
					// Also when the work ran out of time.
					ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
					defer cancel()
					if _, err := j.docker(ctx, "buildx", "stop", name); err != nil {
						j.Log.Warn("stopping a builder", "builder", name, "err", err)
						ok = false
					}
				}()
				if _, err := j.docker(ctx, "buildx", "inspect", "--bootstrap", name); err != nil {
					j.Log.Warn("starting a builder", "builder", name, "err", err)
					ok = false
					return nil
				}
			}
			n = work(ctx, name)
			ok = n != unmeasured
		}
		j.updateRecords(func(recs map[string]builderRecord) {
			recs[app] = builderRecord{Bytes: n, BuiltAt: builtAt}
		})
		return nil
	}
	if j.AppLock != nil {
		j.AppLock(app, do)
	} else {
		do()
	}
	return ok
}

// builderUsage sizes a running builder's cache, unmeasured when buildx
// can't say.
func (j *Janitor) builderUsage(ctx context.Context, name string) int64 {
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

// cutBuilder cuts a running builder's cache down to share, answering what
// it then holds.
func (j *Janitor) cutBuilder(ctx context.Context, name string, share int64) int64 {
	// buildx's own prune takes the same pair of flags as docker builder
	// prune, renamed at the same point.
	if _, err := j.docker(ctx, "buildx", "prune", "--builder", name, "-f", "--all", "--max-used-space", sizeArg(share)); err != nil {
		if _, err2 := j.docker(ctx, "buildx", "prune", "--builder", name, "-f", "--all", "--keep-storage", sizeArg(share)); err2 != nil {
			j.Log.Warn("builder prune", "builder", name, "err", err, "fallbackErr", err2)
			return unmeasured
		}
	}
	return j.builderUsage(ctx, name)
}
