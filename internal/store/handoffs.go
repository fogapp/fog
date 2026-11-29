package store

// Handoff is one problem fog handed to Devop (docs/maintenance.md › Handing
// over to Devop). See migration 0105.
type Handoff struct {
	ID     int64  `json:"id"`
	Source string `json:"source"`
	App    string `json:"app"`
	// Key is the name Devop knows the problem by.
	Key    string `json:"key"`
	Status string `json:"status" ts:"\"standing\" | \"withdrawn\""`
	// Answer is Devop's last answer as it gave it (JSON), "" before the
	// first; the API decodes it rather than sending a string of JSON.
	Answer    string `json:"-"`
	CheckedAt string `json:"checkedAt,omitempty"`
	// Error is why the last call to Devop failed, "" when it didn't.
	Error string `json:"error,omitempty"`
	// BaseCommit is what the app ran while Devop had merged nothing;
	// WatchCommit the deploy that followed its merge, watched since
	// WatchSince for the error coming back.
	BaseCommit  string `json:"-"`
	WatchCommit string `json:"watchCommit,omitempty"`
	WatchSince  string `json:"watchSince,omitempty"`
	CreatedBy   string `json:"createdBy"`
	CreatedAt   string `json:"createdAt"`
	UpdatedAt   string `json:"updatedAt"`
	WithdrawnAt string `json:"withdrawnAt,omitempty"`
}

const handoffCols = `id, source, app, key, status, answer, checked_at, error, base_commit, watch_commit, watch_since,
	created_by, created_at, updated_at, withdrawn_at`

func scanHandoff(sc scanner) (Handoff, error) {
	var h Handoff
	err := sc.Scan(&h.ID, &h.Source, &h.App, &h.Key, &h.Status, &h.Answer, &h.CheckedAt, &h.Error, &h.BaseCommit,
		&h.WatchCommit, &h.WatchSince, &h.CreatedBy, &h.CreatedAt, &h.UpdatedAt, &h.WithdrawnAt)
	return h, err
}

// StandHandoff records that source is handed over and stands: a new row,
// or the withdrawn one brought back with its watch cleared.
func (s *Store) StandHandoff(source, app, key, baseCommit, actor string) (*Handoff, error) {
	n := now()
	_, err := s.db.Exec(`INSERT INTO handoffs (source, app, key, status, base_commit, created_by, created_at, updated_at)
		VALUES (?, ?, ?, 'standing', ?, ?, ?, ?)
		ON CONFLICT(source) DO UPDATE SET status = 'standing', app = excluded.app, key = excluded.key,
			base_commit = excluded.base_commit, watch_commit = '', watch_since = '', withdrawn_at = '',
			updated_at = excluded.updated_at`, source, app, key, baseCommit, actor, n, n)
	if err != nil {
		return nil, err
	}
	return s.HandoffFor(source)
}

// HandoffFor is the handoff of a source ("error:12"), or ErrNotFound.
func (s *Store) HandoffFor(source string) (*Handoff, error) {
	h, err := queryOne(s.db, scanHandoff, `SELECT `+handoffCols+` FROM handoffs WHERE source = ?`, source)
	if err != nil {
		return nil, err
	}
	return &h, nil
}

func (s *Store) HandoffByID(id int64) (*Handoff, error) {
	h, err := queryOne(s.db, scanHandoff, `SELECT `+handoffCols+` FROM handoffs WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	return &h, nil
}

// ListHandoffs lists handoffs newest first; standing only leaves out the
// withdrawn.
func (s *Store) ListHandoffs(standing bool, limit int) ([]Handoff, error) {
	q := `SELECT ` + handoffCols + ` FROM handoffs`
	if standing {
		q += ` WHERE status = 'standing'`
	}
	return orEmpty(queryAll(s.rdb, scanHandoff, q+` ORDER BY id DESC LIMIT ?`, limit))
}

// SetHandoffAnswer keeps what Devop last said, and clears the last failure.
func (s *Store) SetHandoffAnswer(id int64, answer string) error {
	n := now()
	_, err := s.db.Exec(`UPDATE handoffs SET answer = ?, checked_at = ?, error = '', updated_at = ? WHERE id = ?`, answer, n, n, id)
	return err
}

// SetHandoffError keeps why the last call to Devop failed.
func (s *Store) SetHandoffError(id int64, msg string) error {
	_, err := s.db.Exec(`UPDATE handoffs SET error = ?, updated_at = ? WHERE id = ?`, msg, now(), id)
	return err
}

// SetHandoffWatch moves a handoff's commits: base is what the app ran with
// nothing of Devop's merged; commit and since are the deploy being watched,
// "" for none.
func (s *Store) SetHandoffWatch(id int64, base, commit, since string) error {
	_, err := s.db.Exec(`UPDATE handoffs SET base_commit = ?, watch_commit = ?, watch_since = ?, updated_at = ? WHERE id = ?`,
		base, commit, since, now(), id)
	return err
}

// WithdrawHandoff marks a handoff over.
func (s *Store) WithdrawHandoff(id int64) error {
	n := now()
	_, err := s.db.Exec(`UPDATE handoffs SET status = 'withdrawn', withdrawn_at = ?, watch_commit = '', watch_since = '',
		updated_at = ? WHERE id = ?`, n, n, id)
	return err
}
