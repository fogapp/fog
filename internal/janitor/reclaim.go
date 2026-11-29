package janitor

// Automatic reclaim. The janitor used to only report orphans, which left a
// deleted app's data and an upgraded-away Postgres cluster on disk until
// the operator happened to look. Now an orphan that is provably safe to
// lose goes on its own once it has been an orphan long enough:
//
//   - a build checkout (builds): no data at all — the next build of an app
//     by that name clones again — after orphanGrace;
//   - a deleted app's data (data): after orphanGrace, and only while a
//     verified backup of that app is still on disk to restore from;
//   - a Postgres cluster an upgrade set aside (postgres), only when that
//     upgrade marked it complete: once a verified backup of every app on
//     the shared cluster was taken after the upgrade, or pgGrace after it,
//     whichever comes first.
//
// A deleted app's backups are never removed here (they are the backup), and
// neither is a volume dropped from a live app's spec: no backup can be
// shown to hold it. Both stay the operator's to reclaim.
//
// When an orphan was first seen, and each live app's newest verified
// backup, are kept in a setting so the clocks survive restarts — and so a
// deleted app's backup is still known after the delete cascaded its rows
// away.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/pg"
	"gitea.lan/matthew/fog/internal/store"
)

const (
	// orphanGrace is how long an orphan stays before it may go on its own:
	// long enough to notice a wrong delete and restore from what is there.
	orphanGrace = 30 * 24 * time.Hour
	// pgGrace is how long a set-aside Postgres cluster stays when no
	// verified backup has been taken since the upgrade.
	pgGrace = 14 * 24 * time.Hour

	// stateKey is the setting the janitor's memory lives in.
	stateKey = "janitor_orphans"
)

// orphanState is what the janitor remembers between sweeps.
type orphanState struct {
	// Seen is when each orphan path was first seen, RFC3339.
	Seen map[string]string `json:"seen"`
	// Verified is each app's newest verified backup with its files on disk,
	// kept while the app lives and for as long as its data is an orphan.
	Verified map[string]verifiedBackup `json:"verified"`
}

type verifiedBackup struct {
	Path string `json:"path"`
	// Snapshot is the backup's snapshot in the incremental store, when it
	// has one. A backup that graduated to the store keeps no directory at
	// Path, so the snapshot is then all there is to restore from.
	Snapshot  string `json:"snapshot,omitempty"`
	CreatedAt string `json:"createdAt"`
}

func (j *Janitor) loadState() orphanState {
	st := orphanState{Seen: map[string]string{}, Verified: map[string]verifiedBackup{}}
	if raw, err := j.Store.GetSetting(stateKey); err == nil && raw != "" {
		json.Unmarshal([]byte(raw), &st)
	}
	if st.Seen == nil {
		st.Seen = map[string]string{}
	}
	if st.Verified == nil {
		st.Verified = map[string]verifiedBackup{}
	}
	return st
}

func (j *Janitor) saveState(st orphanState) {
	raw, _ := json.Marshal(st)
	if err := j.Store.SetSetting(stateKey, string(raw)); err != nil {
		j.Log.Warn("saving the janitor's orphan record", "err", err)
	}
}

func (j *Janitor) clock() time.Time {
	if j.now != nil {
		return j.now()
	}
	return time.Now()
}

// restorable reports whether a backup can still be restored from: its own
// directory still holds its files (a delegated artifact or a volume
// snapshot's metadata), or its snapshot is still in the incremental store.
// A backup whose files went with retention, or that sits on a share that
// isn't mounted, can't vouch for anything.
func (j *Janitor) restorable(b verifiedBackup) bool {
	if b.Snapshot != "" && j.StoreHas != nil && j.StoreHas(b.Snapshot) {
		return true
	}
	if b.Path == "" {
		return false
	}
	for _, name := range []string{"artifact.tar", "meta.json"} {
		if _, err := os.Stat(filepath.Join(b.Path, name)); err == nil {
			return true
		}
	}
	return false
}

// verified reports whether b was proven: test-restored, or read back whole
// from the incremental store.
func verified(b store.Backup) bool {
	return b.VerifiedAt != "" || (b.StoreVerifiedAt != "" && b.StoreError == "")
}

// newestVerified is the app's newest verified backup still restorable, and
// whether there is one.
func (j *Janitor) newestVerified(appID int64) (verifiedBackup, bool) {
	list, err := j.Store.ListBackups(appID, 50)
	if err != nil {
		return verifiedBackup{}, false
	}
	for _, b := range list {
		// The store copy counts only when it is the one that was proven.
		v := verifiedBackup{Path: b.Path, CreatedAt: b.CreatedAt}
		if b.StoreError == "" {
			v.Snapshot = b.StoreSnapshot
		}
		if verified(b) && j.restorable(v) {
			return v, true
		}
	}
	return verifiedBackup{}, false
}

