package files

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"gitea.lan/matthew/fog/internal/backup"
	"gitea.lan/matthew/fog/internal/fsx"
	"gitea.lan/matthew/fog/internal/jobs"
	"gitea.lan/matthew/fog/internal/loop"
	"gitea.lan/matthew/fog/internal/nas"
	"gitea.lan/matthew/fog/internal/store"
)

// The files backup: when a snapshot runs, what it reports, and reading one
// back. Snapshots are written into the incremental store (storesnap.go).
//
// Before the store, every run produced a complete tree under
// <backupDir>/files/<stamp>/ in which a file unchanged since the previous
// snapshot was a hardlink to that snapshot's inode, with a manifest beside
// the tree listing every file and its digest; a target without hardlinks
// (CIFS, typically) got a single rolling mirror instead, with deletions
// parked under .deleted/<stamp>/ for a month. Nothing writes those any
// more, but a box holds the ones it has until the nightly import has
// brought them into the store, so browsing, restoring, verifying and
// deleting them stays here.

const (
	// SettingFilesBackup is "on" (or empty — the default) or "off".
	SettingFilesBackup = "files_backup"

	NoticeFilesBackupStale   = "files-backup-stale"
	NoticeFilesBackupFailed  = "files-backup-failed" // cleared by the next snapshot that succeeds
	NoticeFilesBackupNoLinks = "files-backup-nolinks"
	NoticeFilesBackupCorrupt = "files-backup-corrupt"
	NoticeFilesBackupNoSpace = "files-backup-nospace"
	// NoticeFilesTooDeep: the last snapshot left out folders nested past
	// MaxDepth.
	NoticeFilesTooDeep = "files-backup-toodeep"

	snapshotManifest = ".fog-snapshot.json"
	snapshotFormat   = "fog-files-snapshot/1"
	mirrorDeleted    = ".deleted"

	// staleAfter mirrors the app backups' dead-man's switch.
	staleAfter = 26 * time.Hour
	// verifyEvery is how often the newest snapshot is sample-rehashed, and
	// verifySampleMax the most files one check rehashes.
	verifyEvery     = 7 * 24 * time.Hour
	verifySampleMax = 200
	// mirrorDeletedKeep is how long a mirror keeps what the root deleted.
	mirrorDeletedKeep = 30 * 24 * time.Hour
	// minFreeBytes: a snapshot stops before it leaves the backup disk with
	// less than backup.FreeFloor free — the floor app backups keep too, so
	// the two never disagree about how full the disk they share may get.
	minFreeBytes = backup.MinFreeBytes
)

var ErrSnapshotRunning = errors.New("a files snapshot is already running")
var ErrBackupsOff = errors.New("files backups are off")
var ErrLastSnapshot = errors.New("this is the only snapshot; it stays")
var ErrBackupDiskFull = errors.New("the backup disk is nearly full")

// BackupEnabled reads files_backup: on unless explicitly off.
func (m *Manager) BackupEnabled() bool {
	v, _ := m.Store.GetSetting(SettingFilesBackup)
	return v != "off"
}

// snapshotsDir is where snapshots live: <backupDir>/files.
func (m *Manager) snapshotsDir() (string, error) {
	if m.BackupRoot == nil {
		return "", errors.New("no backup directory is configured")
	}
	dir := m.BackupRoot()
	if name, reason := m.shareState(dir); reason != "" {
		return "", fmt.Errorf("the backup directory %s is on the NAS share %q, which is %s — refusing to write to the local disk in its place", dir, name, reason)
	}
	return filepath.Join(dir, backup.FilesDirName), nil
}

type snapFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	Mtime  int64  `json:"mtime"` // unix nanos
	Inode  int64  `json:"inode"`
	SHA256 string `json:"sha256"`
	// Linked: carried over from the previous snapshot as a hardlink.
	Linked bool `json:"linked,omitempty"`
}

type snapManifest struct {
	Format    string     `json:"format"`
	CreatedAt string     `json:"created_at"`
	Mode      string     `json:"mode"`
	Root      string     `json:"root"`
	Files     []snapFile `json:"files"`
	Excluded  []string   `json:"excluded,omitempty"`
	Torn      []string   `json:"torn,omitempty"`
	// Collided lists what was left out because the backup disk could not
	// hold it beside another entry: "X" next to "x/" on a case-insensitive
	// target. One app's names must not stop everyone's backup.
	Collided []string `json:"collided,omitempty"`
	Bytes    int64    `json:"bytes"`
	NewBytes int64    `json:"new_bytes"`
}

