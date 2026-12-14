// Operations over several apps at once, run when something they share
// changes underneath them: the Files root, a NAS share, the Postgres
// cluster, or a recovery from the offsite locker.
package apps

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"gitea.lan/matthew/fog/internal/execx"
	"gitea.lan/matthew/fog/internal/store"
)

// PostgresUpgradeActor is who the audit log says stopped and started the
// database-backed apps around a Postgres major upgrade.
const PostgresUpgradeActor = "postgres-upgrade"

// filesApps names the running apps that mount a Files folder.
func (e *Engine) filesApps() ([]string, error) {
	list, err := WithRunningSpecs(e.Store)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, a := range list {
		if a.DesiredState != "running" || a.Spec == nil || len(a.Spec.FilesVolumes()) == 0 {
			continue
		}
		out = append(out, a.Name)
	}
	return out, nil
}

// RedeployFilesApps redeploys, each on its own goroutine, every running app
// that mounts a Files folder, so its compose file binds the folder where it
// is now. Called after the Files root moves. It returns once every deploy
// has, so a caller that counts it (fogd's shutdown) counts them too.
func (e *Engine) RedeployFilesApps(ctx context.Context) {
	names, err := e.filesApps()
	if err != nil {
		return
	}
	var wg sync.WaitGroup
	for _, name := range names {
		e.Log.Info("redeploying app: its Files folders moved with the root", "app", name)
		wg.Go(func() {
			if err := e.Deploy(ctx, name, 0, "system"); err != nil {
				e.Log.Warn("redeploy after files root move", "app", name, "err", err)
			}
		})
	}
	wg.Wait()
}

// appsUnder names the running apps with a volume on or below mountPoint.
func (e *Engine) appsUnder(mountPoint string) ([]string, error) {
	list, err := WithRunningSpecs(e.Store)
	if err != nil {
		return nil, err
	}
	root := e.filesRoot()
	var out []string
	for _, a := range list {
		if a.DesiredState != "running" || a.Spec == nil {
			continue
		}
		for _, p := range a.Spec.HostPaths(root) {
			if mountPoint == "" || p == mountPoint || strings.HasPrefix(p, mountPoint+"/") {
				out = append(out, a.Name)
				break
			}
		}
	}
	return out, nil
}

// RestartAppsUnder restarts, one after another, every running app with a
// volume on the NAS share mounted at mountPoint whose containers started
// before the share mounted. Such a container is bound to the bare directory
// underneath the share; restarting it once the share mounts is the same
// guarantee EnsureMounts gives a deploy, applied late. Since RestartPolicy
// Docker no longer starts apps at boot ahead of the mounts, but a container
// from an older render can still have been, and a share that drops and
// comes back leaves running apps on the folder underneath. An app with
// nothing running (one parked waiting for this share) is started.
//
// An app whose containers all started after the mount (the boot pass
// starts apps while the shares come up) already sees the share, and a
// restart would only take it down a second time. Each app is judged under
// its lock, so a start in flight is seen once it has happened.
func (e *Engine) RestartAppsUnder(ctx context.Context, mountPoint, shareName string) {
	mountedAt := time.Now()
	names, err := e.appsUnder(mountPoint)
	if err != nil {
		return
	}
	for _, name := range names {
		restarted := false
		err := e.composeLifecycleIf(ctx, name, "system", "running", "restart", func(*store.App) bool {
			if !e.needsShare(ctx, name, mountedAt) {
				return false
			}
			e.Log.Info("restarting app: its NAS share mounted after the app started", "app", name, "share", shareName)
			restarted = true
			return true
		})
		if err != nil && restarted {
			e.Log.Warn("restart after late NAS mount", "app", name, "err", err)
		}
	}
}