// autoReclaim records what this sweep sees and removes the orphans whose
// time has come. It answers how many orphans remain.
func (j *Janitor) autoReclaim(list []apps.AppWithSpec, specs map[string]*apps.AppSpec) int {
	st := j.loadState()
	now := j.clock()
	stamp := now.UTC().Format(time.RFC3339)

	// A live app's newest verified backup, remembered for the day it is
	// deleted. An app with none keeps what was remembered before: that
	// backup's files are checked again before anything relies on them.
	for _, a := range list {
		if b, ok := j.newestVerified(a.App.ID); ok {
			st.Verified[a.Name] = b
		}
	}

	// While a Postgres upgrade runs, the cluster it is setting aside may yet
	// be put back: no clock starts on it, and nothing touches it.
	upgrading := j.PGUpgrading != nil && j.PGUpgrading()

	type orphan struct{ path, kind, app string }
	var found []orphan
	if err := j.scanSpecs(specs, func(path, kind, app string) {
		found = append(found, orphan{path, kind, app})
	}); err != nil {
		return 0
	}

	seen := map[string]string{}
	dataOf := map[string]bool{}
	remaining := 0
	for _, o := range found {
		if o.kind == "data" {
			dataOf[o.app] = true
		}
		first, ok := st.Seen[o.path]
		if !ok {
			if o.kind == "postgres" && upgrading {
				remaining++
				continue
			}
			first = stamp
		}
		seen[o.path] = first
		since, err := time.Parse(time.RFC3339, first)
		if err != nil {
			seen[o.path] = stamp
			remaining++
			continue
		}
		if !j.due(o.kind, o.path, o.app, since, now, upgrading, list, st) {
			remaining++
			continue
		}
		if err := removeOrphan(o.path, o.kind); err != nil {
			j.Log.Warn("removing an orphan", "path", o.path, "err", err)
			remaining++
			continue
		}
		delete(seen, o.path)
		if o.kind == "data" {
			delete(dataOf, o.app) // an app has one data directory
		}
		j.Log.Info("removed an orphan", "path", o.path, "kind", o.kind, "app", o.app, "orphanSince", first)
		j.Store.Audit("system", "system.reclaim", o.path, store.AuditDetail(map[string]any{"automatic": true, "kind": o.kind, "orphanSince": first}))
	}
	// A path the scan no longer reports is no orphan any more (removed, or
	// taken back by an app, as a rolled-back upgrade takes its cluster back);
	// its clock starts over if it ever is again.
	st.Seen = seen
	// A deleted app's backup is worth remembering only while its data is
	// still here waiting on it.
	live := map[string]bool{}
	for _, a := range list {
		live[a.Name] = true
	}
	for app := range st.Verified {
		if !live[app] && !dataOf[app] {
			delete(st.Verified, app)
		}
	}
	j.saveState(st)
	return remaining
}

// removeOrphan deletes an orphan the sweep found due. A set-aside Postgres
// cluster is first renamed out of the way, in one step: an upgrade that
// starts while a large tree is still being deleted sets its own cluster
// aside under that same name, and must not have it deleted from under it.
func removeOrphan(path, kind string) error {
	if kind == "postgres" {
		gone := path + ".reclaiming"
		if err := os.Rename(path, gone); err != nil {
			return err
		}
		path = gone
	}
	return os.RemoveAll(path)
}

// due reports whether an orphan of kind, first seen at since, may go now.
func (j *Janitor) due(kind, path, app string, since, now time.Time, upgrading bool, list []apps.AppWithSpec, st orphanState) bool {
	switch kind {
	case "builds":
		return now.Sub(since) >= orphanGrace
	case "data":
		if now.Sub(since) < orphanGrace {
			return false
		}
		b, ok := st.Verified[app]
		return ok && j.restorable(b)
	case "postgres":
		if upgrading {
			return false
		}
		// Only a cluster its upgrade marked complete. One without the mark
		// was set aside by an upgrade that never finished (and may hold the
		// only copy of the data, with the live cluster recreated empty), or
		// is a failed attempt a rollback moved aside: the operator's call.
		done, ok := pg.UpgradeCompletedAt(path)
		if !ok {
			return false
		}
		if done.After(since) {
			since = done
		}
		return now.Sub(since) >= pgGrace || j.backedUpSince(since, list)
	}
	return false
}

// backedUpSince reports whether every app on the shared Postgres cluster
// has a verified backup taken after since — at which point the cluster an
// upgrade set aside holds nothing those backups don't. With no such app
// there is nothing to vouch for it, and the clock alone decides.
func (j *Janitor) backedUpSince(since time.Time, list []apps.AppWithSpec) bool {
	n := 0
	for _, a := range list {
		if a.Spec == nil || a.Spec.Needs == nil || a.Spec.Needs.Postgres == nil {
			continue
		}
		n++
		backups, err := j.Store.ListBackups(a.App.ID, 50)
		if err != nil {
			return false
		}
		ok := false
		for _, b := range backups {
			at, err := time.Parse(time.RFC3339, b.CreatedAt)
			if err == nil && at.After(since) && verified(b) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return n > 0
}

// removeAfter is when the orphan at path, of kind and first seen at first,
// goes on its own, as far as the clock goes ("" when it never does) — for
// the page. A Postgres cluster whose upgrade never marked it complete never
// does.
func removeAfter(kind, path, first string) string {
	t, err := time.Parse(time.RFC3339, first)
	if err != nil {
		return ""
	}
	switch kind {
	case "builds", "data":
		return t.Add(orphanGrace).UTC().Format(time.RFC3339)
	case "postgres":
		done, ok := pg.UpgradeCompletedAt(path)
		if !ok {
			return ""
		}
		if done.After(t) {
			t = done
		}
		return t.Add(pgGrace).UTC().Format(time.RFC3339)
	}
	return ""
}
