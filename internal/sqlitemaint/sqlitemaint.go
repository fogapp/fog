// Package sqlitemaint keeps fog's SQLite files from only ever growing.
//
// Every database fog opens runs in WAL mode, and until this package none
// set auto_vacuum, journal_size_limit or ever checkpointed by hand: a
// deleted row's pages went on the freelist and stayed in the file, and a
// WAL that one big transaction had pushed to hundreds of megabytes stayed
// that size on disk for good. Retention could delete half a table and the
// file would not get a byte smaller.
//
// The fix has three parts. JournalSizeLimit goes in every DSN, so a WAL is
// cut back after each checkpoint resets it. Databases that churn are
// auto_vacuum=INCREMENTAL — new files from their first connection, old ones
// switched once by SwitchToIncremental — so their free pages can be handed
// back. Compact is the handing back: a bounded incremental_vacuum and a
// TRUNCATE checkpoint, run on a schedule.
package sqlitemaint

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"gitea.lan/matthew/fog/internal/fsx"
	"gitea.lan/matthew/fog/internal/sdnotify"
)

// JournalSizeLimit is the DSN fragment capping a WAL left on disk after a
// checkpoint at 64 MiB. A WAL still grows past it while readers pin old
// frames; the limit is what it shrinks back to once they let go.
const JournalSizeLimit = "_pragma=journal_size_limit(67108864)"

// AutoVacuum is the DSN fragment making a new database incremental. It has
// to come before journal_mode in the DSN and before the first table is
// created: SQLite fixes the mode when the file gets its first table, and
// on a file that already has tables the pragma only takes effect at the
// next VACUUM — which is how SwitchToIncremental converts an old file.
const AutoVacuum = "_pragma=auto_vacuum(INCREMENTAL)"

// incremental is PRAGMA auto_vacuum's answer for INCREMENTAL.
const incremental = 2

// maxSwitchBytes bounds the database SwitchToIncremental will VACUUM.
// VACUUM rewrites the whole file (about three times over, with the WAL and
// its checkpoint) while holding it, and the switch runs as the database
// opens, before fogd tells systemd it is up. On an SD card or a spinning
// disk a gigabyte is minutes of a fogd that has not come up, long enough
// for a self-update's health deadline to roll the release back. A file
// past this stays as it is, said in the log.
const maxSwitchBytes = 512 << 20

// extendEvery and extendBy keep systemd's start timeout (90s by default
// for fogd's Type=notify unit) from killing fogd mid-VACUUM: every
// extendEvery while it runs, the timeout is pushed out to extendBy from
// then.
const (
	extendEvery = 10 * time.Second
	extendBy    = 30 * time.Second
)

// switchMargin is the room kept free on top of what VACUUM itself needs.
const switchMargin = 64 << 20

// freeBytes is how many bytes an unprivileged writer has left on the
// filesystem holding path. A variable so tests can run out of disk.
var freeBytes = func(path string) (uint64, error) {
	_, avail, err := fsx.DiskSpace(path)
	return avail, err
}

