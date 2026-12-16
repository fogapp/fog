package store

import (
	"encoding/json"
	"sort"
)

// Churn: what each night's backups added that no earlier backup held. It
// is what the next offsite sync uploads, and — once retention lets it go —
// what sits hidden but billed at the provider for weeks. Fog records it as
// each backup is written into the incremental store: a Drive snapshot by
// folder, an app backup as one figure.

// SetFileSnapshotChurn records a Drive snapshot's new bytes by folder.
func (s *Store) SetFileSnapshotChurn(id int64, byFolder map[string]int64) error {
	b, err := json.Marshal(byFolder)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`UPDATE file_snapshots SET churn = ? WHERE id = ?`, string(b), id)
	return err
}

// SetBackupStoreNew records what an app backup added to the store.
func (s *Store) SetBackupStoreNew(id, newBytes int64) error {
	_, err := s.db.Exec(`UPDATE backups SET store_new_bytes = ? WHERE id = ?`, newBytes, id)
	return err
}

// ChurnSource is one place backups' new bytes came from over a window: a
// Drive folder ("Apps/Stream/cache") or an app's own backups ("app:hub").
type ChurnSource struct {
	// Name is the Drive folder, or the app's name for its own backups.
	Name string `json:"name"`
	// Kind is "drive" (a folder in Drive's snapshots) or "app" (the
	// app's own backups).
	Kind  string `json:"kind" ts:"\"drive\" | \"app\""`
	Bytes int64  `json:"bytes"`
	// Nights is how many of the window's backups it added to.
	Nights int `json:"nights"`
}

// ChurnSince adds up, by source, what every backup since since (RFC 3339)
// added, largest first.
func (s *Store) ChurnSince(since string) ([]ChurnSource, error) {
	type key struct{ kind, name string }
	acc := map[key]*ChurnSource{}
	add := func(kind, name string, n int64) {
		if n <= 0 {
			return
		}
		k := key{kind, name}
		c := acc[k]
		if c == nil {
			c = &ChurnSource{Name: name, Kind: kind}
			acc[k] = c
		}
		c.Bytes += n
		c.Nights++
	}
	err := queryEach(s.db, func(sc scanner) error {
		var raw string
		if err := sc.Scan(&raw); err != nil {
			return err
		}
		var by map[string]int64
		if json.Unmarshal([]byte(raw), &by) != nil {
			return nil
		}
		for folder, n := range by {
			add("drive", folder, n)
		}
		return nil
	}, `SELECT churn FROM file_snapshots WHERE churn != '' AND created_at >= ?`, since)
	if err != nil {
		return nil, err
	}
	err = queryEach(s.db, func(sc scanner) error {
		var name string
		var n int64
		if err := sc.Scan(&name, &n); err != nil {
			return err
		}
		add("app", name, n)
		return nil
	}, `SELECT a.name, b.store_new_bytes FROM backups b JOIN apps a ON a.id = b.app_id
		WHERE b.store_new_bytes > 0 AND b.created_at >= ?`, since)
	if err != nil {
		return nil, err
	}
	out := make([]ChurnSource, 0, len(acc))
	for _, c := range acc {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Bytes != out[j].Bytes {
			return out[i].Bytes > out[j].Bytes
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}