// needsShare says whether the app has yet to see a share mounted at t:
// nothing of it is running, or a container that is started before t and
// binds what its host paths held then. When Docker can't say, it answers
// yes: a needless restart costs a moment, an app writing to the local disk
// under an unmounted share costs data.
func (e *Engine) needsShare(ctx context.Context, name string, t time.Time) bool {
	if e.Docker == nil {
		return true
	}
	cs, err := e.Docker.ListByLabel(ctx, "fog.app="+name)
	if err != nil {
		return true
	}
	running := false
	for _, c := range cs {
		if c.State != "running" {
			continue
		}
		running = true
		d, err := e.Docker.Inspect(ctx, c.ID)
		if err != nil {
			return true
		}
		started, err := time.Parse(time.RFC3339Nano, d.State.StartedAt)
		if err != nil || started.Before(t) {
			return true
		}
	}
	return !running
}

// DeployingAny names an app with a deploy-shaped operation in flight, the
// first in app order, if there is one.
func (e *Engine) DeployingAny() (string, bool) {
	list, _ := e.Store.ListApps()
	for _, a := range list {
		if e.Deploying(a.Name) {
			return a.Name, true
		}
	}
	return "", false
}

// StopAppsUnder stops every running app with a volume at, under or above
// path and returns the names it stopped, so exactly those come back through
// StartApps. "Above" counts: an app that binds the whole Drive root sees
// whatever is mounted inside it as of when its container was made. It
// stops at the first failure, returning the ones already stopped.
func (e *Engine) StopAppsUnder(ctx context.Context, path, actor string) ([]string, error) {
	list, err := WithRunningSpecs(e.Store)
	if err != nil {
		return nil, err
	}
	root := e.filesRoot()
	var stopped []string
	for _, a := range list {
		if a.DesiredState != "running" || a.Spec == nil {
			continue
		}
		touches := false
		for _, p := range a.Spec.HostPaths(root) {
			if p == path || strings.HasPrefix(p, path+"/") || strings.HasPrefix(path, p+"/") {
				touches = true
				break
			}
		}
		if !touches {
			continue
		}
		if err := e.Stop(ctx, a.Name, actor); err != nil {
			return stopped, fmt.Errorf("stopping %s: %w", a.Name, err)
		}
		stopped = append(stopped, a.Name)
	}
	return stopped, nil
}