func readManifest(dir string) (*snapManifest, error) {
	b, err := os.ReadFile(filepath.Join(dir, snapshotManifest))
	if err != nil {
		return nil, err
	}
	var mf snapManifest
	if err := json.Unmarshal(b, &mf); err != nil {
		return nil, err
	}
	if mf.Format != snapshotFormat {
		return nil, fmt.Errorf("unexpected manifest format %q", mf.Format)
	}
	return &mf, nil
}

// sampleManifest picks up to n random entries of a manifest's files by
// reservoir sampling as it streams, never holding the whole list — the
// weekly verify needs two hundred entries, not a million. Returns the
// sample and how many files the manifest lists.
func sampleManifest(dir string, rng *rand.Rand, n func(total int) int, cap int) ([]snapFile, int, error) {
	f, err := os.Open(filepath.Join(dir, snapshotManifest))
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	dec := json.NewDecoder(bufio.NewReaderSize(f, 1<<16))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, 0, fmt.Errorf("manifest is not an object")
	}
	var format string
	var res []snapFile
	total := 0
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, 0, err
		}
		switch t {
		case "format":
			if err := dec.Decode(&format); err != nil {
				return nil, 0, err
			}
		case "files":
			if t, err := dec.Token(); err != nil || t != json.Delim('[') {
				if t == nil && err == nil {
					continue // "files": null
				}
				return nil, 0, fmt.Errorf("manifest files is not a list")
			}
			for dec.More() {
				var sf snapFile
				if err := dec.Decode(&sf); err != nil {
					return nil, 0, err
				}
				total++
				if len(res) < cap {
					res = append(res, sf)
				} else if j := rng.Intn(total); j < cap {
					res[j] = sf
				}
			}
			if _, err := dec.Token(); err != nil {
				return nil, 0, err
			}
		default:
			var skip json.RawMessage
			if err := dec.Decode(&skip); err != nil {
				return nil, 0, err
			}
		}
	}
	if format != snapshotFormat {
		return nil, 0, fmt.Errorf("unexpected manifest format %q", format)
	}
	// The reservoir holds a uniform sample of cap; the run wants n of
	// them, which is a uniform sample too.
	if k := n(total); k < len(res) {
		rng.Shuffle(len(res), func(i, j int) { res[i], res[j] = res[j], res[i] })
		res = res[:k]
	}
	return res, total, nil
}

// RunSnapshot writes one snapshot now. It is the body of the "snapshot"
// job; callers go through StartSnapshot, whose exclusive job is what keeps
// two runs from overlapping.
func (m *Manager) RunSnapshot(ctx context.Context, p *jobs.Progress) (store.FileSnapshot, error) {
	return m.runStoreSnapshot(ctx, p)
}

// snapWalk visits the root pre-order with lstat info, skipping .fog.
// deep, when set, is told of each folder left out for being past MaxDepth.
func (m *Manager) snapWalk(ctx context.Context, root *os.Root, rel string, deep func(rel string), fn func(rel string, info fs.FileInfo) error) error {
	info, err := lstatNF(root, rel)
	if err != nil {
		return err
	}
	// A directory that vanished mid-walk is not a failed backup, and nor is
	// one nested past MaxDepth: an app can build a tree no walk finishes,
	// and that must not stop everyone else's files being backed up. It is
	// left out, and said so: here in the log, and by the run in the Inbox
	// (noteTooDeep).
	return walkTreeOpts(ctx, root, rel, info, walkOpts{vanishedOK: true, tooDeep: func(p string) {
		if deep != nil {
			deep(p)
		}
		m.Log.Warn("files snapshot: folder too deep to back up, left out", "path", DisplayName(p), "max_depth", MaxDepth)
	}}, fn)
}

// diskFull remembers that a run could not fit and how much it needed, so
// the scheduler stops retrying hourly: free space does not grow by itself,
// and each doomed attempt costs a walk of the whole Drive.
func (m *Manager) diskFull(need int64) {
	excl := m.excludes().key()
	m.snapFullMu.Lock()
	defer m.snapFullMu.Unlock()
	m.snapFullAt, m.snapFullNeed, m.snapFullExcl = time.Now(), need, excl
}

// excludesChanged says whether folders have been excluded (or included)
// since the last run was refused for want of space: what it needed is then
// no longer what the next run needs, so it is worth trying again now.
func (m *Manager) excludesChanged() bool {
	m.snapFullMu.Lock()
	was := m.snapFullExcl
	m.snapFullMu.Unlock()
	return m.excludes().key() != was
}

// roomNow says whether the backup disk has since gained room for what the
// last refused run needed.
func (m *Manager) roomNow() bool {
	m.snapFullMu.Lock()
	need := m.snapFullNeed
	m.snapFullMu.Unlock()
	base, err := m.snapshotsDir()
	if err != nil {
		return false
	}
	return checkSpace(base, need) == nil
}

