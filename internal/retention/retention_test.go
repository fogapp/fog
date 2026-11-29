package retention

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"gitea.lan/matthew/fog/internal/store"
	"gitea.lan/matthew/fog/internal/store/storetest"
)

// Every rule runs cleanly against a real, freshly migrated database — a
// rule naming a column or table that doesn't exist fails here, not on the
// first daily pass in production.
func TestStoreJobsRunAgainstARealDatabase(t *testing.T) {
	st, err := storetest.Open(filepath.Join(t.TempDir(), "fog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	names := map[string]bool{}
	for _, j := range Store(st) {
		if names[j.Name] {
			t.Errorf("duplicate job name %q", j.Name)
		}
		names[j.Name] = true
		if j.Every <= 0 {
			t.Errorf("%s: no interval", j.Name)
		}
		if _, err := j.Prune(time.Now()); err != nil {
			t.Errorf("%s: %v", j.Name, err)
		}
	}
}

func TestRunStartsEveryJob(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var a, b atomic.Int32
	returned := make(chan struct{})
	go func() {
		Run(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), []Job{
			{"a", 10 * time.Millisecond, func(time.Time) (int64, error) { a.Add(1); return 1, nil }},
			{"b", 10 * time.Millisecond, func(time.Time) (int64, error) { b.Add(1); return 0, nil }},
		})
		close(returned)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for a.Load() < 2 || b.Load() < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("jobs ran a=%d b=%d times", a.Load(), b.Load())
		}
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case <-returned:
		t.Fatal("Run returned while its context was live")
	default:
	}
}

// Run returns only once every job has stopped, so fogd's shutdown can wait
// for it: a prune mid-pass when the context ends finishes first, rather
// than running on into a store that has closed.
func TestRunWaitsForItsJobs(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	var finished atomic.Bool
	returned := make(chan struct{})
	go func() {
		Run(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), []Job{
			{"slow", time.Millisecond, func(time.Time) (int64, error) {
				if finished.Load() {
					return 0, nil
				}
				close(started)
				time.Sleep(100 * time.Millisecond)
				finished.Store(true)
				return 0, nil
			}},
		})
		close(returned)
	}()
	<-started
	cancel()
	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after its context ended")
	}
	if !finished.Load() {
		t.Error("Run returned with a prune still running")
	}
}

