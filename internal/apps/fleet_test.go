package apps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gitea.lan/matthew/fog/internal/dockerx"
	"gitea.lan/matthew/fog/internal/execx"
	"gitea.lan/matthew/fog/internal/store"
)

// fleetEngine is an Engine over a real store whose compose calls hit the
// PATH shim. The shim also logs the directory it ran in — the app's — so a
// test can tell which app each call was for. fail names apps whose compose
// call exits non-zero.
func fleetEngine(t *testing.T, fail ...string) (*Engine, string) {
	t.Helper()
	extra := `echo "in $(basename "$PWD")" >> "$FOG_SHIM_LOG"` + "\n"
	for _, name := range fail {
		extra += `[ "$(basename "$PWD")" = "` + name + `" ] && exit 1` + "\n"
	}
	logPath := fakeDockerCLI(t, extra)
	t.Setenv("FOG_SHIM_LOG", logPath)
	e := versionEngine(t)
	e.Mat = &Materializer{DataDir: t.TempDir()}
	e.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	// Which apps are started, not how: a start's compose call, through the
	// shim, stands in for the render and bring-up (rerender.go).
	e.bringUpSeam = func(ctx context.Context, app *store.App, restart bool) error {
		verb := "start"
		if restart {
			verb = "restart"
		}
		_, err := execx.Run(e.Mat.ComposeCmd(ctx, app.Name, verb))
		return err
	}
	return e, logPath
}

