package store

import (
	"testing"
	"time"
)

func TestPGOutageLifecycleAndCoverage(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	t0 := time.Date(2026, 12, 4, 3, 28, 0, 0, time.UTC)

	o, opened, err := s.BeginPGOutage(t0, false, "")
	if err != nil || !opened {
		t.Fatalf("begin: %v opened=%v", err, opened)
	}
	// A second begin while one is open is the same outage.
	again, opened, err := s.BeginPGOutage(t0.Add(time.Minute), true, "x")
	if err != nil || opened || again.ID != o.ID || again.Planned {
		t.Fatalf("second begin: %+v opened=%v err=%v", again, opened, err)
	}

	lead, grace := 30*time.Second, 2*time.Minute
	// Open: covers from start-lead on.
	if _, ok, _ := s.PGOutageCovering(t0.Add(-20*time.Second), lead, grace); !ok {
		t.Fatal("an error just before the watcher saw the outage is part of it")
	}
	if _, ok, _ := s.PGOutageCovering(t0.Add(-time.Minute), lead, grace); ok {
		t.Fatal("an error a minute before the outage is not part of it")
	}
	if _, ok, _ := s.PGOutageCovering(t0.Add(time.Hour), lead, grace); !ok {
		t.Fatal("an open outage covers everything after its start")
	}

	if err := s.AbsorbPGOutageError(o.ID, "hub"); err != nil {
		t.Fatal(err)
	}
	s.AbsorbPGOutageError(o.ID, "hub")
	s.AbsorbPGOutageError(o.ID, "clerk")

	end := t0.Add(3 * time.Minute)
	closed, ok, err := s.EndPGOutage(end)
	if err != nil || !ok {
		t.Fatalf("end: %v ok=%v", err, ok)
	}
	if closed.Errors["hub"] != 2 || closed.Errors["clerk"] != 1 || closed.Absorbed() != 3 {
		t.Fatalf("counts: %+v", closed.Errors)
	}
	if _, ok, _ := s.OpenPGOutage(); ok {
		t.Fatal("still open after end")
	}
	// Closed: covers until end+grace, not after.
	if _, ok, _ := s.PGOutageCovering(end.Add(90*time.Second), lead, grace); !ok {
		t.Fatal("reconnect errors just after the end are part of it")
	}
	if _, ok, _ := s.PGOutageCovering(end.Add(5*time.Minute), lead, grace); ok {
		t.Fatal("five minutes after the end is a new problem")
	}

	// An outage learned of afterwards.
	rec, err := s.RecordPGOutage(t0.Add(time.Hour), t0.Add(time.Hour+10*time.Second), true, "recreating the container")
	if err != nil || !rec.Planned || rec.EndedAt == "" {
		t.Fatalf("record: %+v %v", rec, err)
	}
	list, err := s.RecentPGOutages(10)
	if err != nil || len(list) != 2 || list[0].ID != rec.ID {
		t.Fatalf("recent: %+v %v", list, err)
	}

	// Pruning takes the counts with the outage.
	n, err := s.PrunePGOutages(pgTime(t0.Add(30 * time.Minute)))
	if err != nil || n != 1 {
		t.Fatalf("prune: n=%d err=%v", n, err)
	}
	var left int
	s.db.QueryRow(`SELECT COUNT(*) FROM pg_outage_errors`).Scan(&left)
	if left != 0 {
		t.Fatalf("%d counts outlived their outage", left)
	}
}