// checkSpace refuses a copy of size bytes into dir that would leave its
// filesystem below the free-space floor.
func checkSpace(dir string, size int64) error {
	avail, total, ok := diskSpace(dir)
	if !ok {
		return nil // can't tell; the write itself will say if it fails
	}
	if floor := freeFloor(total); avail-size < floor {
		return diskFullError(dir, avail, size, floor)
	}
	return nil
}

func freeFloor(total int64) int64 {
	return backup.FreeFloor(total)
}

func diskFullError(dir string, avail, size, floor int64) error {
	return fmt.Errorf("%w: %s free on %s, and the next file needs %s while %s must stay free",
		ErrBackupDiskFull, fsx.HumanBytes(avail), dir, fsx.HumanBytes(size), fsx.HumanBytes(floor))
}

// spaceRecheck is how much a snapshot copies between looks at the backup
// disk's free space.
const spaceRecheck = 256 << 20

// spaceGauge keeps a snapshot from filling the backup disk past its floor
// without asking the filesystem before every file: a statfs on a NAS is a
// goroutine and a timer (nas.Statfs), and a Drive is mostly small files.
// It reads the free space once, counts down what each copy takes from it,
// and reads again after spaceRecheck bytes — other writers share the disk
// — or when the next file is bigger than the room it last saw.
type spaceGauge struct {
	dir   string
	read  bool
	avail int64 // as of the last read, less what was copied since
	floor int64
	since int64 // bytes copied since the last read
	blind bool  // the last read could not tell
}

// reserve refuses a copy of size bytes that would take the disk below its
// floor, and otherwise counts it as taken.
func (g *spaceGauge) reserve(size int64) error {
	if !g.read || g.since >= spaceRecheck || (!g.blind && g.avail-size < g.floor) {
		avail, total, ok := diskSpace(g.dir)
		g.read, g.since, g.blind = true, 0, !ok
		g.avail, g.floor = avail, freeFloor(total)
	}
	if g.blind {
		g.since += size
		return nil // can't tell; the write itself will say if it fails
	}
	if g.avail-size < g.floor {
		return diskFullError(g.dir, g.avail, size, g.floor)
	}
	g.avail -= size
	g.since += size
	return nil
}

// diskSpace reports the bytes available to us and the filesystem's size.
// The backup directory is often on a NAS, so it goes through nas.Statfs: a
// dead hard mount answers "can't tell" instead of hanging the snapshot.
// A variable so tests decide how full the disk is, not the machine running
// them.
var diskSpace = func(dir string) (avail, total int64, ok bool) {
	st, stale, err := nas.Statfs(dir)
	if err != nil || stale {
		return 0, 0, false
	}
	bsize := int64(st.Bsize)
	return int64(st.Bavail) * bsize, int64(st.Blocks) * bsize, true
}

// StartSnapshot runs a snapshot as a job.
func (m *Manager) StartSnapshot(label string) (jobs.Job, error) {
	if _, err := m.snapshotsDir(); err != nil {
		return jobs.Job{}, err
	}
	job, ok := m.Jobs.StartExclusive("snapshot", label, func(ctx context.Context, p *jobs.Progress) error {
		release, err := m.holdBackups()
		if err != nil {
			return err
		}
		defer release()
		row, err := m.RunSnapshot(ctx, p)
		if err != nil {
			m.Log.Warn("files snapshot failed", "err", err)
			if m.Notify != nil {
				// The error can carry a path, and a path is whatever an
				// app named its files: shown as DisplayName, never raw.
				m.Notify("Drive backup failed", DisplayName(err.Error()), false)
			}
			m.Store.CreateNotice(NoticeFilesBackupFailed, "", "Drive backup failed",
				"Fog will try again at the next scheduled time. The error was: "+DisplayName(err.Error()))
			return err
		}
		m.Store.DismissNoticeByKind(NoticeFilesBackupFailed, "")
		p.Result(row)
		return nil
	}, backupMoveJob)
	if !ok {
		return jobs.Job{}, ErrSnapshotRunning
	}
	return job, nil
}

// SnapshotLoop is the scheduler: every five minutes, if backups are on and
// an hour is set and no snapshot has landed since it was due, run one.
// Due-ness comes from the store, so a restart neither skips nor repeats a
// night. Files go after the apps' own hour so an app backup never queues
// behind a large file copy: the check simply starts fifteen minutes later.
func (m *Manager) SnapshotLoop(ctx context.Context) {
	loop.Every(ctx, 90*time.Second, 5*time.Minute, func(ctx context.Context) {
		m.runDue(ctx, time.Now().UTC())
	})
}

