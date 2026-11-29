package store

import (
	"database/sql"
	"encoding/json"
	"slices"
)

// A person's preferences are one JSON object on their row. Each part of fog
// that keeps preferences there owns its own keys and leaves the rest alone
// (MergePersonPrefs): how they are notified is fog's (internal/push), and an
// app's share is that app's.

// PersonPrefs is a person's preferences JSON ("{}" when unset).
func (s *Store) PersonPrefs(personID int64) (string, error) {
	prefs, err := queryOne(s.db, scanValue[string], `SELECT prefs FROM people WHERE id = ?`, personID)
	if err != nil {
		return "", err
	}
	if prefs == "" {
		prefs = "{}"
	}
	return prefs, nil
}

// MergePersonPrefs sets the keys of patch (a JSON object) in a person's
// preferences and leaves every other key as it was, in one transaction, so
// two owners saving at once cannot undo each other. It returns the object
// as stored.
func (s *Store) MergePersonPrefs(personID int64, patch string) (string, error) {
	var add map[string]json.RawMessage
	if err := json.Unmarshal([]byte(patch), &add); err != nil {
		return "", err
	}
	var out string
	err := s.withTx(func(tx *sql.Tx) error {
		var raw string
		if err := tx.QueryRow(`SELECT prefs FROM people WHERE id = ?`, personID).Scan(&raw); err != nil {
			return err
		}
		cur := map[string]json.RawMessage{}
		if raw != "" {
			// An unreadable object is replaced rather than kept unreadable.
			json.Unmarshal([]byte(raw), &cur)
		}
		for k, v := range add {
			cur[k] = v
		}
		b, err := json.Marshal(cur)
		if err != nil {
			return err
		}
		out = string(b)
		_, err = tx.Exec(`UPDATE people SET prefs = ? WHERE id = ?`, out, personID)
		return err
	})
	return out, err
}

// ---- push subscriptions (0097) ----

// PushSub is one browser's Web Push subscription, a person's.
type PushSub struct {
	ID        int64  `json:"id"`
	PersonID  int64  `json:"personId"`
	Endpoint  string `json:"endpoint"`
	P256dh    string `json:"p256dh"`
	Auth      string `json:"auth"`
	CreatedAt string `json:"createdAt"`
	Failures  int    `json:"failures"`
}

// PutPushSub files a subscription for a person, made by one of their
// sessions (0 for none). An endpoint is one browser's: filed again — by the
// same person after signing back in, or by whoever uses that browser next —
// it moves to them.
func (s *Store) PutPushSub(personID, sessionID int64, endpoint, p256dh, auth string) error {
	var session any
	if sessionID != 0 {
		session = sessionID
	}
	_, err := s.db.Exec(`INSERT INTO push_subs (person_id, session_id, endpoint, p256dh, auth, created_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(endpoint) DO UPDATE SET person_id = excluded.person_id, session_id = excluded.session_id,
			p256dh = excluded.p256dh, auth = excluded.auth, failures = 0`,
		personID, session, endpoint, p256dh, auth, now())
	return err
}

// DeletePersonPushSub removes one of a person's subscriptions, named by its
// endpoint; another person's is left alone. It reports whether one went.
func (s *Store) DeletePersonPushSub(personID int64, endpoint string) (bool, error) {
	res, err := s.db.Exec(`DELETE FROM push_subs WHERE person_id = ? AND endpoint = ?`, personID, endpoint)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// DeletePushSub drops a subscription the push service says is gone.
func (s *Store) DeletePushSub(endpoint string) error {
	_, err := s.db.Exec(`DELETE FROM push_subs WHERE endpoint = ?`, endpoint)
	return err
}

// ClearPushFailures zeroes a subscription's failure count after a push
// that arrived.
func (s *Store) ClearPushFailures(endpoint string) error {
	_, err := s.db.Exec(`UPDATE push_subs SET failures = 0 WHERE endpoint = ? AND failures <> 0`, endpoint)
	return err
}

func (s *Store) NotePushFailure(endpoint string) error {
	_, err := s.db.Exec(`UPDATE push_subs SET failures = failures + 1 WHERE endpoint = ?`, endpoint)
	return err
}

// NotifyRecipient is what notifying one person takes: their prefs JSON
// ("{}" when unset) and their push subscriptions.
type NotifyRecipient struct {
	PersonID int64
	Handle   string
	Prefs    string
	Subs     []PushSub
}

// NotifyRecipients reads several people's preferences and subscriptions at
// once — one read of the people, one of their subscriptions — keyed by the
// ref asked for. A ref is a person's uid or handle, read the way
// PersonByRef reads it; refs naming no one have no entry.
func (s *Store) NotifyRecipients(refs []string) (map[string]NotifyRecipient, error) {
	var uids, handles []string
	for _, r := range refs {
		if isULID(r) {
			uids = append(uids, r)
		} else {
			handles = append(handles, r)
		}
	}
	type person struct {
		id          int64
		handle, uid string
		prefs       string
	}
	var people []person
	scan := func(sc scanner) error {
		var p person
		if err := sc.Scan(&p.id, &p.handle, &p.uid, &p.prefs); err != nil {
			return err
		}
		if p.prefs == "" {
			p.prefs = "{}"
		}
		people = append(people, p)
		return nil
	}
	for _, by := range []struct {
		col  string
		vals []string
	}{{"uid", uids}, {"handle", handles}} {
		for chunk := range slices.Chunk(by.vals, inChunk) {
			in, args := inList(chunk)
			if err := queryEach(s.db, scan, `SELECT id, handle, COALESCE(uid, ''), prefs FROM people
				WHERE `+by.col+` IN (`+in+`)`, args...); err != nil {
				return nil, err
			}
		}
	}

	out := map[string]NotifyRecipient{}
	byID := map[int64]person{}
	for _, p := range people {
		byID[p.id] = p
	}
	ids := make([]int64, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	subs := map[int64][]PushSub{}
	for chunk := range slices.Chunk(ids, inChunk) {
		in, args := inList(chunk)
		err := queryEach(s.db, func(sc scanner) error {
			var p PushSub
			if err := sc.Scan(&p.ID, &p.PersonID, &p.Endpoint, &p.P256dh, &p.Auth, &p.CreatedAt, &p.Failures); err != nil {
				return err
			}
			subs[p.PersonID] = append(subs[p.PersonID], p)
			return nil
		}, `SELECT id, person_id, endpoint, p256dh, auth, created_at, failures
			FROM push_subs WHERE person_id IN (`+in+`)`, args...)
		if err != nil {
			return nil, err
		}
	}
	for _, p := range byID {
		r := NotifyRecipient{PersonID: p.id, Handle: p.handle, Prefs: p.prefs, Subs: subs[p.id]}
		if p.uid != "" && slices.Contains(uids, p.uid) {
			out[p.uid] = r
		}
		if slices.Contains(handles, p.handle) {
			out[p.handle] = r
		}
	}
	return out, nil
}
