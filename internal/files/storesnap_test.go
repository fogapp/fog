package files

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitea.lan/matthew/fog/internal/chunkstore"
	"gitea.lan/matthew/fog/internal/jobs"
	fogstore "gitea.lan/matthew/fog/internal/store"
)

func storeManager(t *testing.T) (*Manager, *chunkstore.Store, string) {
	t.Helper()
	m := newManager(t)
	backups := t.TempDir()
	return m, attachStore(t, m, backups), backups
}

// attachStore points a manager's backups at a directory and gives it the
// store under it, as fogd wires one: for a test that builds its own manager.
func attachStore(t *testing.T, m *Manager, backups string) *chunkstore.Store {
	t.Helper()
	m.BackupRoot = func() string { return backups }
	cs, err := chunkstore.Open(filepath.Join(backups, "fog-store"), chunkstore.Options{
		IndexPath: filepath.Join(t.TempDir(), "ix.db"), Create: true,
		Params: chunkstore.Params{Min: 2 << 10, Avg: 8 << 10, Max: 32 << 10}, PackSize: 64 << 10})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	m.ChunkStore = func() (*chunkstore.Store, error) { return cs, nil }
	return cs
}

// snapshotFile reads one file of a snapshot back the way Drive's clock menu
// does.
func snapshotFile(t *testing.T, m *Manager, id int64, rel string) (string, error) {
	t.Helper()
	f, _, err := m.SnapshotOpenFile(id, rel)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	return string(b), err
}

func bigContent(seed byte, n int) string {
	b := make([]byte, n)
	x := uint32(seed) + 1
	for i := range b {
		x = x*1664525 + 1013904223
		b[i] = byte(x >> 24)
	}
	return string(b)
}