// StartApps starts the named apps. Every app is tried even when one fails:
// an app left down because another wouldn't start is worse than the error,
// which names each failure.
func (e *Engine) StartApps(ctx context.Context, names []string, actor string) error {
	var errs []string
	for _, name := range names {
		if err := e.Start(ctx, name, actor); err != nil {
			errs = append(errs, name+": "+err.Error())
		}
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// StopPostgresApps stops every running app that uses the shared Postgres
// cluster and returns the names it stopped, so exactly those come back
// through StartPostgresApps. It stops at the first failure, returning the
// apps already stopped with the error.
func (e *Engine) StopPostgresApps(ctx context.Context) ([]string, error) {
	list, err := WithRunningSpecs(e.Store)
	if err != nil {
		return nil, err
	}
	var stopped []string
	for _, a := range list {
		spec := a.Spec
		if spec == nil || spec.Needs == nil || spec.Needs.Postgres == nil || a.DesiredState != "running" {
			continue
		}
		if err := e.Stop(ctx, a.Name, PostgresUpgradeActor); err != nil {
			return stopped, fmt.Errorf("stopping %s: %w", a.Name, err)
		}
		stopped = append(stopped, a.Name)
	}
	return stopped, nil
}

// StartPostgresApps starts the named apps — the ones StopPostgresApps
// stopped. Every app is tried even when one fails: an app left down because
// another wouldn't start is worse than the error, which names each failure.
func (e *Engine) StartPostgresApps(ctx context.Context, names []string) error {
	return e.StartApps(ctx, names, PostgresUpgradeActor)
}

// DeployRecovered deploys an app brought back from the offsite locker with
// the artifact at artifactPath staged for its first boot (StageArtifact),
// so a delegated app restores its own data as it starts.
func (e *Engine) DeployRecovered(ctx context.Context, name, artifactPath string) error {
	if e.StageArtifact == nil {
		return errors.New("restoring from an artifact needs the backup manager")
	}
	app, err := e.Store.AppByName(name)
	if err != nil {
		return err
	}
	spec, err := LatestSpec(e.Store, app.ID)
	if err != nil {
		return err
	}
	if err := e.StageArtifact(name, spec, artifactPath, true, false, "offsite-recover"); err != nil {
		return err
	}
	// The operator brought this app back: what it was approved to do comes
	// back with it.
	if err := e.ApproveSpec(name, spec, "offsite"); err != nil {
		return err
	}
	return e.Deploy(ctx, name, 0, "offsite")
}

// powerOffConcurrency is how many apps stop at once before a reboot or
// shutdown: enough that twenty apps are down in seconds, few enough that
// twenty compose processes don't land on the box at once.
const powerOffConcurrency = 6

// QuiesceForPowerOff stops every app that is meant to be running, before
// fogd powers the host off. Left to the host's own shutdown, Docker stops
// every container at once: the shared Postgres goes down under apps still
// serving requests and running jobs, and each one reports the lost
// connection as an error. Stopped here first, nothing is connected to
// Postgres (or anything else fog runs) when it goes.
//
// Within an app the processes that do the work (the main service and its
// workers) stop before the helpers they use (aux services such as Redis),
// which compose's depends_on alone doesn't promise for workers.
//
// Desired state is left as it is: these apps are to run again after the
// reboot, and the boot pass (ReapplyRules) starts them. Each app's lock is
// taken and kept, so no health restart, retry or deploy brings an app back
// up between here and the power going off; a deploy that holds its lock
// past ctx is not waited for, and its app is stopped anyway.
//
// resume undoes it for when the power-off itself fails: it lets the locks
// go and starts the apps it stopped.
func (e *Engine) QuiesceForPowerOff(ctx context.Context) (resume func(context.Context)) {
	names := e.runningApps()
	var (
		mu      sync.Mutex
		unlocks []func()
		stopped []string
		sem     = make(chan struct{}, powerOffConcurrency)
		wg      sync.WaitGroup
		began   = time.Now()
	)
	for _, name := range names {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			unlock := e.lockBy(ctx, name)
			if err := e.stopForPowerOff(ctx, name); err != nil {
				e.Log.Warn("stopping an app before power-off", "app", name, "err", err)
			}
			mu.Lock()
			defer mu.Unlock()
			if unlock != nil {
				unlocks = append(unlocks, unlock)
			}
			stopped = append(stopped, name)
		})
	}
	wg.Wait()
	e.Log.Info("apps stopped for power-off", "apps", len(stopped), "took", time.Since(began).Round(time.Millisecond))
	return func(ctx context.Context) {
		for _, u := range unlocks {
			u()
		}
		if err := e.StartApps(ctx, stopped, "system"); err != nil {
			e.Log.Warn("starting apps again after a failed power-off", "err", err)
		}
	}
}

// lockBy takes the app's lock, waiting no later than ctx's end; nil means
// it wasn't had in time.
func (e *Engine) lockBy(ctx context.Context, name string) func() {
	for {
		if unlock, ok := e.tryLock(name); ok {
			return unlock
		}
		select {
		case <-ctx.Done():
			e.Log.Warn("app busy at power-off; stopping it anyway", "app", name)
			return nil
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// stopForPowerOff stops one app's containers, its workers before its
// helpers, without touching its desired state or the audit log (the
// reboot or shutdown is the entry there).
func (e *Engine) stopForPowerOff(ctx context.Context, name string) error {
	if app, err := e.Store.AppByName(name); err == nil && app.CurrentRev > 0 {
		if _, spec, err := SpecAt(e.Store, app.ID, app.CurrentRev); err == nil && len(spec.Aux) > 0 {
			front := []string{"stop", name}
			for _, p := range spec.Processes {
				front = append(front, name+"-"+p.Name)
			}
			if err := execx.Step(ctx, lifecycleTimeout, "stop", e.Mat.ComposeCmd(ctx, name, front...)); err != nil {
				e.Log.Warn("stopping an app's processes before its helpers", "app", name, "err", err)
			}
		}
	}
	defer e.NoteStopped(name)
	return execx.Step(ctx, lifecycleTimeout, "stop", e.Mat.ComposeCmd(ctx, name, "stop"))
}
