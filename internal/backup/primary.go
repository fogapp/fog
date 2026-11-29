package backup

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"gitea.lan/matthew/fog/internal/chunkstore"
	"gitea.lan/matthew/fog/internal/fsx"
	"gitea.lan/matthew/fog/internal/notify"
	"gitea.lan/matthew/fog/internal/store"
)

// The store is the backup of record. A backup's snapshot directory (the
// "classic" copy) is removed once the store holds the same bytes and they
// have read back whole — except, for an app that has not yet proven its
// store copies restore, the newest one, kept as an anchor until the app's
// weekly test restores have passed from the store GraduationPasses times.
// Everything that reads a backup goes through BackupFiles or
// OpenBackupFile, which use the directory while it exists and rebuild from
// the store when it does not.

const (
	// GraduationPasses is how many test restores read from the store an app
	// passes before fog stops keeping a classic copy of its newest backup.
	GraduationPasses = 4
	// settingPassesPrefix + app counts those passes.
	settingPassesPrefix = "backup_store_passes:"

	// SettingBackupHistory is how far back backups go: "" (a year) |
	// "month" | "quarter" | "year" | "two-years".
	SettingBackupHistory = "backup_history"
	// SettingStoreEncrypt asks for the store to be encrypted: "" | "on" |
	// "off". A change takes effect at the next nightly upkeep, which
	// rewrites the store.
	SettingStoreEncrypt = "backup_store_encrypt"
	// settingStoreKey holds an encrypted store's key, vault-sealed (and so
	// carried by the recovery kit with the rest of fog's database).
	settingStoreKey     = "backup_store_key"
	settingStoreKeyNext = "backup_store_key_next"
	// settingKitDue says the store's key changed since the last recovery
	// kit, so a kit is written tonight rather than when the daily one is
	// due: a key only in fog's database is lost with fog's disk.
	settingKitDue = "backup_store_kit_due"

	// spaceHigh is the share of the backup disk past which fog thins the
	// oldest history; spaceTarget is where it stops.
	spaceHigh   = 0.90
	spaceTarget = 0.85
	// keepNewest backups of each app are never thinned for space.
	keepNewest = 3
)

// ValidHistory is the check for SettingBackupHistory.
func ValidHistory(v string) bool {
	switch v {
	case "", "month", "quarter", "year", "two-years":
		return true
	}
	return false
}

// HistoryPolicy counts how many distinct days, weeks and months keep a
// backup: the newest backup of each of the newest Daily days, Weekly weeks
// and Monthly months that have one.
type HistoryPolicy struct{ Daily, Weekly, Monthly int }

// PolicyFor reads a SettingBackupHistory value.
func PolicyFor(v string) HistoryPolicy {
	switch v {
	case "month":
		return HistoryPolicy{14, 4, 1}
	case "quarter":
		return HistoryPolicy{14, 8, 3}
	case "two-years":
		return HistoryPolicy{14, 8, 24}
	}
	return HistoryPolicy{14, 8, 12}
}

// offsiteBackedPolicy is the most history the local store keeps of an app
// whose backups the bucket provably holds: a week of nights, a month of
// weeks and a quarter of months is what a restore reaches for, and the
// rest only takes disk the apps need.
var offsiteBackedPolicy = HistoryPolicy{7, 4, 3}

// localKeep picks the backups (newest first) the local store keeps of one
// app. Without a healthy offsite copy (OffsiteCover) that is the setting's
// whole history: the local store is then the only history there is.
//
// With one, a tier shrinks toward offsiteBackedPolicy only where the
// bucket's own retention reaches at least as far: its newest Recent cover
// the nights (and, at one a night, the weeks) the setting keeps, its
// Monthly the months. And even then a backup the full history keeps goes
// only when the bucket stores that very backup and keeps it — so trimming
// never drops one still waiting in the upload queue, nor one the bucket's
// retention would not keep as long as the local store would have.
func (m *Manager) localKeep(app string, list []store.Backup, p HistoryPolicy) map[int64]bool {
	full := keepByHistory(list, p)
	if m.OffsiteCover == nil || app == "" {
		return full
	}
	cover, ok := m.OffsiteCover(app, list)
	if !ok {
		return full
	}
	short := p
	if cover.Recent >= p.Daily {
		short.Daily = min(p.Daily, offsiteBackedPolicy.Daily)
	}
	if cover.Recent >= 7*p.Weekly {
		short.Weekly = min(p.Weekly, offsiteBackedPolicy.Weekly)
	}
	if cover.Monthly >= p.Monthly {
		short.Monthly = min(p.Monthly, offsiteBackedPolicy.Monthly)
	}
	trimmed := keepByHistory(list, short)
	keep := map[int64]bool{}
	for id := range full {
		if trimmed[id] || !cover.Held[id] {
			keep[id] = true
		}
	}
	return keep
}