// Drive snapshots land in the store: excluded folders left out, unchanged
// files carried over unread, and a big file that changes a little costs the
// little.
func TestStoreSnapshotsAreIncremental(t *testing.T) {
	t.Parallel()

	m, cs, backups := storeManager(t)
	ctx := context.Background()
	big := bigContent(1, 600<<10)
	write(t, m, "docs/a.txt", "aaaa")
	write(t, m, "media/big.bin", big)
	write(t, m, "skip/secret.txt", "s")
	if err := m.SetExcluded("skip", true); err != nil {
		t.Fatal(err)
	}
	p := jobs.NewProgress()
	first, err := m.RunSnapshot(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if first.Mode != ModeStore || first.StoreSnapshot == "" || first.Files != 2 || first.Bytes != int64(4+len(big)) {
		t.Fatalf("first = %+v", first)
	}
	if _, err := os.Stat(filepath.Join(backups, "files")); err == nil {
		t.Fatal("a hardlink tree was written beside the store")
	}

	time.Sleep(20 * time.Millisecond)
	edited := []byte(big)
	copy(edited[300<<10:], "a small edit")
	write(t, m, "media/big.bin", string(edited))
	second, err := m.RunSnapshot(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if second.NewBytes*4 > first.NewBytes {
		t.Fatalf("second night stored %d, first %d: a small edit should cost a sliver", second.NewBytes, first.NewBytes)
	}
	snaps, _ := m.ListSnapshots()
	if len(snaps) != 2 {
		t.Fatalf("snapshots %d", len(snaps))
	}

	// Browse the first: the old content is there.
	l, err := m.SnapshotList(first.ID, "", ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, n := range l.Entries {
		names = append(names, n.Name)
	}
	if len(names) != 2 || names[0] != "docs" || names[1] != "media" {
		t.Fatalf("root listing %v", names)
	}
	f, node, err := m.SnapshotOpenFile(first.ID, "media/big.bin")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(f)
	f.Close()
	if string(got) != big || node.Size != int64(len(big)) {
		t.Fatal("first snapshot's file reads back wrong")
	}
	if _, err := m.SnapshotList(first.ID, "skip", ListOpts{}); err == nil {
		t.Fatal("excluded folder is in the snapshot")
	}
	_ = cs
}

// Restoring from a store snapshot puts a deleted file back.
func TestStoreSnapshotRestore(t *testing.T) {
	t.Parallel()

	m, _, _ := storeManager(t)
	ctx := context.Background()
	write(t, m, "docs/a.txt", "precious")
	write(t, m, "docs/sub/b.txt", "also")
	row, err := m.RunSnapshot(ctx, jobs.NewProgress())
	if err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(filepath.Join(m.Root(), "docs"))
	job, err := m.RestoreSnapshot(row.ID, []string{"docs"}, "", false, ConflictRename)
	if err != nil {
		t.Fatal(err)
	}
	if done := waitJob(t, m, job.ID); done.State == "failed" {
		t.Fatalf("restore failed: %s", done.Error)
	}
	for rel, want := range map[string]string{"docs/a.txt": "precious", "docs/sub/b.txt": "also"} {
		got, err := os.ReadFile(filepath.Join(m.Root(), rel))
		if err != nil || string(got) != want {
			t.Fatalf("%s: %q %v", rel, got, err)
		}
	}
}

// The weekly check reads a sample back and marks the snapshot verified;
// damage is reported, not ignored.
func TestStoreSnapshotVerify(t *testing.T) {
	t.Parallel()

	m, cs, _ := storeManager(t)
	write(t, m, "a.txt", bigContent(2, 100<<10))
	row, err := m.RunSnapshot(context.Background(), jobs.NewProgress())
	if err != nil {
		t.Fatal(err)
	}
	m.VerifySnapshots(context.Background(), time.Now())
	if r, _ := m.Store.FileSnapshotByID(row.ID); r.VerifiedAt == "" {
		t.Fatal("not verified")
	}
	// Damage every pack, then verify again a week later.
	st, _ := cs.Stats()
	_ = st
	filepath.Walk(filepath.Join(cs.Dir(), "packs"), func(p string, info os.FileInfo, err error) error {
		if err == nil && info.Mode().IsRegular() {
			f, _ := os.OpenFile(p, os.O_RDWR, 0)
			f.WriteAt(bytes.Repeat([]byte{0xaa}, 512), 16)
			f.Close()
		}
		return nil
	})
	m.Store.DB().Exec(`UPDATE file_snapshots SET verified_at = ''`)
	m.VerifySnapshots(context.Background(), time.Now())
	if r, _ := m.Store.FileSnapshotByID(row.ID); r.VerifiedAt != "" {
		t.Fatal("damaged snapshot marked verified")
	}
}

// Hardlink snapshots from before the store are brought into it and their
// trees removed; history carries over, and so does what a night said it
// could not read whole.
func TestImportClassicSnapshots(t *testing.T) {
	t.Parallel()

	m, cs, backups := storeManager(t)
	ctx := context.Background()
	// Two nights from before the store, the unchanged file one inode in
	// both, and a file the second night's run reported torn.
	one := classicSnapshot(t, m, backups, "20260101-011500", map[string]string{"a.txt": "night one", "keep.txt": "unchanged"})
	two := classicSnapshot(t, m, backups, "20260102-011500", map[string]string{"a.txt": "night two", "keep.txt": "unchanged"}, "a.txt")
	os.Remove(filepath.Join(two.Path, "keep.txt"))
	if err := os.Link(filepath.Join(one.Path, "keep.txt"), filepath.Join(two.Path, "keep.txt")); err != nil {
		t.Fatal(err)
	}
	// Tonight's snapshot goes to the store and imports the old ones.
	write(t, m, "a.txt", "night three")
	if _, err := m.RunSnapshot(ctx, jobs.NewProgress()); err != nil {
		t.Fatal(err)
	}
	for _, old := range []int64{one.ID, two.ID} {
		r, err := m.Store.FileSnapshotByID(old)
		if err != nil || r.Mode != ModeStore || r.StoreSnapshot == "" {
			t.Fatalf("not imported: %+v %v", r, err)
		}
		if _, err := os.Stat(r.Path); err == nil {
			t.Fatalf("imported tree %s still on disk", r.Path)
		}
	}
	for id, want := range map[int64]string{one.ID: "night one", two.ID: "night two"} {
		if got, err := snapshotFile(t, m, id, "a.txt"); err != nil || got != want {
			t.Fatalf("imported a.txt reads %q (%v), want %q", got, err, want)
		}
	}
	if _, err := os.Stat(filepath.Join(backups, "files")); err == nil {
		t.Fatal("the old snapshots folder is still there")
	}
	_, se, _ := m.storeEntries(cs, mustRow(t, m, two.ID))
	if kids := se.sortedKids(""); len(kids) != 2 {
		t.Fatalf("night two holds %v", kids)
	}
	for id, want := range map[int64]int{one.ID: 0, two.ID: 1} {
		snap, err := cs.Snapshot(mustRow(t, m, id).StoreSnapshot)
		if err != nil {
			t.Fatal(err)
		}
		var meta driveMeta
		json.Unmarshal(snap.Meta, &meta)
		if len(meta.Torn) != want || (want == 1 && meta.Torn[0] != "a.txt") {
			t.Fatalf("imported snapshot %d records torn files %q", id, meta.Torn)
		}
	}
}

func mustRow(t *testing.T, m *Manager, id int64) *fogstore.FileSnapshot {
	t.Helper()
	r, err := m.Store.FileSnapshotByID(id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Importing an SMB mirror keeps what it had set aside as deleted, until it
// is 30 days old.
func TestMirrorImportKeepsDeletions(t *testing.T) {
	t.Parallel()

	m, _, backups := storeManager(t)
	ctx := context.Background()
	mirror := filepath.Join(backups, "files", "mirror")
	stamp := time.Now().UTC().Format("20060102-150405")
	put(t, filepath.Join(mirror, mirrorDeleted, stamp, "oops.txt"), "deleted yesterday")
	put(t, filepath.Join(mirror, "here.txt"), "still here")
	put(t, filepath.Join(mirror, snapshotManifest), `{"format":"fog-files-snapshot/1","files":[]}`)
	if _, err := m.Store.CreateFileSnapshot(mirror, "mirror", 1, 10, 10, 0); err != nil {
		t.Fatal(err)
	}
	write(t, m, "here.txt", "still here")
	if _, err := m.RunSnapshot(ctx, jobs.NewProgress()); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(backups, "files", keptDeletedDir, stamp, "oops.txt"))
	if err != nil || string(got) != "deleted yesterday" {
		t.Fatalf("set-aside deletion lost: %q %v", got, err)
	}
	if _, err := os.Stat(mirror); err == nil {
		t.Fatal("mirror tree not removed after import")
	}
}

// A Drive snapshot that cannot fit is refused before it writes anything —
// it used to fill the disk file by file until the floor stopped it, leaving
// what it wrote for the next collection — and the notice says which folder
// holds the bytes, two levels deep so it names the one to exclude.
func TestStoreSnapshotThatCannotFitWritesNothing(t *testing.T) {
	m, cs, _ := storeManager(t)
	write(t, m, "Content/Models/blob", bigContent(2, 200<<10))
	write(t, m, "Content/Docs/a.txt", "aaaa")
	before, _ := cs.Stats()
	// A disk with 100 KiB above its floor: the models do not fit.
	stubDiskSpace(t, minFreeBytes+100<<10, 1<<30)
	_, err := m.RunSnapshot(context.Background(), jobs.NewProgress())
	if !errors.Is(err, ErrBackupDiskFull) {
		t.Fatalf("err = %v", err)
	}
	if after, _ := cs.Stats(); after.Bytes != before.Bytes || after.Packs != before.Packs {
		t.Fatalf("a refused run wrote into the store: %+v → %+v", before, after)
	}
	notices, _ := m.Store.ActiveNotices()
	var body string
	for _, n := range notices {
		if n.Kind == NoticeFilesBackupNoSpace {
			body = n.Body
		}
	}
	if !strings.Contains(body, "Content/Models (") || !strings.Contains(body, "Nothing was written") {
		t.Fatalf("the notice must name the folder holding the bytes: %q", body)
	}

	// Excluded, it fits, and the scheduler need not wait for room to try.
	if m.excludesChanged() {
		t.Fatal("nothing has changed since the refusal")
	}
	if err := m.SetExcluded("Content/Models", true); err != nil {
		t.Fatal(err)
	}
	if !m.excludesChanged() {
		t.Fatal("excluding a folder after a refusal is reason to try again")
	}
	if _, err := m.RunSnapshot(context.Background(), jobs.NewProgress()); err != nil {
		t.Fatalf("with the models excluded: %v", err)
	}
}

// Nothing new to read: a run is not refused for the disk's sake, however
// full — it writes next to nothing.
func TestStoreSnapshotWithNothingNewIsNotRefused(t *testing.T) {
	m, _, _ := storeManager(t)
	write(t, m, "docs/a.txt", "aaaa")
	if _, err := m.RunSnapshot(context.Background(), jobs.NewProgress()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	stubDiskSpace(t, minFreeBytes/2, 1<<30)
	if _, err := m.RunSnapshot(context.Background(), jobs.NewProgress()); err != nil {
		t.Fatalf("an unchanged Drive under the floor: %v", err)
	}
}
