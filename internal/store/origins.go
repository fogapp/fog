package store

// AppOrigin is what an app was made from: a catalog entry or an imported
// manifest, kept as it stood when the app was created. It is written once
// and never edited; deleting the app deletes it.
type AppOrigin struct {
	AppID int64 `json:"appId"`
	// Kind: "catalog" (installed from the store) or "manifest" (imported).
	Kind string `json:"kind"`
	// Catalog and Entry name the catalog entry, for kind "catalog".
	Catalog string `json:"catalog,omitempty"`
	Entry   string `json:"entry,omitempty"`
	// Manifest is the source's AppSpec as JSON, before the operator's
	// answers and fog's wiring were laid over it.
	Manifest  string `json:"manifest"`
	CreatedAt string `json:"createdAt"`
}

const originCols = `app_id, kind, catalog, entry, manifest, created_at`

func scanOrigin(r scanner) (AppOrigin, error) {
	var o AppOrigin
	err := r.Scan(&o.AppID, &o.Kind, &o.Catalog, &o.Entry, &o.Manifest, &o.CreatedAt)
	return o, err
}

// SetAppOrigin records what an app was made from. The first record stands:
// an origin is a fact about the app's creation, not a setting.
func (s *Store) SetAppOrigin(o AppOrigin) error {
	_, err := s.db.Exec(`INSERT INTO app_origins (`+originCols+`) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(app_id) DO NOTHING`, o.AppID, o.Kind, o.Catalog, o.Entry, o.Manifest, now())
	return err
}

// AppOrigin is what an app was made from; ErrNotFound for an app made
// before origins were kept, or made by hand.
func (s *Store) AppOrigin(appID int64) (*AppOrigin, error) {
	return ptr(queryOne(s.rdb, scanOrigin, `SELECT `+originCols+` FROM app_origins WHERE app_id = ?`, appID))
}

// AppOrigins is every recorded origin, by app id.
func (s *Store) AppOrigins() (map[int64]AppOrigin, error) {
	out := map[int64]AppOrigin{}
	err := queryEach(s.rdb, func(r scanner) error {
		o, err := scanOrigin(r)
		if err == nil {
			out[o.AppID] = o
		}
		return err
	}, `SELECT `+originCols+` FROM app_origins`)
	return out, err
}