// keepByHistory picks the backups (newest first) a policy keeps; the newest
// keepNewest are always among them.
func keepByHistory(list []store.Backup, p HistoryPolicy) map[int64]bool {
	keep := map[int64]bool{}
	days, weeks, months := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for i, b := range list {
		if i < keepNewest {
			keep[b.ID] = true
		}
		t, err := time.Parse(time.RFC3339, b.CreatedAt)
		if err != nil {
			keep[b.ID] = true // an unreadable date is not a reason to delete
			continue
		}
		t = t.UTC()
		y, w := t.ISOWeek()
		for _, tier := range []struct {
			seen map[string]bool
			key  string
			n    int
		}{
			{days, t.Format("2006-01-02"), p.Daily},
			{weeks, fmt.Sprintf("%d-W%02d", y, w), p.Weekly},
			{months, t.Format("2006-01"), p.Monthly},
		} {
			if !tier.seen[tier.key] && len(tier.seen) < tier.n {
				tier.seen[tier.key] = true
				keep[b.ID] = true
			}
		}
	}
	return keep
}

// hasClassic reports whether a backup's snapshot directory is still there.
func hasClassic(b *store.Backup) bool {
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

// HasFiles reports whether a backup can be read at all: its directory, or
// its store snapshot.
func HasFiles(b *store.Backup) bool { return hasClassic(b) || b.StoreSnapshot != "" }

// BackupFiles is a directory holding the backup's snapshot files — the
// snapshot directory itself while it exists, otherwise the store snapshot
// rebuilt into a scratch directory beside the store, every file verified as
// it is written. release removes the scratch copy.
func (m *Manager) BackupFiles(ctx context.Context, b *store.Backup) (dir string, release func(), err error) {
	if b, err = m.settled(ctx, b); err != nil {
		return "", nil, err
	}
	if hasClassic(b) {
		return b.Path, func() {}, nil
	}
	return m.materialize(ctx, b)
}

func (m *Manager) materialize(ctx context.Context, b *store.Backup) (string, func(), error) {
	if b.StoreSnapshot == "" {
		return "", nil, fmt.Errorf("backup %d's files are missing from %s", b.ID, b.Path)
	}
	cs, err := m.ChunkStore()
	if err != nil {
		return "", nil, err
	}
	snap, err := cs.Snapshot(b.StoreSnapshot)
	if err != nil {
		return "", nil, fmt.Errorf("backup %d: %w", b.ID, err)
	}
	dir, err := cs.TempDir("backup-*")
	if err != nil {
		return "", nil, err
	}
	release := func() { os.RemoveAll(dir) }
	if err := cs.Materialize(ctx, snap, dir, nil); err != nil {
		release()
		return "", nil, fmt.Errorf("reading backup %d back from the store: %w", b.ID, err)
	}
	return dir, release, nil
}

// BackupFile is one file of a backup.
type BackupFile struct {
	Name string
	Size int64
	Mode fs.FileMode
}

// ListBackupFiles names a backup's files.
func (m *Manager) ListBackupFiles(b *store.Backup) ([]BackupFile, error) {
	b, err := m.settled(context.Background(), b)
	if err != nil {
		return nil, err
	}
	if hasClassic(b) {
		ents, err := os.ReadDir(b.Path)
		if err != nil {
			return nil, err
		}
		var out []BackupFile
		for _, e := range ents {
			if info, err := e.Info(); err == nil && e.Type().IsRegular() {
				out = append(out, BackupFile{Name: e.Name(), Size: info.Size(), Mode: info.Mode().Perm()})
			}
		}
		return out, nil
	}
	cs, snap, err := m.storeSnapshotOf(b)
	if err != nil {
		return nil, err
	}
	var out []BackupFile
	err = cs.Walk(snap, func(e chunkstore.Entry) error {
		if e.Type == chunkstore.TypeFile {
			out = append(out, BackupFile{Name: e.Path, Size: e.Size, Mode: fs.FileMode(e.Mode).Perm()})
		}
		return nil
	})
	return out, err
}

// OpenBackupFile streams one file of a backup, from its directory or from
// the store (verified as it is read; a mismatch is the stream's error).
func (m *Manager) OpenBackupFile(b *store.Backup, name string) (io.ReadCloser, int64, error) {
	b, err := m.settled(context.Background(), b)
	if err != nil {
		return nil, 0, err
	}
	if hasClassic(b) {
		f, err := os.Open(filepath.Join(b.Path, filepath.Base(name)))
		if err != nil {
			return nil, 0, err
		}
		info, err := f.Stat()
		if err != nil {
			f.Close()
			return nil, 0, err
		}
		return f, info.Size(), nil
	}
	cs, snap, err := m.storeSnapshotOf(b)
	if err != nil {
		return nil, 0, err
	}
	e, err := cs.Find(snap, name)
	if err != nil {
		return nil, 0, err
	}
	r, err := cs.Open(e)
	return r, e.Size, err
}

func (m *Manager) storeSnapshotOf(b *store.Backup) (*chunkstore.Store, *chunkstore.Snapshot, error) {
	if b.StoreSnapshot == "" {
		return nil, nil, fmt.Errorf("backup %d's files are missing from %s", b.ID, b.Path)
	}
	cs, err := m.ChunkStore()
	if err != nil {
		return nil, nil, err
	}
	snap, err := cs.Snapshot(b.StoreSnapshot)
	if err != nil {
		return nil, nil, fmt.Errorf("backup %d: %w", b.ID, err)
	}
	return cs, snap, nil
}

// ---- retiring the classic copies ----

func (m *Manager) passes(app string) int {
	v, _ := m.Store.GetSetting(settingPassesPrefix + app)
	n, _ := strconv.Atoi(v)
	return n
}

// notePass records a test restore that read its artifact from the store.
func (m *Manager) notePass(app string) {
	m.Store.SetSetting(settingPassesPrefix+app, strconv.Itoa(m.passes(app)+1))
}

// graduated says the store has proven itself for an app: GraduationPasses
// passes, counted as they happen (retention may since have removed the
// backups they were made on). A delegated app passes when a test restore
// reads its artifact from the store; a volume app, which has no test
// restore, when a backup reads back from the store whole.
func (m *Manager) graduated(app *store.App) bool {
	return m.passes(app.Name) >= GraduationPasses
}

// retireClassic removes the snapshot directories of an app's backups that
// the store holds, read back and matched — keeping the newest one while the
// app has not graduated.
func (m *Manager) retireClassic(appName string) {
	app, err := m.Store.AppByName(appName)
	if err != nil {
		return
	}
	list, err := m.Store.ListBackups(app.ID, 1000)
	if err != nil {
		return
	}
	anchor := !m.graduated(app)
	for i := range list {
		b := &list[i]
		if b.StoreVerifiedAt == "" || b.StoreError != "" || !hasClassic(b) {
			continue
		}
		if anchor {
			anchor = false // the newest verified one stays
			continue
		}
		if _, unavailable := m.shareUnder(b.Path); unavailable {
			continue
		}
		if err := os.RemoveAll(b.Path); err != nil {
			m.Log.Warn("backup store: removing a retired snapshot directory", "path", b.Path, "err", err)
		}
	}
}

// importClassic writes into the store the backups taken before it existed
// (or that it could not take at the time), then retires their directories —
// so history survives the move to the store and the disk gets its space
// back. Bounded by budget; what is left carries on the next night.
func (m *Manager) importClassic(ctx context.Context, budget time.Duration) {
	refs, err := m.Store.ListAllBackupRefs()
	if err != nil {
		return
	}
	deadline := time.Now().Add(budget)
	touched := map[int64]string{}
	for _, ref := range refs {
		if ctx.Err() != nil || time.Now().After(deadline) {
			break
		}
		b, err := m.Store.BackupByID(ref.ID)
		if err != nil || (b.StoreSnapshot != "" && b.StoreError == "") || !hasClassic(b) {
			continue
		}
		app, err := m.Store.AppByID(b.AppID)
		if err != nil {
			continue
		}
		m.storeBackup(ctx, app.Name, b.ID)
		touched[app.ID] = app.Name
	}
	for _, name := range touched {
		m.retireClassic(name)
	}
}

// ---- space ----

func diskUse(dir string) (used, total uint64, ok bool) {
	total, free, err := fsx.DiskSpace(dir)
	if err != nil || total == 0 {
		return 0, 0, false
	}
	return total - min(free, total), total, true
}

// diskUseSeam lets tests fill the disk.
var diskUseSeam = diskUse

// MinFreeBytes and MinFreeFrac: a backup — an app's or Drive's — stops
// before it leaves the backup disk with less than the larger of these
// free, so one that has outgrown its disk fails one run instead of filling
// the disk the apps, their backups and the offsite spool all share.
const (
	MinFreeBytes = 2 << 30
	MinFreeFrac  = 0.05
)

// FreeFloor is the free space a backup leaves untouched on a disk of total
// bytes.
func FreeFloor(total int64) int64 {
	return max(int64(MinFreeBytes), int64(float64(total)*MinFreeFrac))
}

// ErrBackupDiskFull is a backup refused before it started writing, for
// want of room on the backup disk.
var ErrBackupDiskFull = errors.New("the backup disk is nearly full")

// defaultBackupNeed is what an app's first backup is assumed to take: with
// nothing to go by, enough that a disk on its last gigabyte is not filled.
const defaultBackupNeed = 1 << 30

// packScratch is what the store holds in tmp/ while it writes: a pack's
// spool and the pack being written from it.
const packScratch = 2 * chunkstore.DefaultPackSize

// storeAdds estimates what writing a backup of size bytes into the store
// adds to it: as much as the app's last store copy added (New), never more
// than the backup itself; the whole backup when there is no copy to go by.
// skip is a backup id not to go by (the one about to be written).
func (m *Manager) storeAdds(appID, skip, size int64) int64 {
	list, err := m.Store.ListBackups(appID, 5)
	if err != nil {
		return size
	}
	for _, b := range list {
		if b.ID == skip || b.StoreSnapshot == "" || b.StoreError != "" {
			continue
		}
		cs, err := m.ChunkStore()
		if err != nil {
			return size
		}
		snap, err := cs.Snapshot(b.StoreSnapshot)
		if err != nil {
			continue
		}
		return min(snap.New, size)
	}
	return size
}

// backupNeed estimates the room an app's next backup takes on the backup
// disk: its snapshot directory, as big as the last one was, and what the
// store copy of that adds. The directory is retired once the store holds
// it, but both are on the disk at once.
func (m *Manager) backupNeed(appName string) int64 {
	app, err := m.Store.AppByName(appName)
	if err != nil {
		return defaultBackupNeed + packScratch
	}
	list, err := m.Store.ListBackups(app.ID, 1)
	if err != nil || len(list) == 0 || list[0].SizeBytes <= 0 {
		return defaultBackupNeed + packScratch
	}
	size := list[0].SizeBytes
	return size + m.storeAdds(app.ID, 0, size) + packScratch
}

// ensureRoom makes sure the backup disk can take need more bytes and still
// keep its free floor. Short of that, it clears what the store has let go
// and thins the oldest history (makeRoom) before anything is written; if
// that is still not enough the write is refused, with what it needed —
// filling the disk would fail it anyway, part way, and take every other
// writer on that disk down with it. what names the write for the message.
func (m *Manager) ensureRoom(ctx context.Context, what string, need int64) error {
	root := m.baseDir()
	fits := func() (avail, floor int64, ok bool) {
		used, total, known := diskUseSeam(root)
		if !known {
			return 0, 0, true // can't tell; the write itself will say
		}
		avail, floor = int64(total)-int64(used), FreeFloor(int64(total))
		return avail, floor, avail-need >= floor
	}
	if _, _, ok := fits(); ok {
		return nil
	}
	if cs, err := m.ChunkStore(); err == nil {
		m.makeRoom(ctx, cs, need)
	}
	avail, floor, ok := fits()
	if ok {
		return nil
	}
	return fmt.Errorf("%w: %s free on %s, and %s needs about %s while %s must stay free, even after clearing what the backup store could spare. Not writing it rather than fill the disk — free some space there or give backups a bigger disk in Settings → Storage → Drive",
		ErrBackupDiskFull, fsx.HumanBytes(avail), root, what, fsx.HumanBytes(need), fsx.HumanBytes(floor))
}

// guardSpace makes room when the backup disk is nearly full, so tonight's
// backups still land. First it collects what is already unreferenced —
// backups someone deleted, history retention let go — straight away rather
// than after the grace period. If that is not enough it thins the oldest
// history: the oldest backups first, across every app, never an app's
// newest keepNewest nor its newest verified one, collecting after each
// round. It says what it did in plain words.
func (m *Manager) guardSpace(ctx context.Context, cs *chunkstore.Store) {
	m.makeRoom(ctx, cs, 0)
}

// makeRoom is guardSpace for a write of need bytes about to land (0 for
// none): besides a nearly full disk, it acts when the disk is short of
// need above its free floor (FreeFloor), and it stops thinning as soon as
// the write fits and the disk is back under the line — not at the lower
// target a nearly full disk is brought down to, since a backup that is
// merely short of room needs only its own room.
func (m *Manager) makeRoom(ctx context.Context, cs *chunkstore.Store, need int64) {
	root := m.baseDir()
	used, total, ok := diskUseSeam(root)
	if !ok {
		return
	}
	short := func(used, total uint64) bool {
		return need > 0 && int64(total)-int64(used)-need < FreeFloor(int64(total))
	}
	high := float64(used) >= spaceHigh*float64(total)
	if !high && !short(used, total) {
		m.roomLatch().Clear()
		return
	}
	stopAt := spaceHigh
	if high {
		stopAt = spaceTarget
	}
	enough := func() bool {
		used, total, ok := diskUseSeam(root)
		return !ok || (float64(used) < stopAt*float64(total) && !short(used, total))
	}
	// Collecting and thinning only help when the store is what fills the
	// disk: a backup folder sharing a disk with Drive or media must not give
	// up its backups for space it never held. (What is deleted but not yet
	// collected still counts as the store's.)
	// A write about to land still has what is already let go collected for
	// it: that gives up no history, whatever else fills the disk.
	little := func() bool {
		st, err := cs.Stats()
		return err == nil && float64(st.Bytes) < 0.1*float64(used)
	}
	const littleMsg = "The disk the backups are on is nearly full, but the backups take little of it, so fog is keeping them all. New backups may fail until there is more room — Settings → Storage → Drive."
	if need == 0 && little() {
		m.notifyNoRoom(littleMsg)
		return
	}
	// A collection that cannot run frees nothing, so nothing is thinned
	// for it.
	collect := func() bool { return m.collectNow(ctx, cs) }
	if !collect() {
		m.notifyNoRoom("Fog could not clear space in the backup store, so it is keeping every backup. New backups may fail until there is more room — Settings → Storage → Drive.")
		return
	}
	if enough() {
		return
	}
	if little() {
		m.notifyNoRoom(littleMsg)
		return
	}
	candidates := m.thinnable()
	thinned := 0
	drive := m.ThinDrive != nil
	// Rounds go on while anything is left to thin: a round of small apps'
	// backups frees next to nothing (their chunks are shared), and the
	// backup that holds the space may be the next one in line.
	for round := 0; round < 40 && (len(candidates) > 0 || drive); round++ {
		if ctx.Err() != nil {
			break
		}
		// Drive's history gives up its oldest night alongside the apps'.
		if drive {
			if drive = m.ThinDrive(); drive {
				thinned++
			}
		}
		n := min(5, len(candidates))
		for _, b := range candidates[:n] {
			if _, unavailable := m.shareUnder(b.Path); unavailable {
				continue
			}
			os.RemoveAll(b.Path)
			m.dropFromStore(&b)
			m.Store.DeleteBackup(b.ID)
			thinned++
		}
		candidates = candidates[n:]
		if !collect() {
			break
		}
		if enough() {
			break
		}
	}
	if thinned > 0 {
		msg := fmt.Sprintf("Fog removed the %d oldest backups to make room for new ones. Your recent history is untouched; to keep more, give backups a bigger disk in Settings → Storage → Drive.", thinned)
		m.Store.CreateNotice(NoticeThinned, "", "Old backups were removed to make room", msg)
		m.Notify("Backup disk was nearly full", msg, false)
		m.Store.Audit("system", "backup.thin", "", fmt.Sprintf(`{"removed":%d}`, thinned))
	} else {
		m.notifyNoRoom("There is no older history left to remove. New backups may fail until the backup disk has more room — Settings → Storage → Drive.")
	}
}

// collectNow frees what nothing references any more, without the grace
// period: two collections, the first finds the packs and the second
// removes them. Writers are kept out while each runs. It reports whether
// both ran.
func (m *Manager) collectNow(ctx context.Context, cs *chunkstore.Store) bool {
	for range 2 {
		rep, err := cs.GC(ctx, chunkstore.GCOptions{Urgent: true})
		if err != nil {
			m.Log.Warn("backup store: collecting to free space", "err", err)
			return false
		}
		if rep.Deleted > 0 || rep.Repacked > 0 {
			m.Log.Info("backup store: collected to free space", "deleted", rep.Deleted, "freed", rep.FreedBytes, "repacked", rep.Repacked)
		}
	}
	return true
}

// roomLatch is the Inbox notice notifyNoRoom keeps up while the disk is
// short: the push is once a day and may not arrive at all.
func (m *Manager) roomLatch() *notify.Latch {
	m.roomOnce.Do(func() { m.room = &notify.Latch{Store: m.Store, Kind: NoticeDiskFull} })
	return m.room
}

// notifyNoRoom says the backup disk is nearly full and fog can do no more
// about it — once a day: guardSpace looks again every hour.
func (m *Manager) notifyNoRoom(msg string) {
	m.roomLatch().Raise("The backup disk is nearly full", msg)
	if m.spaceAlerts.Allow("backup-disk", 24*time.Hour, time.Now()) {
		m.Notify("Backup disk is nearly full", msg, false)
	}
}

// thinnable lists the backups space may claim, oldest first.
func (m *Manager) thinnable() []store.Backup {
	apps, err := m.Store.ListApps()
	if err != nil {
		return nil
	}
	var out []store.Backup
	for _, a := range apps {
		list, err := m.Store.ListBackups(a.ID, 1000)
		if err != nil {
			continue
		}
		verifiedSeen := false
		for i, b := range list {
			protected := i < keepNewest
			if !verifiedSeen && b.VerifiedAt != "" {
				verifiedSeen, protected = true, true
			}
			if !protected {
				out = append(out, b)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out
}

// ---- encryption ----

func (m *Manager) readKey(setting string) []byte {
	raw, _ := m.Store.GetSetting(setting)
	ct, ok := strings.CutPrefix(raw, sealedPassPrefix)
	if !ok || m.Vault == nil {
		return nil
	}
	h, err := m.Vault.Decrypt(ct)
	if err != nil {
		return nil
	}
	k, err := hex.DecodeString(h)
	if err != nil || len(k) != 32 {
		return nil
	}
	return k
}

func (m *Manager) writeKey(setting string, key []byte) error {
	if key == nil {
		return m.Store.SetSetting(setting, "")
	}
	if m.Vault == nil {
		return errors.New("no vault to seal the backup store key with")
	}
	ct, err := m.Vault.Encrypt(hex.EncodeToString(key))
	if err != nil {
		return err
	}
	return m.Store.SetSetting(setting, sealedPassPrefix+ct)
}

// storeKey is the key an encrypted store opens with; nil for a plain one.
// A new store is created encrypted when the setting asks for it.
func (m *Manager) storeKey(dir string) ([]byte, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "store.json"))
	if errors.Is(err, fs.ErrNotExist) {
		if v, _ := m.Store.GetSetting(SettingStoreEncrypt); v == "on" {
			if k := m.readKey(settingStoreKey); k != nil {
				return k, nil
			}
			k := make([]byte, 32)
			rand.Read(k)
			if err := m.writeKey(settingStoreKey, k); err != nil {
				return nil, err
			}
			m.Store.SetSetting(settingKitDue, "1")
			return k, nil
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c struct {
		Encrypted bool `json:"encrypted"`
	}
	json.Unmarshal(raw, &c)
	if !c.Encrypted {
		return nil, nil
	}
	if k := m.readKey(settingStoreKey); k != nil {
		return k, nil
	}
	// A conversion that swapped the store in but crashed before promoting
	// its key.
	if k := m.readKey(settingStoreKeyNext); k != nil {
		return k, nil
	}
	return nil, chunkstore.ErrLocked
}

// StoreKeyBytes is an encrypted store's key, nil for a plain store or when
// it cannot be read — for copying, sealed, to the offsite locker.
func (m *Manager) StoreKeyBytes() []byte { return m.readKey(settingStoreKey) }

func (m *Manager) kitIsDue() bool {
	v, _ := m.Store.GetSetting(settingKitDue)
	return v == "1"
}

// wantEncrypted is the setting, as a decision.
func (m *Manager) wantEncrypted() bool {
	v, _ := m.Store.GetSetting(SettingStoreEncrypt)
	return v == "on"
}

const (
	nextStoreDir  = StoreDirName + ".next"
	oldStoreDir   = StoreDirName + ".old"
	convertedMark = "CONVERTED"
	// movedFile, in a rewritten store, maps every old snapshot id to its
	// new one until each row has been pointed at the new id.
	movedFile = "MOVED.json"
)

// recoverConversion finishes or undoes a conversion a crash interrupted:
// a complete new store (marked) is put in place, an incomplete one dropped,
// and rows still naming the old store's snapshots are pointed at the new
// ones. Called with the store handle's lock held.
func (m *Manager) recoverConversion() {
	root := m.baseDir()
	cur, next, old := filepath.Join(root, StoreDirName), filepath.Join(root, nextStoreDir), filepath.Join(root, oldStoreDir)
	_, curErr := os.Stat(cur)
	_, markErr := os.Stat(filepath.Join(next, convertedMark))
	switch {
	case errors.Is(curErr, fs.ErrNotExist) && markErr == nil:
		os.Rename(next, cur)
		os.Rename(m.indexPath()+".next", m.indexPath())
	case errors.Is(curErr, fs.ErrNotExist):
		if _, err := os.Stat(old); err == nil {
			os.Rename(old, cur)
		}
	}
	if _, err := os.Stat(cur); err != nil {
		return
	}
	if markErr != nil {
		os.RemoveAll(next)
	}
	// The old store goes only once every row points into the new one.
	if m.repointMoved(cur) {
		os.Remove(filepath.Join(cur, convertedMark))
		os.RemoveAll(old)
	}
}

// repointMoved applies a rewritten store's id map to the rows, promotes
// its key, and removes the map once every row has been moved. It reports
// whether nothing is left to do.
func (m *Manager) repointMoved(cur string) bool {
	raw, err := os.ReadFile(filepath.Join(cur, movedFile))
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	var moved map[string]string
	if err != nil || json.Unmarshal(raw, &moved) != nil {
		m.Log.Error("backup store: the id map of a rewrite is unreadable; keeping the old store", "err", err)
		return false
	}
	for from, to := range moved {
		if err := m.Store.RepointBackupStore(from, to); err != nil {
			m.Log.Error("backup store: pointing backups at the rewritten store", "err", err)
			return false
		}
	}
	if m.RepointSnapshot != nil {
		m.RepointSnapshot(moved)
	}
	if k := m.readKey(settingStoreKeyNext); k != nil {
		if err := m.writeKey(settingStoreKey, k); err != nil {
			return false
		}
		m.writeKey(settingStoreKeyNext, nil)
	} else if !m.wantEncrypted() {
		m.writeKey(settingStoreKey, nil)
	}
	m.Store.SetSetting(settingKitDue, "1")
	if err := os.Remove(filepath.Join(cur, movedFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	return true
}

func (m *Manager) indexPath() string { return filepath.Join(m.DataDir, "backup-store", "index.db") }

// convertStore rewrites the whole store encrypted or plain, as the setting
// now asks. Every snapshot is copied — read back verified from the old
// store, written into the new, then read back from the new in full — before
// the new store replaces the old. The id map goes into the new store before
// the swap, so a crash after it still points every row at its copy; the old
// store is removed only once they all have been. Runs with the backup
// directory held exclusively.
func (m *Manager) convertStore(ctx context.Context) error {
	old, err := m.ChunkStore()
	if err != nil {
		return err
	}
	encrypt := m.wantEncrypted()
	if old.Encrypted() == encrypt {
		return nil
	}
	unlock, err := m.LockDir(ctx)
	if err != nil {
		return err
	}
	defer unlock()

	root := m.baseDir()
	next := filepath.Join(root, nextStoreDir)
	os.RemoveAll(next)
	os.Remove(m.indexPath() + ".next")
	var key []byte
	if encrypt {
		key = make([]byte, 32)
		rand.Read(key)
		if err := m.writeKey(settingStoreKeyNext, key); err != nil {
			return err
		}
	}
	ns, err := chunkstore.Open(next, chunkstore.Options{IndexPath: m.indexPath() + ".next", Create: true, Key: key})
	if err != nil {
		return err
	}
	abandon := func(err error) error {
		ns.Close()
		os.RemoveAll(next)
		os.Remove(m.indexPath() + ".next")
		return err
	}
	// A document that will not read now might be a backup someone needs;
	// rewriting without it would lose it.
	var unreadable []string
	snaps, err := old.Snapshots(func(id string, _ error) { unreadable = append(unreadable, id) })
	if err != nil {
		return abandon(err)
	}
	if len(unreadable) > 0 {
		return abandon(fmt.Errorf("%d backups in the store could not be read; nothing was rewritten", len(unreadable)))
	}
	moved := map[string]string{}
	for _, s := range snaps {
		id, err := copySnapshot(ctx, old, ns, s)
		if err != nil {
			return abandon(fmt.Errorf("copying snapshot %s: %w", s.ID, err))
		}
		moved[s.ID] = id
	}
	mb, err := json.Marshal(moved)
	if err != nil {
		return abandon(err)
	}
	if err := fsx.WriteFileAtomic(filepath.Join(next, movedFile), mb, 0o600); err != nil {
		return abandon(err)
	}
	ns.Close()
	if err := fsx.WriteFileAtomic(filepath.Join(next, convertedMark), nil, 0o600); err != nil {
		os.RemoveAll(next)
		return err
	}
	syncDir(next)

	// The swap, with the store handle held so nothing opens either store
	// half-way through it.
	m.chunks.mu.Lock()
	if m.chunks.s != nil {
		m.chunks.s.Close()
		m.chunks.s = nil
	}
	cur := filepath.Join(root, StoreDirName)
	if err := os.Rename(cur, filepath.Join(root, oldStoreDir)); err != nil {
		m.chunks.mu.Unlock()
		os.RemoveAll(next)
		return err
	}
	if err := os.Rename(next, cur); err != nil {
		os.Rename(filepath.Join(root, oldStoreDir), cur)
		m.chunks.mu.Unlock()
		return err
	}
	syncDir(root)
	os.Rename(m.indexPath()+".next", m.indexPath())
	m.recoverConversion()
	m.chunks.mu.Unlock()
	m.Store.Audit("system", "backup.store.convert", "", fmt.Sprintf(`{"encrypted":%t,"snapshots":%d}`, encrypt, len(moved)))
	return nil
}

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
}

// copySnapshot writes snapshot s of src into dst, entry for entry, and
// reads the copy back from dst in full before trusting it.
func copySnapshot(ctx context.Context, src, dst *chunkstore.Store, s *chunkstore.Snapshot) (string, error) {
	w, err := dst.Begin(s.Series)
	if err != nil {
		return "", err
	}
	defer w.Abort()
	err = src.Walk(s, func(e chunkstore.Entry) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if e.Type != chunkstore.TypeFile {
			_, err := w.Add(e, nil)
			return err
		}
		r, err := src.Open(e)
		if err != nil {
			return err
		}
		got, err := w.Add(chunkstore.Entry{Path: e.Path, Type: e.Type, Mode: e.Mode, MTime: e.MTime}, r)
		if err != nil {
			return err
		}
		if got.SHA256 != e.SHA256 || got.Size != e.Size {
			return fmt.Errorf("%s copied as %s, not %s", e.Path, got.SHA256, e.SHA256)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	created, _ := time.Parse(time.RFC3339, s.CreatedAt)
	ns, err := w.Commit(s.Stamp, created, s.Meta)
	if err != nil {
		return "", err
	}
	if err := chunkstore.ReadBack(ctx, dst, ns); err != nil {
		return "", fmt.Errorf("the copy does not read back: %w", err)
	}
	return ns.ID, nil
}

// ---- what the settings page shows ----

// StoreSummary is the store at a glance, for people: how far back backups
// go and what they take up, nothing about how.
type StoreSummary struct {
	// UsedBytes is what the store occupies on the backup disk.
	UsedBytes int64 `json:"usedBytes"`
	// OldestAt is the oldest backup fog holds (RFC3339), "" with none.
	OldestAt string `json:"oldestAt,omitempty"`
	// Encrypted says whether the backups on the disk are encrypted;
	// EncryptPending that a change of the setting has yet to be applied.
	Encrypted      bool `json:"encrypted"`
	EncryptPending bool `json:"encryptPending"`
	// History is the SettingBackupHistory in force ("year" when unset).
	History string `json:"history" ts:"\"month\" | \"quarter\" | \"year\" | \"two-years\""`
}

// Summary reads the store at a glance. An unopenable store (a share that
// is away) answers with what the database knows.
func (m *Manager) Summary() StoreSummary {
	var s StoreSummary
	s.History, _ = m.Store.GetSetting(SettingBackupHistory)
	if s.History == "" {
		s.History = "year"
	}
	s.OldestAt, _ = m.Store.OldestBackupAt()
	if m.Moving() {
		return s
	}
	cs, err := m.ChunkStore()
	if err != nil {
		return s
	}
	if st, err := cs.Stats(); err == nil {
		s.UsedBytes = st.Bytes
	}
	s.Encrypted = cs.Encrypted()
	s.EncryptPending = s.Encrypted != m.wantEncrypted()
	return s
}

// KeepByHistory says which of a series of snapshots, given by creation
// time (RFC3339) newest first, the history policy in setting keeps — the
// rule app backups follow, for other series (Drive).
func KeepByHistory(createdAt []string, setting string) []bool {
	list := make([]store.Backup, len(createdAt))
	for i, at := range createdAt {
		list[i] = store.Backup{ID: int64(i + 1), CreatedAt: at}
	}
	keep := keepByHistory(list, PolicyFor(setting))
	out := make([]bool, len(createdAt))
	for i := range out {
		out[i] = keep[int64(i+1)]
	}
	return out
}