// Resolved issues are one of the list's rules now, not the tail of the
// issues scan: a resolved row past the window goes, an open one of any age
// and a recently resolved one stay.
func TestResolvedIssuesAgeOutInTheList(t *testing.T) {
	st, err := storetest.Open(filepath.Join(t.TempDir(), "fog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now()
	old := now.Add(-resolvedIssueRetention - time.Hour).UTC().Format(time.RFC3339)
	recent := now.Add(-time.Hour).UTC().Format(time.RFC3339)
	for i, row := range [][2]string{{"resolved", old}, {"open", old}, {"resolved", recent}} {
		if _, err := st.DB().Exec(`INSERT INTO issues (kind, subject, title, status, details_hash, first_seen, last_seen)
			VALUES ('k', ?, 't', ?, '', ?, ?)`, i, row[0], row[1], row[1]); err != nil {
			t.Fatal(err)
		}
	}
	job := jobNamed(t, Store(st), "resolved issues")
	if job.Every != time.Hour {
		t.Errorf("resolved issues every %v, want hourly like the scan it rode on", job.Every)
	}
	if n, err := job.Prune(now); err != nil || n != 1 {
		t.Fatalf("pruned %d, %v; want 1", n, err)
	}
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := storetest.Open(filepath.Join(t.TempDir(), "fog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func count(t *testing.T, st *store.Store, q string, args ...any) int {
	t.Helper()
	var n int
	if err := st.DB().QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A notice dismissed past the window goes; one dismissed lately, and an
// active one however old, stay.
func TestDismissedNoticesAgeOut(t *testing.T) {
	st := openStore(t)
	now := time.Now()
	old := now.Add(-dismissedNoticeRetention - time.Hour).UTC().Format(time.RFC3339)
	recent := now.Add(-time.Hour).UTC().Format(time.RFC3339)
	for i, dismissed := range []any{old, recent, nil} {
		if _, err := st.DB().Exec(`INSERT INTO notices (created_at, kind, app, title, body, dismissed_at)
			VALUES (?, 'k', ?, 't', '', ?)`, old, i, dismissed); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := jobNamed(t, Store(st), "dismissed notices").Prune(now); err != nil || n != 1 {
		t.Fatalf("pruned %d, %v; want 1", n, err)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM notices WHERE dismissed_at IS NULL`); n != 1 {
		t.Errorf("%d active notices left, want 1", n)
	}
}

// A closed case past the window goes with its transcript; a recently
// closed one, an open one and a failed one (whose workspace may still be
// on disk) stay.
func TestClosedCasesAgeOutWithTheirMessages(t *testing.T) {
	st := openStore(t)
	now := time.Now()
	old := now.Add(-closedCaseRetention - time.Hour).UTC().Format(time.RFC3339)
	recent := now.Add(-time.Hour).UTC().Format(time.RFC3339)
	for _, c := range []struct{ status, closed string }{
		{"closed", old}, {"closed", recent}, {"waiting", ""}, {"failed", old},
	} {
		r, err := st.DB().Exec(`INSERT INTO maintenance_cases (kind, title, status, created_by, created_at, updated_at, closed_at)
			VALUES ('fix', 't', ?, 'm', ?, ?, ?)`, c.status, old, old, c.closed)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := r.LastInsertId()
		if err := st.AppendCaseMessage(id, "user", "m", "hello"); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := jobNamed(t, Store(st), "closed maintenance cases").Prune(now); err != nil || n != 1 {
		t.Fatalf("pruned %d, %v; want 1", n, err)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM maintenance_cases WHERE status = 'closed' AND closed_at = ?`, old); n != 0 {
		t.Errorf("the old closed case is still there")
	}
	if n := count(t, st, `SELECT COUNT(*) FROM maintenance_cases`); n != 3 {
		t.Errorf("%d cases left, want 3", n)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM maintenance_case_messages
		WHERE case_id NOT IN (SELECT id FROM maintenance_cases)`); n != 0 {
		t.Errorf("%d messages left without their case", n)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM maintenance_case_messages`); n != 3 {
		t.Errorf("%d messages left, want the other cases' 3", n)
	}
}

// Version history keeps each app's newest versionKeep rows, and a revision
// only a trimmed version row named goes in the same pass.
func TestVersionHistoryTrimsAndFreesRevisions(t *testing.T) {
	st := openStore(t)
	one, err := st.CreateApp("one")
	if err != nil {
		t.Fatal(err)
	}
	two, err := st.CreateApp("two")
	if err != nil {
		t.Fatal(err)
	}
	// revisionKeep+2 revisions, so revs 1 and 2 are past the keep window
	// and survive only while something names them.
	if _, err := st.DB().Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
		INSERT INTO app_revisions (app_id, rev, spec, actor, created_at) SELECT ?, i, '{}', 'm', '' FROM n`,
		revisionKeep+2, one.ID); err != nil {
		t.Fatal(err)
	}
	// versionKeep+1 versions naming revs 1, 2, …: the oldest, naming rev 1,
	// is the one past the window.
	if _, err := st.DB().Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
		INSERT INTO app_versions (app_id, source, ref, rev, created_at) SELECT ?, 'image', 'sha256:' || i, i, '' FROM n`,
		versionKeep+1, one.ID); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"sha256:a", "sha256:b"} {
		if err := st.RecordAppVersion(two.ID, "image", ref, "", 0, "m", 0); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := jobNamed(t, Store(st), "deploy history").Prune(time.Now()); err != nil {
		t.Fatal(err)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM app_versions WHERE app_id = ?`, one.ID); n != versionKeep {
		t.Errorf("app one has %d versions, want %d", n, versionKeep)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM app_versions WHERE app_id = ? AND ref = 'sha256:1'`, one.ID); n != 0 {
		t.Error("the oldest version survived")
	}
	if n := count(t, st, `SELECT COUNT(*) FROM app_versions WHERE app_id = ?`, two.ID); n != 2 {
		t.Errorf("app two has %d versions, want both", n)
	}
	if cur, err := st.CurrentAppVersion(one.ID); err != nil || cur.Ref != fmt.Sprintf("sha256:%d", versionKeep+1) {
		t.Errorf("current version: %+v, %v", cur, err)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM app_revisions WHERE app_id = ? AND rev = 1`, one.ID); n != 0 {
		t.Error("rev 1 survived, though only the trimmed version named it")
	}
	if n := count(t, st, `SELECT COUNT(*) FROM app_revisions WHERE app_id = ? AND rev = 2`, one.ID); n != 1 {
		t.Error("rev 2 went, though a kept version names it")
	}
}

// The compaction job hands a prune's pages back and leaves the WAL empty.
func TestCompactShrinksTheDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fog.db")
	st, err := storetest.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.DB().Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 2000)
		INSERT INTO audit_log (at, actor, action, subject, detail) SELECT '2000-01-01T00:00:00Z', 'm', 'a', 's', printf('%.2000c', 'x') FROM n`); err != nil {
		t.Fatal(err)
	}
	if n, err := jobNamed(t, Store(st), "audit").Prune(time.Now()); err != nil || n != 2000 {
		t.Fatalf("audit pruned %d, %v", n, err)
	}
	compact := jobNamed(t, Store(st), "compact")
	if compact.Every != time.Hour {
		t.Errorf("compact every %v, want hourly", compact.Every)
	}
	n, err := compact.Prune(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if n < 500 {
		t.Errorf("compaction freed %d pages; the prune left ~1000", n)
	}
	if fi, err := os.Stat(path + "-wal"); err == nil && fi.Size() != 0 {
		t.Errorf("WAL is %d bytes after compaction", fi.Size())
	}
}

func jobNamed(t *testing.T, jobs []Job, name string) Job {
	t.Helper()
	for _, j := range jobs {
		if j.Name == name {
			return j
		}
	}
	t.Fatalf("no %q job", name)
	return Job{}
}