func (m *Manager) runDue(ctx context.Context, now time.Time) {
	m.checkStaleness(now)
	if !m.BackupEnabled() {
		return
	}
	hour, ok := m.scheduledHour()
	if !ok {
		return
	}
	due := time.Date(now.Year(), now.Month(), now.Day(), hour, 15, 0, 0, time.UTC)
	if due.After(now) {
		due = due.Add(-24 * time.Hour)
	}
	last, _ := m.Store.LatestFileSnapshotAt()
	if last != "" {
		if t, err := time.Parse(time.RFC3339, last); err == nil && !t.Before(due) {
			return
		}
	}
	// The backup directory is moving; the next tick after it is due still.
	if m.Jobs.Running(backupMoveJob) {
		return
	}
	// One attempt per hour when it keeps failing (a NAS that is away).
	if !m.lastSnapAttempt.IsZero() && now.Sub(m.lastSnapAttempt) < time.Hour {
		return
	}
	// A run that could not fit since this night's due waits for tomorrow's,
	// unless room has been made since or the excludes have changed.
	m.snapFullMu.Lock()
	fullAt := m.snapFullAt
	m.snapFullMu.Unlock()
	if !fullAt.IsZero() && !fullAt.Before(due) && !m.roomNow() && !m.excludesChanged() {
		return
	}
	m.lastSnapAttempt = now
	if _, err := m.StartSnapshot("Nightly files snapshot"); err != nil && !errors.Is(err, ErrSnapshotRunning) {
		m.Log.Warn("files snapshot", "err", err)
	}
}

func (m *Manager) scheduledHour() (int, bool) {
	v, _ := m.Store.GetSetting(backup.SettingBackupHourUTC)
	if v == "" {
		return 0, false
	}
	h, err := strconv.Atoi(v)
	if err != nil || h < 0 || h > 23 {
		return 0, false
	}
	return h, true
}

// overdue says whether Drive's newest snapshot, taken at last ("" for none
// yet), is too old. Before the first one, what counts is how long there has
// been an hour to take it at: a server set up this afternoon owes nothing
// until a night has passed. Nor does an empty Drive, ever.
func (m *Manager) overdue(last string, now time.Time) bool {
	since, err := time.Parse(time.RFC3339, last)
	if last == "" {
		since, err = m.Store.SettingChangedAt(backup.SettingBackupHourUTC)
	}
	if err != nil || now.Sub(since) <= staleAfter {
		return false
	}
	if last == "" {
		has, _ := hasContent(m.Root())
		return has
	}
	return true
}

// checkStaleness is the dead-man's switch: scheduled, and the newest
// snapshot missing or older than staleAfter, raises a notice (and one
// ntfy a day). Nothing to say when there is nothing to back up yet.
func (m *Manager) checkStaleness(now time.Time) {
	if !m.BackupEnabled() {
		m.Store.DismissNoticeByKind(NoticeFilesBackupStale, "")
		return
	}
	if _, ok := m.scheduledHour(); !ok {
		return
	}
	last, _ := m.Store.LatestFileSnapshotAt()
	if !m.overdue(last, now) {
		m.Store.DismissNoticeByKind(NoticeFilesBackupStale, "")
		return
	}
	m.Store.CreateNotice(NoticeFilesBackupStale, "", "Drive backup is overdue",
		"The nightly Drive snapshot has not landed in over a day. If the backup directory is on a NAS, check that the share is mounted (Settings → Storage → Disks & shares).")
	if m.Notify != nil && (m.lastStaleAlert.IsZero() || now.Sub(m.lastStaleAlert) > 24*time.Hour) {
		m.lastStaleAlert = now
		m.Notify("Drive backup is overdue", "No Drive snapshot in over a day.", false)
	}
}

// BackupStatus is the Files row of the fleet backup view.
type BackupStatus struct {
	Enabled        bool   `json:"enabled"`
	HourUTC        *int   `json:"hourUTC"`
	NextAt         string `json:"nextAt,omitempty"`
	LastAt         string `json:"lastAt,omitempty"`
	LastBytes      int64  `json:"lastBytes,omitempty"`
	LastNewBytes   int64  `json:"lastNewBytes,omitempty"`
	LastFiles      int64  `json:"lastFiles,omitempty"`
	LastMode       string `json:"lastMode,omitempty" ts:"\"links\" | \"mirror\" | \"store\""`
	LastWarnings   int    `json:"lastWarnings,omitempty"`
	LastVerifiedAt string `json:"lastVerifiedAt,omitempty"`
	Stale          bool   `json:"stale"`
	Running        bool   `json:"running"`
	Snapshots      int    `json:"snapshots"`
	Excluded       int    `json:"excluded"`
	// Target is the snapshots directory, for the operator's orientation.
	Target string `json:"target,omitempty"`
	Error  string `json:"error,omitempty"`
	// Offsite is the newest snapshot's state in the offsite targets.
	Offsite string `json:"offsite,omitempty" ts:"\"\" | \"verified\" | \"stored\" | \"uploading\" | \"pending\""`
}

