package store

import (
	"database/sql"
	"errors"
)

// Outage is one stretch the Internet was unreachable. EndedAt is "" while
// it lasts.
type Outage struct {
	ID        int64  `json:"id"`
	StartedAt string `json:"startedAt"`
	EndedAt   string `json:"endedAt,omitempty"`
}

// BeginOutage opens an outage that started at startedAt (RFC 3339). At most
// one is open: with one open already, that one is returned untouched.
func (s *Store) BeginOutage(startedAt string) (Outage, error) {
	if _, err := s.db.Exec(`INSERT INTO outages (started_at) VALUES (?) ON CONFLICT DO NOTHING`, startedAt); err != nil {
		return Outage{}, err
	}
	o, _, err := s.OpenOutage()
	return o, err
}

// OpenOutage is the outage in progress, if there is one.
func (s *Store) OpenOutage() (Outage, bool, error) {
	var o Outage
	err := s.db.QueryRow(`SELECT id, started_at FROM outages WHERE ended_at IS NULL`).Scan(&o.ID, &o.StartedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Outage{}, false, nil
	}
	return o, err == nil, err
}

// EndOutage closes the open outage at endedAt and returns it; ok is false
// when none was open.
func (s *Store) EndOutage(endedAt string) (Outage, bool, error) {
	o, ok, err := s.OpenOutage()
	if err != nil || !ok {
		return Outage{}, false, err
	}
	if _, err := s.db.Exec(`UPDATE outages SET ended_at = ? WHERE id = ?`, endedAt, o.ID); err != nil {
		return Outage{}, false, err
	}
	o.EndedAt = endedAt
	return o, true, nil
}

// RecentOutages lists the latest outages, newest first.
func (s *Store) RecentOutages(limit int) ([]Outage, error) {
	return queryAll(s.db, func(sc scanner) (Outage, error) {
		var o Outage
		var ended sql.NullString
		err := sc.Scan(&o.ID, &o.StartedAt, &ended)
		o.EndedAt = ended.String
		return o, err
	}, `SELECT id, started_at, ended_at FROM outages ORDER BY id DESC LIMIT ?`, limit)
}

// PruneOutages deletes outages that ended before the cutoff (RFC 3339).
func (s *Store) PruneOutages(cutoff string) (int64, error) {
	return s.pruneBatched("outages", "ended_at IS NOT NULL AND ended_at < ?", cutoff)
}
