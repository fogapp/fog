package store

// LanLease is an address fog leased from the household router for one of
// an app's services (apps/lanlease.go). Address is empty once given back;
// the MAC stays the service's.
type LanLease struct {
	AppID     int64  `json:"appId"`
	Service   string `json:"service"`
	MAC       string `json:"mac"`
	Address   string `json:"address"`
	Server    string `json:"server"`
	ExpiresAt string `json:"expiresAt"`
	RenewedAt string `json:"renewedAt"`
}

const lanLeaseCols = `app_id, service, mac, address, server, expires_at, renewed_at`

func scanLanLease(r scanner) (LanLease, error) {
	var l LanLease
	err := r.Scan(&l.AppID, &l.Service, &l.MAC, &l.Address, &l.Server, &l.ExpiresAt, &l.RenewedAt)
	return l, err
}

// SetLanLease records a service's lease in place of the one before.
func (s *Store) SetLanLease(l LanLease) error {
	_, err := s.db.Exec(`INSERT INTO lan_leases (`+lanLeaseCols+`) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(app_id, service) DO UPDATE SET mac = excluded.mac, address = excluded.address,
			server = excluded.server, expires_at = excluded.expires_at, renewed_at = excluded.renewed_at`,
		l.AppID, l.Service, l.MAC, l.Address, l.Server, l.ExpiresAt, l.RenewedAt)
	return err
}

// LanLease answers a service's lease; ErrNotFound for one never leased.
// Read on the primary: a deploy renders the address it answers.
func (s *Store) LanLease(appID int64, service string) (*LanLease, error) {
	return ptr(queryOne(s.db, scanLanLease, `SELECT `+lanLeaseCols+` FROM lan_leases WHERE app_id = ? AND service = ?`, appID, service))
}

// LanLeases answers every lease recorded, of every app.
func (s *Store) LanLeases() ([]LanLease, error) {
	return queryAll(s.db, scanLanLease, `SELECT `+lanLeaseCols+` FROM lan_leases ORDER BY app_id, service`)
}