func (m *Manager) BackupStatus(now time.Time) BackupStatus {
	st := BackupStatus{Enabled: m.BackupEnabled(), Running: m.Jobs.Running("snapshot")}
	if dir, err := m.snapshotsDir(); err == nil {
		st.Target = dir
	} else {
		st.Error = err.Error()
	}
	rows, _ := m.Store.ListFileSnapshots()
	st.Snapshots = len(rows)
	if len(rows) > 0 {
		r := rows[0]
		st.LastAt, st.LastBytes, st.LastNewBytes, st.LastFiles = r.CreatedAt, r.Bytes, r.NewBytes, r.Files
		st.LastMode, st.LastWarnings, st.LastVerifiedAt = r.Mode, r.Warnings, r.VerifiedAt
		offsite, _ := m.Store.OffsiteStatesOf(store.OffsiteKindFilesSnapshot)
		st.Offsite = offsite.Of(strconv.FormatInt(r.ID, 10))
	}
	if ex, err := m.Store.ListFileExcludes(); err == nil {
		st.Excluded = len(ex)
	}
	if st.Enabled {
		if hour, ok := m.scheduledHour(); ok {
			h := hour
			st.HourUTC = &h
			next := time.Date(now.Year(), now.Month(), now.Day(), hour, 15, 0, 0, time.UTC)
			if !next.After(now) {
				next = next.Add(24 * time.Hour)
			}
			st.NextAt = next.Format(time.RFC3339)
			st.Stale = m.overdue(st.LastAt, now)
		}
	}
	return st
}

// ListSnapshots returns the recorded snapshots that are still on disk.
func (m *Manager) ListSnapshots() ([]store.FileSnapshot, error) {
	rows, err := m.Store.ListFileSnapshots()
	if err != nil {
		return nil, err
	}
	offsite, _ := m.Store.OffsiteStatesOf(store.OffsiteKindFilesSnapshot)
	out := []store.FileSnapshot{}
	for _, r := range rows {
		_, err := os.Stat(filepath.Join(r.Path, snapshotManifest))
		if r.Mode == ModeStore || err == nil {
			r.Offsite = offsite.Of(strconv.FormatInt(r.ID, 10))
			out = append(out, r)
		}
	}
	return out, nil
}

// DeleteSnapshot removes one snapshot for good, never the last.
func (m *Manager) DeleteSnapshot(id int64) error {
	release, err := m.holdBackups()
	if err != nil {
		return err
	}
	defer release()
	rows, err := m.Store.ListFileSnapshots()
	if err != nil {
		return err
	}
	links := 0
	var row *store.FileSnapshot
	for i := range rows {
		if rows[i].Mode == "links" || rows[i].Mode == ModeStore {
			links++
		}
		if rows[i].ID == id {
			row = &rows[i]
		}
	}
	if row == nil {
		return ErrNotFound
	}
	if row.Mode == "mirror" {
		return errors.New("a mirror is the only copy; it cannot be deleted from here")
	}
	if links <= 1 {
		return ErrLastSnapshot
	}
	if row.Mode == ModeStore {
		cs, err := m.chunkStore()
		if err != nil {
			return err
		}
		if err := cs.Delete(row.StoreSnapshot); err != nil {
			return err
		}
		return m.Store.DeleteFileSnapshot(id)
	}
	if err := os.RemoveAll(row.Path); err != nil {
		return err
	}
	return m.Store.DeleteFileSnapshot(id)
}

// ---- browsing a snapshot ----

// snapshotRoot opens a snapshot's tree read-only through *os.Root.
func (m *Manager) snapshotRoot(id int64) (*os.Root, *store.FileSnapshot, error) {
	row, err := m.Store.FileSnapshotByID(id)
	if err != nil {
		return nil, nil, ErrNotFound
	}
	root, err := os.OpenRoot(row.Path)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	return root, row, nil
}

func snapNode(rel string, fi fs.FileInfo) Node {
	n := Node{Path: rel, Name: fi.Name(), Kind: kindOf(fi.Mode()), mtime: fi.ModTime().UnixNano()}
	n.Modified = fi.ModTime().UTC().Format(time.RFC3339)
	n.Mode = fi.Mode().String()
	if n.Kind == "file" {
		n.Size = fi.Size()
		n.Mime = MimeFor(n.Name)
	}
	return n
}

