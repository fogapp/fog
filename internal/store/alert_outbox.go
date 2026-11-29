package store

// HeldAlert is one alert waiting for the Internet.
type HeldAlert struct {
	ID        int64
	CreatedAt string
	Title     string
	Body      string
}

// alertOutboxCap bounds the queue: an outage of weeks must not fill the
// database, and nobody wants its every alert pushed at once afterwards.
const alertOutboxCap = 200

// HoldAlert queues an alert to push later. Past the cap the oldest go.
func (s *Store) HoldAlert(title, body string) error {
	if _, err := s.db.Exec(`INSERT INTO alert_outbox (created_at, title, body) VALUES (?, ?, ?)`, now(), title, body); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM alert_outbox WHERE id <= (SELECT id FROM alert_outbox ORDER BY id DESC LIMIT 1 OFFSET ?)`, alertOutboxCap)
	return err
}

// HeldAlerts lists the queue, oldest first.
func (s *Store) HeldAlerts() ([]HeldAlert, error) {
	return queryAll(s.db, func(sc scanner) (HeldAlert, error) {
		var a HeldAlert
		err := sc.Scan(&a.ID, &a.CreatedAt, &a.Title, &a.Body)
		return a, err
	}, `SELECT id, created_at, title, body FROM alert_outbox ORDER BY id`)
}

// DropHeldAlert removes one alert from the queue: it was sent.
func (s *Store) DropHeldAlert(id int64) error {
	_, err := s.db.Exec(`DELETE FROM alert_outbox WHERE id = ?`, id)
	return err
}
