package store

// AppDeclaration is the manifest last applied to an app from outside
// (/admin/v1): what its repository said of it then. Every apply replaces
// it; deleting the app deletes it. An app with none was never applied to.
type AppDeclaration struct {
	AppID int64 `json:"appId"`
	// Manifest is the applied AppSpec as JSON, before it was merged with
	// what the app already had.
	Manifest string `json:"manifest"`
	// Actor is who applied it, as the audit log names them (api:<token>).
	Actor     string `json:"actor"`
	AppliedAt string `json:"appliedAt"`
}

const declarationCols = `app_id, manifest, actor, applied_at`

func scanDeclaration(r scanner) (AppDeclaration, error) {
	var d AppDeclaration
	err := r.Scan(&d.AppID, &d.Manifest, &d.Actor, &d.AppliedAt)
	return d, err
}

// SetAppDeclaration records the manifest just applied to an app, in place
// of the one before.
func (s *Store) SetAppDeclaration(d AppDeclaration) error {
	_, err := s.db.Exec(`INSERT INTO app_declarations (`+declarationCols+`) VALUES (?, ?, ?, ?)
		ON CONFLICT(app_id) DO UPDATE SET manifest = excluded.manifest, actor = excluded.actor, applied_at = excluded.applied_at`,
		d.AppID, d.Manifest, d.Actor, now())
	return err
}

// AppDeclaration is the manifest last applied to an app; ErrNotFound for
// one never applied to.
func (s *Store) AppDeclaration(appID int64) (*AppDeclaration, error) {
	return ptr(queryOne(s.rdb, scanDeclaration, `SELECT `+declarationCols+` FROM app_declarations WHERE app_id = ?`, appID))
}

// AppDeclarations is every app's last applied manifest, by app id.
func (s *Store) AppDeclarations() (map[int64]AppDeclaration, error) {
	out := map[int64]AppDeclaration{}
	list, err := queryAll(s.rdb, scanDeclaration, `SELECT `+declarationCols+` FROM app_declarations`)
	for _, d := range list {
		out[d.AppID] = d
	}
	return out, err
}