// SnapshotList lists one directory of a snapshot. No index: the tree is
// read and sorted in memory, and the cursor is an offset. Snapshot
// directories are as big as the root's, so this is fine for the same
// reason the root's are.
func (m *Manager) SnapshotList(id int64, rel string, o ListOpts) (Listing, error) {
	if row, err := m.Store.FileSnapshotByID(id); err == nil && row.Mode == ModeStore {
		return m.storeList(row, rel, o)
	}
	root, _, err := m.snapshotRoot(id)
	if err != nil {
		return Listing{}, err
	}
	defer root.Close()
	// No link followed, here as in the live root: a snapshot is a copy of
	// what apps wrote.
	info, err := lstatNF(root, rel)
	if err != nil {
		return Listing{}, mapOSError(err)
	}
	if !info.IsDir() {
		return Listing{}, ErrNotDirectory
	}
	dfd, err := openDirFD(root, rel)
	if err != nil {
		return Listing{}, mapOSError(err)
	}
	// Each entry lstat'ed through the folder's descriptor (readEntriesAt),
	// never through a path made from a descriptor's name.
	ents, err := readEntriesAt(dfd)
	unix.Close(dfd)
	if err != nil {
		return Listing{}, err
	}
	var nodes []Node
	for _, fi := range ents {
		if rel == "" && (fi.Name() == snapshotManifest || fi.Name() == mirrorDeleted) {
			continue
		}
		nodes = append(nodes, snapNode(Join(rel, fi.Name()), fi))
	}
	if o.Sort == "" {
		o.Sort = SortName
	}
	sortNodes(nodes, o.Sort, o.Desc)
	if o.Limit <= 0 || o.Limit > 2000 {
		o.Limit = 500
	}
	start, _ := strconv.Atoi(o.Cursor)
	if start < 0 || start > len(nodes) {
		start = 0
	}
	end := start + o.Limit
	next := ""
	if end < len(nodes) {
		next = strconv.Itoa(end)
	} else {
		end = len(nodes)
	}
	page := nodes[start:end]
	if page == nil {
		page = []Node{}
	}
	// Item counts for just the folders on this page: each is a directory
	// read, often on a NAS, and the rest of the listing never shows them.
	for i := range page {
		if page[i].Kind != "dir" {
			continue
		}
		if sub, err := openDirNF(root, page[i].Path); err == nil {
			if names, err := sub.Readdirnames(-1); err == nil {
				page[i].Entries = len(names)
			}
			sub.Close()
		}
	}
	dir := snapNode(rel, info)
	if rel == "" {
		dir.Name = ""
	}
	dir.Entries = len(nodes)
	l := Listing{Path: rel, Root: rel == "", Dir: dir, Entries: page, Next: next, Total: len(nodes), Sort: o.Sort, Desc: o.Desc}
	if rel != "" {
		l.Parent, _ = Split(rel)
	}
	return l, nil
}

func sortNodes(nodes []Node, s Sort, desc bool) {
	slices.SortFunc(nodes, func(a, b Node) int {
		if a.IsDir() != b.IsDir() {
			if a.IsDir() {
				return -1
			}
			return 1
		}
		var c int
		switch s {
		case SortMtime:
			c = cmp.Compare(a.mtime, b.mtime)
		case SortSize:
			c = cmp.Compare(a.Size, b.Size)
		case SortKind:
			c = cmp.Compare(strings.ToLower(a.Mime), strings.ToLower(b.Mime))
		default:
			c = cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		}
		if desc {
			c = -c
		}
		// Ties break by name, ascending either way — as the live listing
		// breaks them by id — so equal keys keep one order in both
		// directions instead of whatever the sort leaves them in.
		if c == 0 {
			c = cmp.Or(cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.Name, b.Name))
		}
		return c
	})
}

// SnapshotOpenFile opens one file of a snapshot for reading, from any
// offset. The node's Modified is when the file was last changed.
func (m *Manager) SnapshotOpenFile(id int64, rel string) (io.ReadSeekCloser, Node, error) {
	if row, err := m.Store.FileSnapshotByID(id); err == nil && row.Mode == ModeStore {
		return m.storeOpenFile(row, rel)
	}
	root, _, err := m.snapshotRoot(id)
	if err != nil {
		return nil, Node{}, err
	}
	defer root.Close()
	if rel == "" {
		return nil, Node{}, ErrIsDirectory
	}
	f, info, err := openFileNF(root, rel)
	if err != nil {
		return nil, Node{}, mapOSError(err)
	}
	return f, snapNode(rel, info), nil
}

