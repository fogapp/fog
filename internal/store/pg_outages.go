package store

import (
	"database/sql"
	"errors"
	"time"
)

// PGOutage is one stretch the shared Postgres could not be reached
// (internal/pgwatch). EndedAt is "" while it lasts. Errors counts, per app,
// the connection errors that arrived during it and were filed under it
// instead of each opening an error group.
type PGOutage struct {
	ID        int64            `json:"id"`
	StartedAt string           `json:"startedAt"`
	EndedAt   string           `json:"endedAt,omitempty"`
	Planned   bool             `json:"planned"`
	Reason    string           `json:"reason,omitempty"`
	Errors    map[string]int64 `json:"errors"`
}

// Absorbed is how many app errors were filed under the outage, in all.
func (o PGOutage) Absorbed() int64 {
	var n int64
	for _, c := range o.Errors {
		n += c
	}
	return n
}

// pgTime is how outage times are written: RFC 3339 in UTC, so the strings
// compare as the times do.
func pgTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// BeginPGOutage opens an outage that started at startedAt. At most one is
// open: with one open already, that one is returned untouched and opened
// is false.
func (s *Store) BeginPGOutage(startedAt time.Time, planned bool, reason string) (o PGOutage, opened bool, err error) {
	r, err := s.db.Exec(`INSERT INTO pg_outages (started_at, planned, reason) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`,
		pgTime(startedAt), boolToInt(planned), reason)
	if err != nil {
		return PGOutage{}, false, err
	}
	n, _ := r.RowsAffected()
	o, _, err = s.OpenPGOutage()
	return o, n > 0, err
}

// RecordPGOutage files an outage already over: one the watcher learned of
// only after the fact (the container restarted between two looks).
func (s *Store) RecordPGOutage(startedAt, endedAt time.Time, planned bool, reason string) (PGOutage, error) {
	r, err := s.db.Exec(`INSERT INTO pg_outages (started_at, ended_at, planned, reason) VALUES (?, ?, ?, ?)`,
		pgTime(startedAt), pgTime(endedAt), boolToInt(planned), reason)
	if err != nil {
		return PGOutage{}, err
	}
	id, _ := r.LastInsertId()
	return s.pgOutage(id)
}

// OpenPGOutage is the outage in progress, if there is one.
func (s *Store) OpenPGOutage() (PGOutage, bool, error) {
	var id int64
	err := s.db.QueryRow(`SELECT id FROM pg_outages WHERE ended_at IS NULL`).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return PGOutage{}, false, nil
	}
	if err != nil {
		return PGOutage{}, false, err
	}
	o, err := s.pgOutage(id)
	return o, err == nil, err
}

// EndPGOutage closes the open outage at endedAt and returns it; ok is false
// when none was open.
func (s *Store) EndPGOutage(endedAt time.Time) (PGOutage, bool, error) {
	o, ok, err := s.OpenPGOutage()
	if err != nil || !ok {
		return PGOutage{}, false, err
	}
	if _, err := s.db.Exec(`UPDATE pg_outages SET ended_at = ? WHERE id = ?`, pgTime(endedAt), o.ID); err != nil {
		return PGOutage{}, false, err
	}
	o.EndedAt = pgTime(endedAt)
	return o, true, nil
}

// PGOutageCovering is the latest outage that at falls within, once its
// start is moved lead earlier and its end grace later: the watcher sees an
// outage begin a few seconds after the apps do, and apps go on reporting
// the reconnects for a while after it ends. An open outage covers
// everything from its start (less lead) on.
func (s *Store) PGOutageCovering(at time.Time, lead, grace time.Duration) (PGOutage, bool, error) {
	var id int64
	err := s.db.QueryRow(`SELECT id FROM pg_outages
		WHERE started_at <= ? AND (ended_at IS NULL OR ended_at >= ?)
		ORDER BY started_at DESC LIMIT 1`,
		pgTime(at.Add(lead)), pgTime(at.Add(-grace))).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return PGOutage{}, false, nil
	}
	if err != nil {
		return PGOutage{}, false, err
	}
	o, err := s.pgOutage(id)
	return o, err == nil, err
}

// AbsorbPGOutageError counts one of app's errors under the outage.
func (s *Store) AbsorbPGOutageError(outageID int64, app string) error {
	_, err := s.db.Exec(`INSERT INTO pg_outage_errors (outage_id, app_name, events) VALUES (?, ?, 1)
		ON CONFLICT (outage_id, app_name) DO UPDATE SET events = events + 1`, outageID, app)
	return err
}

// RecentPGOutages lists the latest outages, newest first.
func (s *Store) RecentPGOutages(limit int) ([]PGOutage, error) {
	ids, err := queryAll(s.db, func(sc scanner) (int64, error) {
		var id int64
		return id, sc.Scan(&id)
	}, `SELECT id FROM pg_outages ORDER BY started_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	out := make([]PGOutage, 0, len(ids))
	for _, id := range ids {
		o, err := s.pgOutage(id)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, nil
}

// PrunePGOutages deletes outages that ended before the cutoff (RFC 3339),
// and their counts with them.
func (s *Store) PrunePGOutages(cutoff string) (int64, error) {
	return s.pruneBatched("pg_outages", "ended_at IS NOT NULL AND ended_at < ?", cutoff)
}

func (s *Store) pgOutage(id int64) (PGOutage, error) {
	o := PGOutage{ID: id, Errors: map[string]int64{}}
	var ended sql.NullString
	var planned int
	if err := s.db.QueryRow(`SELECT started_at, ended_at, planned, reason FROM pg_outages WHERE id = ?`, id).
		Scan(&o.StartedAt, &ended, &planned, &o.Reason); err != nil {
		return PGOutage{}, err
	}
	o.EndedAt, o.Planned = ended.String, planned != 0
	rows, err := s.db.Query(`SELECT app_name, events FROM pg_outage_errors WHERE outage_id = ?`, id)
	if err != nil {
		return PGOutage{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var app string
		var n int64
		if err := rows.Scan(&app, &n); err != nil {
			return PGOutage{}, err
		}
		o.Errors[app] = n
	}
	return o, rows.Err()
}
