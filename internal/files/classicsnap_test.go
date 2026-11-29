package files

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gitea.lan/matthew/fog/internal/backup"
	fogstore "gitea.lan/matthew/fog/internal/store"
)

// classicSnapshot lays out one night as the writer before the store left
// it: plain copies under <backups>/files/<stamp>/, the manifest beside them
// listing each with its digest (and what the run reported torn), and the
// "links" row. Nothing writes these any more; boxes that have not finished
// importing still hold them, which is why they are still read.
func classicSnapshot(t *testing.T, m *Manager, backups, stamp string, files map[string]string, torn ...string) fogstore.FileSnapshot {
	t.Helper()
	dir := filepath.Join(backups, backup.FilesDirName, stamp)
	mf := snapManifest{Format: snapshotFormat, CreatedAt: time.Now().UTC().Format(time.RFC3339), Mode: "links", Root: m.Root(), Torn: torn}
	for rel, content := range files {
		put(t, filepath.Join(dir, filepath.FromSlash(rel)), content)
		sum := sha256.Sum256([]byte(content))
		mf.Files = append(mf.Files, snapFile{Path: rel, Size: int64(len(content)), SHA256: hex.EncodeToString(sum[:])})
		mf.Bytes += int64(len(content))
	}
	mf.NewBytes = mf.Bytes
	b, err := json.Marshal(mf)
	if err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(dir, snapshotManifest), string(b))
	id, err := m.Store.CreateFileSnapshot(dir, "links", int64(len(mf.Files)), mf.Bytes, mf.NewBytes, len(torn))
	if err != nil {
		t.Fatal(err)
	}
	return *mustRow(t, m, id)
}

// A box that has not finished importing still holds hardlink snapshots, and
// they stay as usable as they were: listed without their manifest, opened,
// restored from, checked against their digests weekly, and deleted — never
// the last.
func TestClassicSnapshotsAreStillReadAndRestored(t *testing.T) {
	t.Parallel()

	m := newManager(t)
	backups := t.TempDir()
	m.BackupRoot = func() string { return backups }
	// A record whose tree is gone is not listed: it promises a backup that isn't there.
	ghost, err := m.Store.CreateFileSnapshot(filepath.Join(backups, "files", "20251231-011500"), "links", 1, 1, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	old := classicSnapshot(t, m, backups, "20260101-011500", map[string]string{"docs/a.txt": "aaaa", "docs/b.txt": "bb", "gone.txt": "g"})
	last := classicSnapshot(t, m, backups, "20260102-011500", map[string]string{"docs/a.txt": "aaaa-changed", "docs/b.txt": "bb"})
	write(t, m, "docs/a.txt", "aaaa-changed")

	rows, err := m.ListSnapshots()
	if err != nil || len(rows) != 2 || rows[0].ID != last.ID || rows[1].ID != old.ID {
		t.Fatalf("snapshots listed: %+v %v (the one without a tree is %d)", rows, err, ghost)
	}
	l, err := m.SnapshotList(old.ID, "", ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if got := names(l); len(got) != 2 || got[0] != "docs" || got[1] != "gone.txt" {
		t.Errorf("snapshot listing = %v", got)
	}
	if len(l.Entries) > 0 && l.Entries[0].Entries != 2 {
		t.Errorf("snapshot folder listed with %d items, want 2", l.Entries[0].Entries)
	}
	if got, err := snapshotFile(t, m, old.ID, "docs/a.txt"); err != nil || got != "aaaa" {
		t.Errorf("old a.txt = %q %v", got, err)
	}
	if _, _, err := m.SnapshotOpenFile(old.ID, "../"+filepath.Base(last.Path)+"/docs/a.txt"); err == nil {
		t.Error("a path out of the snapshot was opened")
	}

	// Restore the deleted file to where it was, and a folder elsewhere.
	job, err := m.RestoreSnapshot(old.ID, []string{"gone.txt"}, "", false, ConflictAsk)
	if err != nil {
		t.Fatal(err)
	}
	if j := waitJob(t, m, job.ID); j.State != "done" {
		t.Fatalf("restore job: %+v", j)
	}
	if d, err := m.Stat("gone.txt"); err != nil || d.Size != 1 {
		t.Errorf("restored gone.txt: %+v %v", d, err)
	}
	m.Mkdir("recovered")
	job, _ = m.RestoreSnapshot(old.ID, []string{"docs"}, "recovered", true, ConflictAsk)
	if j := waitJob(t, m, job.ID); j.State != "done" {
		t.Fatalf("restore job 2: %+v", j)
	}
	if d, err := m.Stat("recovered/docs/a.txt"); err != nil || d.Size != 4 {
		t.Errorf("restored old a.txt: %+v %v", d, err)
	}
	var c *ConflictError
	if _, err := m.RestoreSnapshot(old.ID, []string{"docs/a.txt"}, "", false, ConflictAsk); !errors.As(err, &c) {
		t.Errorf("restore over existing: %v", err)
	}
	// The whole snapshot, beside what is there: the manifest is not Drive's.
	job, err = m.RestoreSnapshot(old.ID, []string{""}, "", false, ConflictRename)
	if err != nil {
		t.Fatal(err)
	}
	if j := waitJob(t, m, job.ID); j.State != "done" {
		t.Fatalf("whole restore: %+v", j)
	}
	if _, err := os.Lstat(filepath.Join(m.Root(), snapshotManifest)); err == nil {
		t.Error("the manifest was restored into Drive")
	}

	// Verification passes on an intact snapshot and records it; a file that
	// no longer matches its digest is said out loud.
	now := time.Now().UTC()
	m.VerifySnapshots(context.Background(), now)
	if mustRow(t, m, last.ID).VerifiedAt == "" {
		t.Fatal("verify did not record")
	}
	put(t, filepath.Join(last.Path, "docs", "b.txt"), "rot")
	m.VerifySnapshots(context.Background(), now.Add(verifyEvery+time.Hour))
	if activeNotice(t, m, NoticeFilesBackupCorrupt) == "" {
		t.Error("a file that no longer matches its digest raised nothing")
	}

	if err := m.DeleteSnapshot(old.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old.Path); err == nil {
		t.Error("deleted snapshot still on disk")
	}
	if st := m.BackupStatus(now); st.LastMode != "links" {
		t.Errorf("status = %+v", st)
	}
}