// RestoreSnapshot copies entries out of a snapshot into the root — to
// their original place, or into the folder to — as a job. Copies, never
// links: the snapshot stays what it was.
func (m *Manager) RestoreSnapshot(id int64, rels []string, to string, toSet bool, c Conflict) (_ jobs.Job, err error) {
	release, err := m.holdBackups()
	if err != nil {
		return jobs.Job{}, err
	}
	// Held until the job is done; released here only if it never starts.
	started := false
	defer func() {
		if !started {
			release()
		}
	}()
	if row, err := m.Store.FileSnapshotByID(id); err == nil && row.Mode == ModeStore {
		started = true // storeRestore releases on every path
		return m.storeRestore(row, rels, to, toSet, c, release)
	}
	snap, row, err := m.snapshotRoot(id)
	if err != nil {
		return jobs.Job{}, err
	}
	root, ix, err := m.rootAndIndex()
	if err != nil {
		snap.Close()
		return jobs.Job{}, err
	}
	if toSet {
		if err := requireDir(root, to); err != nil {
			snap.Close()
			return jobs.Job{}, err
		}
	}
	// Conflicts are decided up front for "ask".
	for _, rel := range rels {
		if !exists(snap, rel) && rel != "" {
			snap.Close()
			return jobs.Job{}, ErrNotFound
		}
		dest := restoreDest(rel, to, toSet)
		if c == ConflictAsk && dest != "" && exists(root, dest) {
			m.refreshDir(root, ix, parentOfRel(dest), false)
			n, _ := ix.Get(dest)
			snap.Close()
			return jobs.Job{}, &ConflictError{Path: dest, Existing: n}
		}
	}
	label := fmt.Sprintf("Restore from %s", row.CreatedAt[:10])
	started = true
	return m.Jobs.Start("restore", label, func(ctx context.Context, p *jobs.Progress) error {
		defer release()
		defer snap.Close()
		var total int64
		for _, rel := range rels {
			total += treeSize(snap, rel)
		}
		p.Set("", 0, total)
		var out []string
		om := &opMounts{}
		for _, rel := range rels {
			if err := ctx.Err(); err != nil {
				return err
			}
			dest := restoreDest(rel, to, toSet)
			if dest == "" {
				// The whole snapshot into the root: entry by entry.
				ents, err := readDir(snap, "")
				if err != nil {
					return err
				}
				for _, fi := range ents {
					if fi.Name() == snapshotManifest || fi.Name() == mirrorDeleted {
						continue
					}
					d, err := m.restoreOne(ctx, snap, root, ix, fi.Name(), "", fi.Name(), c, om, p)
					if err != nil {
						return err
					}
					if d != "" {
						out = append(out, d)
					}
				}
				continue
			}
			parent, name := Split(dest)
			d, err := m.restoreOne(ctx, snap, root, ix, rel, parent, name, c, om, p)
			if err != nil {
				return err
			}
			if d != "" {
				out = append(out, d)
			}
		}
		p.Result(map[string]any{"paths": out})
		m.kickHasher()
		return nil
	}), nil
}

func parentOfRel(rel string) string {
	p, _ := Split(rel)
	return p
}

func restoreDest(rel, to string, toSet bool) string {
	if !toSet {
		return rel
	}
	if rel == "" {
		return ""
	}
	_, name := Split(rel)
	return Join(to, name)
}

// restoreOne copies snapshot entry src into root at parent/name.
func (m *Manager) restoreOne(ctx context.Context, snap, root *os.Root, ix *Index, src, parent, name string, c Conflict, om *opMounts, p *jobs.Progress) (string, error) {
	// A restore writes into Drive like any other verb: not into a folder a
	// guard keeps read-only (a copy of a peer's share), not through a link.
	if err := m.guardWrite(Join(parent, name)); err != nil {
		return "", err
	}
	if parent != "" {
		if err := mkdirAllNF(root, parent, 0o755); err != nil {
			return "", err
		}
	}
	dest, err := m.resolveDest(root, ix, parent, name, c, om)
	if err != nil {
		return "", err
	}
	if dest == "" {
		return "", nil
	}
	p.Current(src)
	info, err := lstatNF(snap, src)
	if err != nil {
		return "", mapOSError(err)
	}
	err = walkTree(snap, src, info, func(rel string, fi fs.FileInfo) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		target := dest + strings.TrimPrefix(rel, src)
		if fi.IsDir() {
			if err := nf(root).Mkdir(target, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
				return mapOSError(err)
			}
			return nil
		}
		if !fi.Mode().IsRegular() {
			return nil
		}
		if err := checkNoLinks(root, target); err != nil {
			return err
		}
		return copyBetweenRoots(snap, rel, root, target, fi, p)
	})
	if err != nil {
		nf(root).RemoveAll(dest)
		return "", err
	}
	m.chownTree(root, dest)
	if info.IsDir() {
		m.walkDir(ctx, root, ix, dest, time.Now().UnixNano())
	}
	m.refreshDir(root, ix, parent, false)
	return dest, nil
}

