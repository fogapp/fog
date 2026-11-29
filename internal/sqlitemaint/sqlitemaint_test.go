package sqlitemaint

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// open is the DSN shape fog's databases use, with or without AutoVacuum.
func open(t *testing.T, path string, autoVacuum bool) *sql.DB {
	t.Helper()
	q := []string{JournalSizeLimit, "_pragma=journal_mode(WAL)", "_pragma=busy_timeout(5000)"}
	if autoVacuum {
		q = append([]string{AutoVacuum}, q...)
	}
	db, err := sql.Open("sqlite", "file:"+path+"?"+strings.Join(q, "&"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	return db
}

func pragma(t *testing.T, db *sql.DB, name string) int64 {
	t.Helper()
	var v int64
	if err := db.QueryRow(`PRAGMA ` + name).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// fill writes enough rows to span many pages, then deletes them, leaving
// the pages on the freelist.
func fill(t *testing.T, db *sql.DB) {
	t.Helper()
	for _, q := range []string{
		`CREATE TABLE IF NOT EXISTS t (v TEXT)`,
		`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 500)
			INSERT INTO t (v) SELECT printf('%.2000c', 'x') FROM n`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`DELETE FROM t`); err != nil {
		t.Fatal(err)
	}
}

// A database whose first connection sets AutoVacuum is incremental from the
// start, with no VACUUM.
func TestNewDatabaseStartsIncremental(t *testing.T) {
	db := open(t, filepath.Join(t.TempDir(), "new.db"), true)
	if _, err := db.Exec(`CREATE TABLE t (v TEXT)`); err != nil {
		t.Fatal(err)
	}
	if m := pragma(t, db, "auto_vacuum"); m != incremental {
		t.Fatalf("auto_vacuum = %d, want %d", m, incremental)
	}
}

// An existing file with tables is converted once, and its free pages go
// back to the filesystem with it.
func TestSwitchConvertsAnOldDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db := open(t, path, false)
	fill(t, db)
	if m := pragma(t, db, "auto_vacuum"); m != 0 {
		t.Fatalf("setup: auto_vacuum = %d, want none", m)
	}
	if pragma(t, db, "freelist_count") == 0 {
		t.Fatal("setup: nothing on the freelist")
	}
	SwitchToIncremental(db, path, quiet)
	if m := pragma(t, db, "auto_vacuum"); m != incremental {
		t.Fatalf("auto_vacuum = %d after the switch, want %d", m, incremental)
	}
	if n := pragma(t, db, "freelist_count"); n != 0 {
		t.Errorf("freelist_count = %d after VACUUM", n)
	}
}

// Without the room VACUUM needs, the file is left as it is.
func TestSwitchSkipsWithoutFreeDisk(t *testing.T) {
	orig := freeBytes
	freeBytes = func(string) (uint64, error) { return 1 << 10, nil }
	t.Cleanup(func() { freeBytes = orig })

	path := filepath.Join(t.TempDir(), "old.db")
	db := open(t, path, false)
	fill(t, db)
	SwitchToIncremental(db, path, quiet)
	if m := pragma(t, db, "auto_vacuum"); m != 0 {
		t.Fatalf("auto_vacuum = %d; the switch ran without the disk for it", m)
	}
}

// Compact hands free pages back within its budget, and leaves the WAL
// empty.
func TestCompactFreesPagesAndTruncatesTheWAL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.db")
	db := open(t, path, true)
	fill(t, db)
	free := pragma(t, db, "freelist_count")
	if free < 20 {
		t.Fatalf("setup: only %d free pages", free)
	}
	n, err := Compact(context.Background(), db, 10)
	if err != nil {
		t.Fatal(err)
	}
	if n != 10 {
		t.Errorf("first pass freed %d pages, want the budget of 10", n)
	}
	if n, err = Compact(context.Background(), db, 1<<20); err != nil || n != free-10 {
		t.Errorf("second pass freed %d, %v; want the remaining %d", n, err, free-10)
	}
	if s := fileSize(path + "-wal"); s != 0 {
		t.Errorf("WAL is %d bytes after a TRUNCATE checkpoint", s)
	}
}

// The free-space check looks where SQLite will write VACUUM's copy: its
// own environment variables first, not Go's idea of the temp directory.
func TestSQLiteTempDir(t *testing.T) {
	sq, tmp := t.TempDir(), t.TempDir()
	t.Setenv("SQLITE_TMPDIR", sq)
	t.Setenv("TMPDIR", tmp)
	if got := sqliteTempDir(); got != sq {
		t.Fatalf("with SQLITE_TMPDIR set: %q, want %q", got, sq)
	}
	t.Setenv("SQLITE_TMPDIR", "")
	if got := sqliteTempDir(); got != tmp {
		t.Fatalf("with TMPDIR set: %q, want %q", got, tmp)
	}
	t.Setenv("TMPDIR", "")
	if got := sqliteTempDir(); got != "/var/tmp" && got != "/usr/tmp" && got != "/tmp" && got != "." {
		t.Fatalf("with neither set: %q", got)
	}
}
