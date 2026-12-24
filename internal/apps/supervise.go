// The exit supervisor: fogd, not Docker, starts again an app container
// that exits. App containers carry no restart policy (RestartPolicy), so
// that Docker never starts one at boot ahead of the storage it binds; what
// a restart policy did for a running app (bring a crashed or OOM-killed
// container back) is done here.
package apps

import (
	"context"
	"time"

	"gitea.lan/matthew/fog/internal/dockerx"
	"gitea.lan/matthew/fog/internal/loop"
)

// SuperviseInterval is how often app containers are looked at for exits:
// the longest a crashed app stays down before its first restart.
const SuperviseInterval = 5 * time.Second

// superviseSettled is how long a container must have run for its exit to
// start a fresh backoff, as Docker's own restart policy does.
const superviseSettled = 10 * time.Second

// superviseMaxBackoff caps the wait between restarts of a container that
// keeps exiting.
const superviseMaxBackoff = time.Minute

// exitState is fogd's tally for one container: how many times it has
// started it again in all (shown with Docker's own count), how many in the
// current run of quick exits, and not before when the next may be.
type exitState struct {
	restarts int
	streak   int
	next     time.Time
}

// SuperviseLoop runs superviseExits every SuperviseInterval.
func (e *Engine) SuperviseLoop(ctx context.Context) {
	loop.Every(ctx, SuperviseInterval, SuperviseInterval, e.superviseExits)
}

// superviseExits starts again each exited container of a running app,
// whatever its exit code, backing off while it keeps exiting quickly.
//
// Left alone:
//   - a container that went down with the host: it is the boot pass's to
//     start, once its storage is up. That is one that exited before fog
//     brought its app up (upSince), or, for an app the pass has not
//     brought up, before the pass finished. The pass takes the apps one
//     at a time and can be at it for a quarter of an hour: an app it has
//     already brought up is supervised from then, not from its end;
//   - a container that isn't of the app's current render (its record),
//     which the boot pass brings up afresh or removes;
//   - an app not meant to run, parked waiting for storage, or busy (its
//     lock held: a deploy, a restore, a power-off);
//   - a container that exited by the time fog last stopped the app on
//     purpose (NoteStopped): a failed restore keeps its app down.
func (e *Engine) superviseExits(ctx context.Context) {
	if e.Docker == nil {
		return
	}
	done := e.bootPassDone.Load()
	cs, err := e.Docker.ListByLabel(ctx, "fog.app")
	if err != nil {
		return
	}
	seen := map[string]bool{}
	recorded := map[string]map[string]bool{}
	now := time.Now()
	for _, c := range cs {
		seen[c.ID] = true
		name := c.Labels["fog.app"]
		if c.State != "exited" || dockerx.FogSystem(c) != "" {
			continue
		}
		if _, parked := e.waiting.Load(name); parked {
			continue
		}
		// Since when an exit of this app's is a crash and not the host
		// going down: the earlier of its own bring-up and the pass's end.
		since := done
		if at, ok := e.upSince.Load(name); ok && (since == 0 || at.(int64) < since) {
			since = at.(int64)
		}
		if since == 0 {
			continue
		}
		if a, err := e.Store.AppByName(name); err != nil || a.DesiredState != "running" {
			continue
		}
		ids, ok := recorded[name]
		if !ok {
			ids = e.recordedContainers(name)
			recorded[name] = ids
		}
		if !ids[c.ID] {
			continue
		}
		var st exitState
		if v, ok := e.supervised.Load(c.ID); ok {
			st = v.(exitState)
		}
		if now.Before(st.next) {
			continue
		}
		d, err := e.Docker.Inspect(ctx, c.ID)
		if err != nil || d.State.Running {
			continue
		}
		started, _ := time.Parse(time.RFC3339Nano, d.State.StartedAt)
		finished, err := time.Parse(time.RFC3339Nano, d.State.FinishedAt)
		if err != nil || finished.UnixNano() <= since {
			continue
		}
		if at, ok := e.stoppedAt.Load(name); ok && finished.UnixNano() <= at.(int64) {
			continue
		}
		unlock, ok := e.tryLock(name)
		if !ok {
			continue
		}
		e.restartExited(ctx, name, c.ID, d.State.ExitCode, d.State.OOMKilled, finished.Sub(started), &st)
		unlock()
		e.supervised.Store(c.ID, st)
	}
	// Containers gone (removed by a deploy or a delete) take their tally.
	e.supervised.Range(func(k, _ any) bool {
		if !seen[k.(string)] {
			e.supervised.Delete(k)
		}
		return true
	})
}

// restartExited starts one exited container, under its app's lock, and
// moves its tally on.
func (e *Engine) restartExited(ctx context.Context, name, id string, code int, oom bool, ran time.Duration, st *exitState) {
	// Asked again under the lock: a stop that took it first has said so.
	if a, err := e.Store.AppByName(name); err != nil || a.DesiredState != "running" {
		return
	}
	if ran >= superviseSettled {
		st.streak = 0
	}
	st.streak++
	st.restarts++
	st.next = time.Now().Add(min(time.Second<<min(st.streak-1, 10), superviseMaxBackoff))
	log := e.Log.Info
	if st.streak >= 5 {
		log = e.Log.Warn
	}
	log("starting a container that exited", "app", name, "container", id,
		"exit", code, "oom", oom, "ran", ran.Round(time.Millisecond), "streak", st.streak)
	if err := e.Docker.Start(ctx, id); err != nil {
		e.Log.Warn("starting a container that exited", "app", name, "container", id, "err", err)
	}
}

// SupervisedRestarts is how many times fogd has started container id again
// since it last saw it come into being — to add to Docker's own count,
// which only knows restarts under a restart policy.
func (e *Engine) SupervisedRestarts(id string) int {
	if v, ok := e.supervised.Load(id); ok {
		return v.(exitState).restarts
	}
	return 0
}