func copyBetweenRoots(src *os.Root, srcRel string, dst *os.Root, dstRel string, info fs.FileInfo, p *jobs.Progress) error {
	in, _, err := openFileNF(src, srcRel)
	if err != nil {
		return mapOSError(err)
	}
	defer in.Close()
	if _, err := atomicWrite(nf(dst), dstRel, in, writeOpts{perm: 0o644, mtime: info.ModTime(), p: p}); err != nil {
		return mapOSError(err)
	}
	p.Add(0, 1)
	return nil
}

// ---- verification ----

// VerifySnapshots sample-rehashes the newest snapshot once a week: a
// random one percent of its files (at least five, at most two hundred)
// against the manifest. A mismatch is storage corruption on the target
// and is said out loud.
func (m *Manager) VerifySnapshots(ctx context.Context, now time.Time) {
	release, err := m.holdBackups()
	if err != nil {
		return // moving; the next pass verifies at the new place
	}
	defer release()
	rows, err := m.Store.ListFileSnapshots()
	if err != nil || len(rows) == 0 {
		return
	}
	r := rows[0]
	if r.VerifiedAt != "" {
		if t, err := time.Parse(time.RFC3339, r.VerifiedAt); err == nil && now.Sub(t) < verifyEvery {
			return
		}
	}
	if _, err := m.snapshotsDir(); err != nil {
		return // target away; not corruption
	}
	if r.Mode == ModeStore {
		m.verifyStoreSnapshot(ctx, &r, now)
		return
	}
	rng := rand.New(rand.NewSource(now.UnixNano()))
	sample, _, err := sampleManifest(r.Path, rng, func(total int) int {
		return min(max(total/100, 5), verifySampleMax, total)
	}, verifySampleMax)
	if err != nil {
		m.Store.CreateNotice(NoticeFilesBackupCorrupt, "", "Drive snapshot is unreadable",
			fmt.Sprintf("The newest files snapshot at %s has no readable manifest: %v", r.Path, err))
		return
	}
	n := len(sample)
	var bad []string
	for _, f := range sample {
		if ctx.Err() != nil {
			return
		}
		got, err := fsx.FileSHA256(filepath.Join(r.Path, filepath.FromSlash(f.Path)))
		if err != nil || got != f.SHA256 {
			bad = append(bad, f.Path)
		}
	}
	if len(bad) > 0 {
		m.Store.CreateNotice(NoticeFilesBackupCorrupt, "", "Drive snapshot failed verification",
			fmt.Sprintf("%d of %d sampled files in the snapshot at %s no longer match their recorded digest (for example %s). The backup target may be failing; the next snapshot writes fresh copies of changed files, but consider checking the disk or share.", len(bad), n, r.Path, DisplayName(bad[0])))
		if m.Notify != nil {
			m.Notify("Drive snapshot failed verification", fmt.Sprintf("%d sampled files do not match at %s", len(bad), r.Path), false)
		}
		return
	}
	m.Store.DismissNoticeByKind(NoticeFilesBackupCorrupt, "")
	m.Store.SetFileSnapshotVerified(r.ID)
}

// VerifyLoop runs the sample check a few minutes after boot and every six
// hours after, like the app backups' verifier.
func (m *Manager) VerifyLoop(ctx context.Context) {
	loop.Every(ctx, 5*time.Minute, 6*time.Hour, func(ctx context.Context) {
		m.VerifySnapshots(ctx, time.Now().UTC())
	})
}

// noteTooDeep raises (or, when nothing was left out, clears) the Inbox
// issue for folders a snapshot could not back up for being nested past
// MaxDepth. A successful run that quietly skipped part of Drive would be a
// backup the operator trusts and cannot restore from.
func (m *Manager) noteTooDeep(paths []string) {
	if len(paths) == 0 {
		m.Store.DismissNoticeByKind(NoticeFilesTooDeep, "")
		return
	}
	shown := make([]string, 0, 5)
	for _, p := range paths[:min(len(paths), 5)] {
		shown = append(shown, "Files/"+shortPath(p))
	}
	more := ""
	if len(paths) > len(shown) {
		more = fmt.Sprintf(" and %d more", len(paths)-len(shown))
	}
	m.Store.CreateNotice(NoticeFilesTooDeep, "", "Drive backup left out folders nested too deeply",
		fmt.Sprintf("The last Drive snapshot backed up everything else, but these folders are nested more than %d levels deep "+
			"and Drive goes no further, so nothing in them is backed up: %s%s. Usually an app made them; move what matters "+
			"higher up, or delete them.", MaxDepth, strings.Join(shown, ", "), more))
}
