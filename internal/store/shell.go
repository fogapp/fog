package store

// SetAppShell records what an app's fog.yaml declares about its place in
// fog's own pages (fog-shell/1), as JSON; "" is none.
func (s *Store) SetAppShell(appID int64, declared string) error {
	_, err := s.db.Exec(`UPDATE apps SET shell = ?, updated_at = ? WHERE id = ?`, declared, now(), appID)
	return err
}

// AllAppShell answers every app's recorded shell declaration by id, leaving
// out the apps that declare none.
func (s *Store) AllAppShell() (map[int64]string, error) {
	out := map[int64]string{}
	err := queryEach(s.db, func(sc scanner) error {
		var id int64
		var raw string
		if err := sc.Scan(&id, &raw); err != nil {
			return err
		}
		out[id] = raw
		return nil
	}, `SELECT id, shell FROM apps WHERE shell != ''`)
	return out, err
}