// mkFleetApp creates an app with one revision of spec (none when empty)
// and the given desired state, and the app directory compose runs in.
func mkFleetApp(t *testing.T, e *Engine, name, desired, spec string) {
	t.Helper()
	a, err := e.Store.CreateApp(name)
	if err != nil {
		t.Fatal(err)
	}
	if spec != "" {
		r, err := e.Store.CreateRevision(a.ID, spec, "", "test")
		if err != nil {
			t.Fatal(err)
		}
		e.Store.SetAppCurrentRev(a.ID, r.Rev) // deployed: only that starts
	}
	if err := e.Store.SetAppDesiredState(a.ID, desired); err != nil {
		t.Fatal(err)
	}
	if e.Mat != nil {
		if err := os.MkdirAll(e.Mat.AppDir(name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func desiredState(t *testing.T, e *Engine, name string) string {
	t.Helper()
	a, err := e.Store.AppByName(name)
	if err != nil {
		t.Fatal(err)
	}
	return a.DesiredState
}

// After the Files root moves, only running apps that mount a Files folder
// are redeployed: a host-path volume doesn't move with the root, and a
// stopped app is left stopped.
func TestFilesAppsAreTheRunningFilesMounters(t *testing.T) {
	e := versionEngine(t)
	mkFleetApp(t, e, "paperless", "running", `{"volumes":[{"files":"Apps/Paperless/config","mount":"/config"}]}`)
	mkFleetApp(t, e, "sidecar", "running", `{"aux":[{"name":"s","volumes":[{"files":"Content/Movies","mount":"/m"}]}]}`)
	mkFleetApp(t, e, "parked", "stopped", `{"volumes":[{"files":"Apps/Parked","mount":"/data"}]}`)
	mkFleetApp(t, e, "pool", "running", `{"volumes":[{"host":"/srv/pool","mount":"/pool"}]}`)
	mkFleetApp(t, e, "fresh", "running", "")
	mkFleetApp(t, e, "corrupt", "running", `{not-json`)

	got, err := e.filesApps()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"paperless", "sidecar"}; !reflect.DeepEqual(got, want) {
		t.Errorf("filesApps = %v, want %v", got, want)
	}
}

// What is stopped or redeployed is decided by the revision an app runs,
// not the newest one saved: a saved, undeployed revision that drops a
// volume leaves the container holding it, and one that adds a volume
// hasn't given the container anything yet.
func TestFleetSelectorsReadTheRunningRevision(t *testing.T) {
	e := versionEngine(t)
	mkFleetApp(t, e, "dropped", "running", `{"needs":{"postgres":{}},"volumes":[{"files":"Apps/Dropped","mount":"/data"}]}`)
	mkFleetApp(t, e, "added", "running", `{}`)
	save := func(name, spec string) {
		t.Helper()
		a, err := e.Store.AppByName(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.Store.CreateRevision(a.ID, spec, "", "test"); err != nil {
			t.Fatal(err)
		}
	}
	save("dropped", `{}`)
	save("added", `{"volumes":[{"files":"Apps/Added","mount":"/data"}]}`)

	got, err := e.filesApps()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"dropped"}; !reflect.DeepEqual(got, want) {
		t.Errorf("filesApps = %v, want %v", got, want)
	}
	list, err := WithRunningSpecs(e.Store)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range list {
		if pg := a.Spec != nil && a.Spec.Needs != nil && a.Spec.Needs.Postgres != nil; pg != (a.Name == "dropped") {
			t.Errorf("%s: running spec uses postgres = %v", a.Name, pg)
		}
	}
}

// A NAS share that mounts late restarts exactly the running apps with a
// volume on it — not one on a sibling path that merely shares a prefix,
// not a stopped one, and not one on the local disk.
func TestRestartAppsUnderRestartsOnlyTheShareDependents(t *testing.T) {
	e, logPath := fleetEngine(t)
	mkFleetApp(t, e, "jellyfin", "running", `{"volumes":[{"host":"/mnt/nas/media","mount":"/media"}]}`)
	mkFleetApp(t, e, "root", "running", `{"volumes":[{"host":"/mnt/nas","mount":"/all"}]}`)
	mkFleetApp(t, e, "parked", "stopped", `{"volumes":[{"host":"/mnt/nas/media","mount":"/media"}]}`)
	mkFleetApp(t, e, "sibling", "running", `{"volumes":[{"host":"/mnt/nas2/x","mount":"/x"}]}`)
	mkFleetApp(t, e, "local", "running", `{"volumes":[{"host":"/srv/pool","mount":"/pool"}]}`)

	e.RestartAppsUnder(context.Background(), "/mnt/nas", "nas")

	log := cliLog(t, logPath)
	if got := strings.Count(log, "compose restart"); got != 2 {
		t.Errorf("%d restarts, want 2:\n%s", got, log)
	}
	for _, name := range []string{"jellyfin", "root"} {
		if !strings.Contains(log, "in "+name+"\n") {
			t.Errorf("%s was not restarted:\n%s", name, log)
		}
	}
	for _, name := range []string{"parked", "sibling", "local"} {
		if strings.Contains(log, "in "+name+"\n") {
			t.Errorf("%s was restarted:\n%s", name, log)
		}
	}
}

// Files volumes resolve against the live root when deciding what sits on
// the share — the root itself may live on the NAS.
func TestRestartAppsUnderResolvesFilesVolumes(t *testing.T) {
	e := versionEngine(t)
	e.Mat = &Materializer{FilesRoot: func() string { return "/mnt/nas/fog" }}
	mkFleetApp(t, e, "paperless", "running", `{"volumes":[{"files":"Apps/Paperless","mount":"/data"}]}`)
	got, err := e.appsUnder("/mnt/nas")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{"paperless"}) {
		t.Errorf("appsUnder = %v, want [paperless]", got)
	}
}

// The Postgres upgrade stops the running apps that need the cluster and
// reports exactly those, so exactly those come back.
func TestStopPostgresApps(t *testing.T) {
	const needsPG = `{"needs":{"postgres":{"databases":["main"]}}}`
	e, logPath := fleetEngine(t)
	mkFleetApp(t, e, "db", "running", needsPG)
	mkFleetApp(t, e, "dbparked", "stopped", needsPG)
	mkFleetApp(t, e, "web", "running", `{}`)

	stopped, err := e.StopPostgresApps(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(stopped, []string{"db"}) {
		t.Errorf("stopped = %v, want [db]", stopped)
	}
	if log := cliLog(t, logPath); strings.Count(log, "compose stop") != 1 || !strings.Contains(log, "in db\n") {
		t.Errorf("compose calls:\n%s", log)
	}
	if got := desiredState(t, e, "db"); got != "stopped" {
		t.Errorf("db desired state = %q, want stopped", got)
	}
	if got := desiredState(t, e, "web"); got != "running" {
		t.Errorf("web desired state = %q, want running", got)
	}
}

// A stop that fails ends the sweep and hands back what was already
// stopped, so the upgrade can bring those back before giving up.
func TestStopPostgresAppsStopsAtTheFirstFailure(t *testing.T) {
	const needsPG = `{"needs":{"postgres":{"databases":["main"]}}}`
	e, _ := fleetEngine(t, "b")
	mkFleetApp(t, e, "a", "running", needsPG)
	mkFleetApp(t, e, "b", "running", needsPG)
	mkFleetApp(t, e, "c", "running", needsPG)

	stopped, err := e.StopPostgresApps(context.Background())
	if err == nil || !strings.Contains(err.Error(), "stopping b") {
		t.Errorf("err = %v, want one naming b", err)
	}
	if !reflect.DeepEqual(stopped, []string{"a"}) {
		t.Errorf("stopped = %v, want [a]", stopped)
	}
	if got := desiredState(t, e, "c"); got != "running" {
		t.Errorf("c was touched after the failure: %q", got)
	}
}

// Bringing the apps back tries every one, and the error names each that
// failed.
func TestStartPostgresAppsTriesEveryApp(t *testing.T) {
	e, _ := fleetEngine(t, "a")
	mkFleetApp(t, e, "a", "stopped", `{}`)
	mkFleetApp(t, e, "b", "stopped", `{}`)

	err := e.StartPostgresApps(context.Background(), []string{"a", "b"})
	if err == nil || !strings.HasPrefix(err.Error(), "a: ") {
		t.Errorf("err = %v, want one naming a", err)
	}
	if got := desiredState(t, e, "b"); got != "running" {
		t.Errorf("b after a failed to start: %q, want running", got)
	}
	if err := e.StartPostgresApps(context.Background(), []string{"b"}); err != nil {
		t.Errorf("all started: %v", err)
	}
}

// The upgrade refuses under an app mid-deploy, and names it.
func TestDeployingAny(t *testing.T) {
	e := versionEngine(t)
	mkFleetApp(t, e, "a", "running", `{}`)
	mkFleetApp(t, e, "b", "running", `{}`)
	if name, busy := e.DeployingAny(); busy {
		t.Errorf("idle fleet reads as busy with %q", name)
	}
	if !e.BeginOp("b", "deploying") {
		t.Fatal("BeginOp refused")
	}
	if name, busy := e.DeployingAny(); !busy || name != "b" {
		t.Errorf("DeployingAny = %q, %v; want b, true", name, busy)
	}
	e.EndOp("b")
	if name, busy := e.DeployingAny(); busy {
		t.Errorf("after EndOp, still busy with %q", name)
	}
}

// An offsite recovery stages the artifact against the app's newest spec,
// confirmed and attributed to the recovery, before deploying; a staging
// failure stops it there.
func TestDeployRecoveredStagesBeforeDeploying(t *testing.T) {
	e := versionEngine(t)
	if err := e.DeployRecovered(context.Background(), "x", "/a.tar"); err == nil {
		t.Error("no StageArtifact wired, yet no error")
	}

	mkFleetApp(t, e, "manor", "running", `{"source":{"type":"image","image":"manor:2"}}`)
	stageErr := errors.New("artifact belongs to another app")
	var gotName, gotPath, gotBy, gotImage string
	var gotConfirm bool
	e.StageArtifact = func(name string, spec *AppSpec, path string, confirm, _ bool, by string) error {
		gotName, gotPath, gotConfirm, gotBy, gotImage = name, path, confirm, by, spec.Source.Image
		return stageErr
	}
	if err := e.DeployRecovered(context.Background(), "manor", "/lockers/1/artifact.tar"); !errors.Is(err, stageErr) {
		t.Errorf("err = %v, want the staging error", err)
	}
	if gotName != "manor" || gotPath != "/lockers/1/artifact.tar" || !gotConfirm || gotBy != "offsite-recover" || gotImage != "manor:2" {
		t.Errorf("staged %q %q confirm=%v by %q image %q", gotName, gotPath, gotConfirm, gotBy, gotImage)
	}
	if deploys, _ := e.Store.ListDeploySummaries(mustAppID(t, e, "manor"), 10, 0); len(deploys) != 0 {
		t.Errorf("deployed after staging failed: %+v", deploys)
	}

	if err := e.DeployRecovered(context.Background(), "ghost", "/a.tar"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown app: %v", err)
	}
}

func mustAppID(t *testing.T, e *Engine, name string) int64 {
	t.Helper()
	a, err := e.Store.AppByName(name)
	if err != nil {
		t.Fatal(err)
	}
	return a.ID
}

// Before a reboot every running app is stopped: its workers and main
// service before its helpers, its desired state untouched so the boot pass
// starts it again, and an app the operator stopped left alone. If the
// power-off fails, resume starts them again.
func TestQuiesceForPowerOff(t *testing.T) {
	e, _ := fleetEngine(t)
	// Apps stop in parallel: one line per call, naming its app.
	perApp := filepath.Join(t.TempDir(), "calls.log")
	fakeDockerCLI(t, `echo "$(basename "$PWD"): $@" >> "`+perApp+`"`)
	mkFleetApp(t, e, "jobs", "running", `{"processes":[{"name":"worker","command":["w"]}],"aux":[{"name":"redis","image":"redis"}]}`)
	mkFleetApp(t, e, "web", "running", `{}`)
	mkFleetApp(t, e, "parked", "stopped", `{}`)

	calls := func(app string) []string {
		var out []string
		for _, l := range strings.Split(cliLog(t, perApp), "\n") {
			if rest, ok := strings.CutPrefix(l, app+": "); ok {
				out = append(out, rest)
			}
		}
		return out
	}

	resume := e.QuiesceForPowerOff(context.Background())
	if got, want := calls("jobs"), []string{"compose stop jobs jobs-worker", "compose stop"}; !reflect.DeepEqual(got, want) {
		t.Errorf("jobs calls = %q, want %q: processes before helpers", got, want)
	}
	if got, want := calls("web"), []string{"compose stop"}; !reflect.DeepEqual(got, want) {
		t.Errorf("web calls = %q, want %q", got, want)
	}
	if got := calls("parked"); len(got) != 0 {
		t.Errorf("a stopped app was touched: %q", got)
	}
	for _, name := range []string{"jobs", "web"} {
		if got := desiredState(t, e, name); got != "running" {
			t.Errorf("%s desired state = %q, want running", name, got)
		}
	}
	// The locks are held: nothing restarts an app until the power goes.
	if _, ok := e.tryLock("web"); ok {
		t.Error("web's lock was free after quiescing")
	}

	resume(context.Background())
	if _, ok := e.tryLock("web"); !ok {
		t.Error("web's lock still held after resume")
	}
	for _, name := range []string{"jobs", "web"} {
		if got := calls(name); got[len(got)-1] != "compose start" {
			t.Errorf("resume didn't start %s: %q", name, got)
		}
	}
}

// fakeCtr is one container the fake Docker API (serveContainers) reports.
type fakeCtr struct {
	app, state            string // state: running, exited
	startedAt, finishedAt string
	exitCode              int
}

// serveContainers points the Engine's Docker client at a fake API over
// ctrs (by container ID): the label-filtered list, inspect, and POSTs, which
// are appended to the returned log as "METHOD path".
func serveContainers(t *testing.T, e *Engine, ctrs map[string]fakeCtr) (posts func() []string) {
	t.Helper()
	sockDir, err := os.MkdirTemp("", "fog")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(sockDir) })
	sock := filepath.Join(sockDir, "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	var mu sync.Mutex
	var log []string
	go http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path[strings.Index(r.URL.Path, "/containers"):]
		if r.Method != http.MethodGet {
			mu.Lock()
			log = append(log, r.Method+" "+path)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if path == "/containers/json" {
			var f map[string][]string
			json.Unmarshal([]byte(r.URL.Query().Get("filters")), &f)
			label := f["label"][0]
			var cs []dockerx.ContainerSummary
			for id, c := range ctrs {
				if label == "fog.app" || label == "fog.app="+c.app {
					cs = append(cs, dockerx.ContainerSummary{ID: id, State: c.state, Labels: map[string]string{"fog.app": c.app}})
				}
			}
			json.NewEncoder(w).Encode(cs)
			return
		}
		c := ctrs[strings.Split(path, "/")[2]]
		fmt.Fprintf(w, `{"State":{"Running":%t,"StartedAt":%q,"FinishedAt":%q,"ExitCode":%d}}`,
			c.state == "running", c.startedAt, c.finishedAt, c.exitCode)
	}))
	t.Setenv("DOCKER_SOCK", sock)
	e.Docker = dockerx.New()
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(log)
	}
}

