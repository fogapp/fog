package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func autoVacuum(t *testing.T, db *sql.DB) int {
	t.Helper()
	var m int
	if err := db.QueryRow(`PRAGMA auto_vacuum`).Scan(&m); err != nil {
		t.Fatal(err)
	}
	return m
}

// A new fog.db is incremental from its first table, and so is the
// template every test store is copied from — otherwise each of them would
// pay for a converting VACUUM on open.
func TestNewStoreIsIncremental(t *testing.T) {
	t.Parallel()

	for _, open := range []func(string) (*Store, error){Open, openTest} {
		s, err := open(filepath.Join(t.TempDir(), "fog.db"))
		if err != nil {
			t.Fatal(err)
		}
		if m := autoVacuum(t, s.db); m != 2 {
			t.Errorf("auto_vacuum = %d, want 2 (incremental)", m)
		}
		s.Close()
	}
}

// A fog.db from before auto_vacuum was set is converted the first time it
// opens, and stays converted.
func TestOpenConvertsAnOldStoreToIncremental(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "fog.db")
	old, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`CREATE TABLE leftover (v TEXT); INSERT INTO leftover VALUES ('x')`); err != nil {
		t.Fatal(err)
	}
	if m := autoVacuum(t, old); m != 0 {
		t.Fatalf("setup: auto_vacuum = %d, want 0", m)
	}
	old.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if m := autoVacuum(t, s.db); m != 2 {
		t.Fatalf("auto_vacuum = %d after open, want 2", m)
	}
	var v string
	if err := s.db.QueryRow(`SELECT v FROM leftover`).Scan(&v); err != nil || v != "x" {
		t.Fatalf("data after the conversion: %q, %v", v, err)
	}
}
