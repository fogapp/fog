package files

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// The index is incremental whether it is new or left by an older fogd,
// so its opens can hand back what walks freed.
func TestIndexIsIncremental(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "old.db")
	db, err := sql.Open("sqlite", "file:"+old+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE leftover (v TEXT)`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	for _, path := range []string{filepath.Join(dir, "new.db"), old} {
		ix, err := OpenIndex(path)
		if err != nil {
			t.Fatal(err)
		}
		var m int
		if err := ix.db.QueryRow(`PRAGMA auto_vacuum`).Scan(&m); err != nil {
			t.Fatal(err)
		}
		if m != 2 {
			t.Errorf("%s: auto_vacuum = %d, want 2 (incremental)", filepath.Base(path), m)
		}
		ix.Close()
	}
}