// After a late mount only the apps that could have missed the share are
// restarted: one with a container that started before the mount, or with
// nothing running (parked waiting for it, so started). One the boot pass
// started after the mount already sees the share and is left running.
func TestRestartAppsUnderSkipsAppsStartedAfterTheMount(t *testing.T) {
	e, _ := fleetEngine(t)
	perApp := filepath.Join(t.TempDir(), "calls.log")
	fakeDockerCLI(t, `echo "$(basename "$PWD"): $@" >> "`+perApp+`"`)

	before := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
	after := time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano)
	serveContainers(t, e, map[string]fakeCtr{
		"early.0":  {app: "early", state: "running", startedAt: after},
		"early.1":  {app: "early", state: "running", startedAt: before}, // a worker Docker started before the mount
		"late.0":   {app: "late", state: "running", startedAt: after},   // the boot pass started it once mounted
		"late.1":   {app: "late", state: "running", startedAt: after},
		"parked.0": {app: "parked", state: "exited"}, // waiting for the share
	})

	const onShare = `{"volumes":[{"host":"/mnt/nas/media","mount":"/media"}]}`
	for _, name := range []string{"early", "late", "parked"} {
		mkFleetApp(t, e, name, "running", onShare)
	}

	e.RestartAppsUnder(context.Background(), "/mnt/nas", "nas")

	log := cliLog(t, perApp)
	for _, want := range []string{"early: compose restart", "parked: compose restart"} {
		if !strings.Contains(log, want+"\n") {
			t.Errorf("missing %q:\n%s", want, log)
		}
	}
	if strings.Contains(log, "late:") {
		t.Errorf("an app started after the mount was restarted:\n%s", log)
	}
}

