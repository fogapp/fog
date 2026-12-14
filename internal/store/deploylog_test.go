package store

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ListDeploys is the whole-log listing the pruning tests check against;
// the app itself reads tails through ListDeploySummaries.
func (s *Store) ListDeploys(appID int64, limit int) ([]Deploy, error) {
	return queryAll(s.db, func(sc scanner) (Deploy, error) {
		var d Deploy
		err := sc.Scan(&d.ID, &d.AppID, &d.RevisionID, &d.Rev, &d.Status, &d.Log, &d.Actor, &d.StartedAt, &d.FinishedAt)
		return d, err
	}, `SELECT d.id, d.app_id, d.revision_id, r.rev, d.status, d.log, d.actor, d.started_at, COALESCE(d.finished_at, '')
		FROM deploys d JOIN app_revisions r ON r.id = d.revision_id
		WHERE d.app_id = ? ORDER BY d.id DESC LIMIT ?`, appID, limit)
}

func TestListDeploySummariesTrimsLogs(t *testing.T) {
	t.Parallel()

	s, err := openTest(filepath.Join(t.TempDir(), "fog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	app, err := s.CreateApp("noisy")
	if err != nil {
		t.Fatal(err)
	}
	rev, err := s.CreateRevision(app.ID, `{"source":{"type":"image","image":"x"}}`, "initial", "test")
	if err != nil {
		t.Fatal(err)
	}

	long := strings.Repeat("a", 5000) + "TAIL-MARKER"
	id, err := s.CreateDeploy(app.ID, rev.ID, "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishDeploy(id, "succeeded", long); err != nil {
		t.Fatal(err)
	}
	shortID, err := s.CreateDeploy(app.ID, rev.ID, "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishDeploy(shortID, "succeeded", "brief"); err != nil {
		t.Fatal(err)
	}

	const tail = 100
	got, err := s.ListDeploySummaries(app.ID, 10, tail)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d deploys, want 2", len(got))
	}

	// Newest first: the short one.
	short, big := got[0], got[1]
	if short.Log != "brief" {
		t.Errorf("short log = %q, want %q", short.Log, "brief")
	}
	if short.LogTruncated {
		t.Error("a log below the tail size was marked truncated")
	}

	if len(big.Log) != tail {
		t.Errorf("trimmed log is %d bytes, want %d", len(big.Log), tail)
	}
	if !strings.HasSuffix(big.Log, "TAIL-MARKER") {
		t.Errorf("kept the head instead of the tail: %q", big.Log)
	}
	if !big.LogTruncated {
		t.Error("an oversized log was not flagged as truncated")
	}
}

// A deploy left 'running' by a fogd that died mid-deploy has nobody to finish
// it — the boot sweep must close it out, or the UI reports an eternal
// in-flight deploy. Finished deploys are not its business.
func TestFailInterruptedDeploys(t *testing.T) {
	t.Parallel()

	s, err := openTest(filepath.Join(t.TempDir(), "fog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	app, err := s.CreateApp("app")
	if err != nil {
		t.Fatal(err)
	}
	rev, err := s.CreateRevision(app.ID, `{"source":{"type":"image","image":"x"}}`, "initial", "test")
	if err != nil {
		t.Fatal(err)
	}
	orphanID, err := s.CreateDeploy(app.ID, rev.ID, "test")
	if err != nil {
		t.Fatal(err)
	}
	doneID, err := s.CreateDeploy(app.ID, rev.ID, "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishDeploy(doneID, "succeeded", "done"); err != nil {
		t.Fatal(err)
	}

	n, err := s.FailInterruptedDeploys()
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("closed %d deploys, want 1", n)
	}

	got, err := s.ListDeploys(app.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[int64]Deploy{}
	for _, d := range got {
		byID[d.ID] = d
	}
	orphan := byID[orphanID]
	if orphan.Status != "failed" {
		t.Errorf("orphan status = %q, want failed", orphan.Status)
	}
	if orphan.FinishedAt == "" {
		t.Error("orphan has no finished_at")
	}
	if !strings.Contains(orphan.Log, "interrupted by fogd restart") {
		t.Errorf("orphan log does not say why it failed: %q", orphan.Log)
	}
	if done := byID[doneID]; done.Status != "succeeded" || done.Log != "done" {
		t.Errorf("the sweep touched a finished deploy: %+v", done)
	}

	// Idempotent: a second boot with nothing running sweeps nothing.
	if n, err := s.FailInterruptedDeploys(); err != nil || n != 0 {
		t.Errorf("second sweep: n=%d err=%v, want 0, nil", n, err)
	}
}

// The summary variant must not carry spec JSON — that is the whole reason it
// exists — while still returning the fields the history table renders.
func TestListRevisionSummariesOmitSpec(t *testing.T) {
	t.Parallel()

	s, err := openTest(filepath.Join(t.TempDir(), "fog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	app, err := s.CreateApp("app")
	if err != nil {
		t.Fatal(err)
	}
	spec := `{"source":{"type":"image","image":"` + strings.Repeat("x", 2000) + `"}}`
	if _, err := s.CreateRevision(app.ID, spec, "first", "alice"); err != nil {
		t.Fatal(err)
	}

	got, err := s.ListRevisionSummaries(app.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d revisions, want 1", len(got))
	}
	if got[0].Spec != "" {
		t.Errorf("spec came along anyway (%d bytes)", len(got[0].Spec))
	}
	if got[0].Rev != 1 || got[0].Comment != "first" || got[0].Actor != "alice" {
		t.Errorf("summary lost fields the history table needs: %+v", got[0])
	}

	// The full revision is still retrievable where it is genuinely needed.
	full, err := s.LatestRevision(app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if full.Spec != spec {
		t.Error("LatestRevision no longer returns the full spec")
	}
}

// Deploy retention is per app: PruneDeploys keeps each app's newest rows,
// ClearOldDeployLogs empties the bulk (the log column) on kept-but-older
// rows without touching the history itself.
func TestDeployRetention(t *testing.T) {
	t.Parallel()

	s, err := openTest(filepath.Join(t.TempDir(), "fog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	mkApp := func(name string, deploys int) int64 {
		app, err := s.CreateApp(name)
		if err != nil {
			t.Fatal(err)
		}
		rev, err := s.CreateRevision(app.ID, `{"source":{"type":"image","image":"x"}}`, "", "test")
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < deploys; i++ {
			id, err := s.CreateDeploy(app.ID, rev.ID, "test")
			if err != nil {
				t.Fatal(err)
			}
			if err := s.FinishDeploy(id, "succeeded", fmt.Sprintf("log-%d", i)); err != nil {
				t.Fatal(err)
			}
		}
		return app.ID
	}
	busy := mkApp("busy", 5)
	quiet := mkApp("quiet", 2)

	n, err := s.PruneDeploys(3, 0)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("pruned %d, want 2 (only busy's oldest)", n)
	}
	kept, err := s.ListDeploys(busy, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(kept) != 3 || kept[0].Log != "log-4" || kept[2].Log != "log-2" {
		t.Fatalf("busy kept the wrong rows: %+v", kept)
	}
	if q, _ := s.ListDeploys(quiet, 10); len(q) != 2 {
		t.Fatalf("quiet lost rows it was under the cap for: %d", len(q))
	}

	// Trim logs beyond the newest 1 per app; rows stay, bulk goes.
	cleared, err := s.ClearOldDeployLogs(1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if cleared != 3 { // busy: 2 older kept rows; quiet: 1
		t.Fatalf("cleared %d logs, want 3", cleared)
	}
	kept, _ = s.ListDeploys(busy, 10)
	if kept[0].Log != "log-4" {
		t.Fatal("newest deploy lost its log")
	}
	for _, d := range kept[1:] {
		if d.Log != "" {
			t.Fatalf("older deploy %d kept its log %q", d.ID, d.Log)
		}
		if d.Status != "succeeded" || d.StartedAt == "" {
			t.Fatalf("log trim damaged history fields: %+v", d)
		}
	}
	// Idempotent: a second pass finds nothing with a log to clear.
	if n, _ := s.ClearOldDeployLogs(1, 0); n != 0 {
		t.Fatalf("second trim cleared %d rows", n)
	}
}

// The deploy tray's clock: the running deploy's start, and the slowest of
// the last five successful deploys of its kind — failures and older runs
// left out, and a build of a new version measured against other such builds.
func TestDeployTiming(t *testing.T) {
	t.Parallel()

	s, err := openTest(filepath.Join(t.TempDir(), "fog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	app, err := s.CreateApp("web")
	if err != nil {
		t.Fatal(err)
	}
	rev, err := s.CreateRevision(app.ID, "{}", "", "test")
	if err != nil {
		t.Fatal(err)
	}
	if started, typical, err := s.DeployTiming(app.ID); err != nil || started != "" || typical != 0 {
		t.Fatalf("no deploys: got %q %v %v", started, typical, err)
	}
	finish := func(secs int, status string) int64 {
		t.Helper()
		id, err := s.CreateDeploy(app.ID, rev.ID, "test")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec(`UPDATE deploys SET status = ?, started_at = '2026-10-01T00:00:00Z', finished_at = ? WHERE id = ?`,
			status, fmt.Sprintf("2026-10-01T00:%02d:%02dZ", secs/60, secs%60), id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	// Oldest first: 500s (beyond the last five), then 10, 40, 20, 30, 60 —
	// the slowest of which is 60 — and a 900s failure that must not count.
	for _, d := range []struct {
		secs   int
		status string
	}{{500, "succeeded"}, {10, "succeeded"}, {40, "succeeded"}, {900, "failed"}, {20, "succeeded"}, {30, "succeeded"}, {60, "succeeded"}} {
		finish(d.secs, d.status)
	}
	started, typical, err := s.DeployTiming(app.ID)
	if err != nil || started != "" || typical != 60*time.Second {
		t.Fatalf("finished history: got %q %v %v, want \"\" 60s", started, typical, err)
	}
	running, err := s.CreateDeploy(app.ID, rev.ID, "test")
	if err != nil {
		t.Fatal(err)
	}
	started, typical, err = s.DeployTiming(app.ID)
	if err != nil || started == "" || typical != 60*time.Second {
		t.Fatalf("running deploy: got %q %v %v, want a start and 60s", started, typical, err)
	}
	// The first build of a new version has none of its own kind to go by,
	// and goes by what there is.
	if err := s.MarkDeployNewVersion(running); err != nil {
		t.Fatal(err)
	}
	if _, typical, err = s.DeployTiming(app.ID); err != nil || typical != 60*time.Second {
		t.Fatalf("first new version: got %v %v, want 60s", typical, err)
	}
	// Once one has finished, new versions are measured against new versions
	// and the rest against the rest.
	if _, err := s.db.Exec(`UPDATE deploys SET status = 'succeeded', started_at = '2026-10-01T00:00:00Z',
		finished_at = '2026-10-01T00:05:00Z' WHERE id = ?`, running); err != nil {
		t.Fatal(err)
	}
	if _, typical, err = s.DeployTiming(app.ID); err != nil || typical != 60*time.Second {
		t.Fatalf("idle after a new version: got %v %v, want 60s", typical, err)
	}
	next, err := s.CreateDeploy(app.ID, rev.ID, "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, typical, err = s.DeployTiming(app.ID); err != nil || typical != 60*time.Second {
		t.Fatalf("redeploy after a new version: got %v %v, want 60s", typical, err)
	}
	if err := s.MarkDeployNewVersion(next); err != nil {
		t.Fatal(err)
	}
	if _, typical, err = s.DeployTiming(app.ID); err != nil || typical != 5*time.Minute {
		t.Fatalf("second new version: got %v %v, want 5m", typical, err)
	}
}

// A version knows the deploy that put it live, and retention keeps that
// deploy — row and log — while the version is among the app's newest,
// however many deploys have run since.
func TestVersionDeploysOutliveRetention(t *testing.T) {
	t.Parallel()

	s, err := openTest(filepath.Join(t.TempDir(), "fog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	app, err := s.CreateApp("web")
	if err != nil {
		t.Fatal(err)
	}
	rev, err := s.CreateRevision(app.ID, `{"source":{"type":"image","image":"x"}}`, "", "test")
	if err != nil {
		t.Fatal(err)
	}
	deploy := func(status, log string) int64 {
		id, err := s.CreateDeploy(app.ID, rev.ID, "test")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.FinishDeploy(id, status, log); err != nil {
			t.Fatal(err)
		}
		return id
	}
	// Version a lands, then six failures bury it.
	landed := deploy("succeeded", "landed a")
	if err := s.RecordAppVersion(app.ID, "image", "sha256:a", "x@sha256:a", rev.Rev, "test", landed); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		deploy("failed", fmt.Sprintf("build %d\nERROR: boom", i))
	}

	if _, err := s.PruneDeploys(3, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClearOldDeployLogs(2, 1); err != nil {
		t.Fatal(err)
	}
	vs, err := s.ListAppVersions(app.ID, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 1 || vs[0].DeployID != landed || !vs[0].HasLog {
		t.Fatalf("version lost its deploy: %+v", vs)
	}
	d, err := s.DeployForApp(app.ID, landed)
	if err != nil || d.Log != "landed a" {
		t.Fatalf("version's deploy = %+v, %v", d, err)
	}
	// The failures above the cut were pruned as usual.
	all, _ := s.ListDeploys(app.ID, 20)
	if len(all) != 4 {
		t.Fatalf("kept %d deploys, want the newest 3 plus the version's", len(all))
	}

	// Outside the version window it's ordinary history again.
	if _, err := s.ClearOldDeployLogs(2, 0); err != nil {
		t.Fatal(err)
	}
	if vs, _ := s.ListAppVersions(app.ID, 5); vs[0].HasLog {
		t.Fatal("log kept past the version window")
	}
}

// The failed-deploy listing: failed and cancelled only, bounded below by
// time, and a deploy is only ever read through the app it belongs to.
func TestFailedDeploys(t *testing.T) {
	t.Parallel()

	s, err := openTest(filepath.Join(t.TempDir(), "fog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	app, _ := s.CreateApp("web")
	other, _ := s.CreateApp("other")
	rev, err := s.CreateRevision(app.ID, `{"source":{"type":"image","image":"x"}}`, "", "test")
	if err != nil {
		t.Fatal(err)
	}
	ok, _ := s.CreateDeploy(app.ID, rev.ID, "test")
	s.FinishDeploy(ok, "succeeded", "fine")
	bad, _ := s.CreateDeploy(app.ID, rev.ID, "test")
	s.FinishDeploy(bad, "failed", "pulling\nERROR: pull failed")
	stopped, err := s.RecordFailedDeploy(app.ID, rev.ID, "matthew", "cancelled", "stopped: cancelled by matthew")
	if err != nil {
		t.Fatal(err)
	}

	got, err := s.ListFailedDeploys(app.ID, "", 10, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != stopped || got[1].ID != bad || got[0].Rev != rev.Rev {
		t.Fatalf("failed deploys = %+v", got)
	}
	if got, _ := s.ListFailedDeploys(app.ID, "9999", 10, 100); len(got) != 0 {
		t.Fatalf("since bound ignored: %+v", got)
	}
	if _, err := s.DeployForApp(other.ID, bad); err != ErrNotFound {
		t.Fatalf("read web's deploy through other: %v", err)
	}
}

// An update deploys the revision already current, so the newest finished
// deploy is what moves; one still running is not counted until it ends.
func TestLastFinishedDeploys(t *testing.T) {
	t.Parallel()

	s, err := openTest(filepath.Join(t.TempDir(), "fog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	app, err := s.CreateApp("updated")
	if err != nil {
		t.Fatal(err)
	}
	idle, err := s.CreateApp("idle")
	if err != nil {
		t.Fatal(err)
	}
	rev, err := s.CreateRevision(app.ID, `{"source":{"type":"image","image":"x"}}`, "initial", "test")
	if err != nil {
		t.Fatal(err)
	}

	first, err := s.CreateDeploy(app.ID, rev.ID, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishDeploy(first, "succeeded", ""); err != nil {
		t.Fatal(err)
	}
	update, err := s.CreateDeploy(app.ID, rev.ID, "update")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishDeploy(update, "failed", "boom"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateDeploy(app.ID, rev.ID, "update"); err != nil {
		t.Fatal(err)
	}

	got, err := s.LastFinishedDeploys()
	if err != nil {
		t.Fatal(err)
	}
	if got[app.ID] != update {
		t.Fatalf("last finished deploy = %d, want %d (the running one is not finished)", got[app.ID], update)
	}
	if _, ok := got[idle.ID]; ok {
		t.Fatalf("an app never deployed has no last deploy, got %d", got[idle.ID])
	}
}