// SwitchToIncremental converts the database at path to
// auto_vacuum=INCREMENTAL with a one-time VACUUM, if it is not already.
// The pragma itself is the record that it is done: a converted file
// answers 2, so every later open returns at once.
//
// VACUUM builds a copy of the database in the temp directory and then
// writes it back through the WAL, so it wants about the file's size free in
// each place. Without that room, or for a file past maxSwitchBytes, it
// logs why and leaves the file alone — a database that cannot shrink is
// better than a full disk — and tries again next start. A failed VACUUM is
// logged too, not returned: the database works as before either way.
//
// db must be the only connection writing, as at open; the VACUUM holds it
// for as long as the copy takes.
func SwitchToIncremental(db *sql.DB, path string, log *slog.Logger) {
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		log.Warn("sqlite incremental vacuum: no connection", "path", path, "err", err)
		return
	}
	defer conn.Close()
	var mode int
	if err := conn.QueryRowContext(ctx, `PRAGMA auto_vacuum`).Scan(&mode); err != nil {
		log.Warn("sqlite incremental vacuum: reading the mode", "path", path, "err", err)
		return
	}
	if mode == incremental {
		return
	}
	size := fileSize(path) + fileSize(path+"-wal")
	if size > maxSwitchBytes {
		log.Info("sqlite incremental vacuum: database too large to convert at startup; leaving it",
			"path", path, "bytes", size, "limit", maxSwitchBytes)
		return
	}
	for _, need := range []struct {
		dir   string
		bytes uint64
	}{
		// The WAL takes the rewritten file, beside the old one.
		{filepath.Dir(path), uint64(size) + switchMargin},
		// The copy VACUUM builds before writing it back, in the directory
		// SQLite picks for temp files — not necessarily os.TempDir's.
		{sqliteTempDir(), uint64(size) + switchMargin},
	} {
		free, err := freeBytes(need.dir)
		if err != nil {
			log.Warn("sqlite incremental vacuum: checking free space; leaving the database as it is",
				"path", path, "dir", need.dir, "err", err)
			return
		}
		if free < need.bytes {
			log.Warn("sqlite incremental vacuum: not enough free disk to convert; leaving the database as it is",
				"path", path, "dir", need.dir, "free", free, "need", need.bytes)
			return
		}
	}
	start := time.Now()
	if _, err := conn.ExecContext(ctx, `PRAGMA auto_vacuum = INCREMENTAL`); err != nil {
		log.Warn("sqlite incremental vacuum: setting the mode", "path", path, "err", err)
		return
	}
	stop := extendStartTimeout()
	_, err = conn.ExecContext(ctx, `VACUUM`)
	stop()
	if err != nil {
		log.Warn("sqlite incremental vacuum: VACUUM failed; leaving the database as it is", "path", path, "err", err)
		return
	}
	// The VACUUM went through the WAL, which now holds the whole file
	// again; checkpoint it away rather than leave a second copy on disk.
	conn.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	log.Info("sqlite database converted to incremental vacuum", "path", path,
		"bytesBefore", size, "bytesAfter", fileSize(path), "took", time.Since(start).Round(time.Millisecond))
}

// Compact hands up to pages free pages back to the filesystem, then
// checkpoints the WAL and truncates it to nothing. It returns how many
// pages went.
//
// The vacuum comes first: in WAL mode the database file only shrinks when
// a checkpoint copies the vacuum's commit into it, so the checkpoint after
// it is what makes the file smaller, and it also leaves the WAL empty
// rather than holding the vacuum's own frames. The page budget keeps one
// pass short — it holds the writer while it moves pages — and whatever is
// left over goes on the next pass. On a database that is not incremental
// the vacuum is a no-op and Compact only checkpoints. A checkpoint a
// long-running reader keeps from finishing is not an error; the next one
// catches up.
func Compact(ctx context.Context, db *sql.DB, pages int) (int64, error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	var before, after int64
	if err := conn.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&before); err != nil {
		return 0, err
	}
	if before > 0 {
		if _, err := conn.ExecContext(ctx, fmt.Sprintf(`PRAGMA incremental_vacuum(%d)`, pages)); err != nil {
			return 0, err
		}
	}
	if _, err := conn.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		return 0, err
	}
	if err := conn.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&after); err != nil {
		return 0, err
	}
	return max(before-after, 0), nil
}

func fileSize(path string) int64 {
	fi, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return fi.Size()
}

// extendStartTimeout tells a supervising systemd, until the returned stop
// is called, that fogd is still starting (EXTEND_TIMEOUT_USEC), so a long
// VACUUM isn't mistaken for a hung start. Without NOTIFY_SOCKET it does
// nothing.
func extendStartTimeout() (stop func()) {
	msg := fmt.Sprintf("EXTEND_TIMEOUT_USEC=%d", extendBy.Microseconds())
	sdnotify.Notify(msg)
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(extendEvery)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				sdnotify.Notify(msg)
			}
		}
	}()
	return func() { close(done) }
}

// sqliteTempDir is where SQLite on unix puts temp files such as VACUUM's
// copy: SQLITE_TMPDIR, then TMPDIR, then the first of /var/tmp, /usr/tmp
// and /tmp that is a writable directory, else the working directory.
func sqliteTempDir() string {
	for _, env := range []string{"SQLITE_TMPDIR", "TMPDIR"} {
		if d := os.Getenv(env); d != "" && writableDir(d) {
			return d
		}
	}
	for _, d := range []string{"/var/tmp", "/usr/tmp", "/tmp"} {
		if writableDir(d) {
			return d
		}
	}
	return "."
}

func writableDir(d string) bool {
	st, err := os.Stat(d)
	return err == nil && st.IsDir() && syscall.Access(d, 0x2|0x1) == nil
}