// fogd starts again a container of a running app that exited, crash or
// clean — what a restart policy did before app containers lost theirs — and
// nothing else: a container fog stopped on purpose (NoteStopped) or one that
// went down with the host stays down, as does an app parked, busy, stopped,
// or not of the current render. A second exit right after waits out a
// backoff.
func TestSuperviseExits(t *testing.T) {
	e, _ := fleetEngine(t)
	at := func(d time.Duration) string { return time.Now().Add(d).UTC().Format(time.RFC3339Nano) }
	exited := func(app string, finished string, code int) fakeCtr {
		return fakeCtr{app: app, state: "exited", startedAt: at(-time.Hour), finishedAt: finished, exitCode: code}
	}
	ctrs := map[string]fakeCtr{
		"clean.0":      exited("clean", at(time.Second), 0),
		"crashed.0":    exited("crashed", at(time.Second), 137),
		"fogstopped.0": exited("fogstopped", at(time.Second), 0),
		"parked.0":     exited("parked", at(time.Second), 0),
		"busy.0":       exited("busy", at(time.Second), 1),
		"stopped.0":    exited("stopped", at(time.Second), 0),
		"older.0":      exited("older", at(time.Second), 1),
		"withhost.0":   exited("withhost", at(-time.Hour), 255),
		"midpass.0":    exited("midpass", at(-2*time.Minute), 137),
		"beforeup.0":   exited("beforeup", at(-10*time.Minute), 255),
	}
	for id, c := range ctrs {
		desired := "running"
		if c.app == "stopped" {
			desired = "stopped"
		}
		mkFleetApp(t, e, c.app, desired, `{}`)
		if c.app == "older" {
			id = "someone-else"
		}
		b, _ := json.Marshal(renderedRecord{Rules: RulesVersion, Containers: []string{id}})
		if err := os.WriteFile(filepath.Join(e.Mat.AppDir(c.app), renderedFile), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	posts := serveContainers(t, e, ctrs)

	// Before the boot pass has brought an app up, nothing of it: every
	// container is down with the host, and the pass starts what should run
	// once its storage is up.
	e.superviseExits(context.Background())
	if got := posts(); len(got) != 0 {
		t.Fatalf("started before the boot pass: %q", got)
	}

	// While the pass is still at work on other apps, one it has already
	// brought up is supervised: a container killed after its app's turn is
	// neither the pass's nor, once the pass ends, later than its end. One
	// that exited before its app's turn went down with the host.
	e.upSince.Store("midpass", time.Now().Add(-5*time.Minute).UnixNano())
	e.upSince.Store("beforeup", time.Now().Add(-5*time.Minute).UnixNano())
	e.superviseExits(context.Background())
	if got, want := posts(), []string{"POST /containers/midpass.0/start"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("starts during the boot pass = %q, want %q", got, want)
	}

	e.bootPassDone.Store(time.Now().Add(-time.Minute).UnixNano())
	e.stoppedAt.Store("fogstopped", time.Now().Add(time.Hour).UnixNano())
	e.waiting.Store("parked", waitState{storage: true})
	unlock := e.lock("busy")
	defer unlock()
	e.superviseExits(context.Background())
	got := posts()
	slices.Sort(got)
	if want := []string{"POST /containers/clean.0/start", "POST /containers/crashed.0/start", "POST /containers/midpass.0/start"}; !reflect.DeepEqual(got, want) {
		t.Errorf("starts = %q, want %q", got, want)
	}
	if n := e.SupervisedRestarts("crashed.0"); n != 1 {
		t.Errorf("crashed.0 restarts = %d, want 1", n)
	}

	// Still exited (the fake never starts anything): the backoff holds the
	// next try back.
	e.superviseExits(context.Background())
	if got := posts(); len(got) != 3 {
		t.Errorf("restarted again inside its backoff: %q", got)
	}
}
