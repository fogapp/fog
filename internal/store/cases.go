package store

import "database/sql"

// Case is one maintenance case (docs/maintenance.md). See migration 0094.
type Case struct {
	ID     int64  `json:"id"`
	App    string `json:"app,omitempty"`
	Kind   string `json:"kind" ts:"\"fix\" | \"change\" | \"port\""`
	Title  string `json:"title"`
	Source string `json:"source,omitempty"`
	// Status is where the case is: working (the mechanic is on a turn),
	// waiting (for the operator), proposed (a patch is ready), and the ends.
	Status       string `json:"status" ts:"\"working\" | \"waiting\" | \"proposed\" | \"planned\" | \"applying\" | \"watching\" | \"closed\" | \"failed\""`
	CreatedBy    string `json:"createdBy"`
	CreatedAt    string `json:"createdAt"`
	UpdatedAt    string `json:"updatedAt"`
	ClosedAt     string `json:"closedAt,omitempty"`
	Proposal     string `json:"proposal,omitempty"`
	ProposalBase string `json:"proposalBase,omitempty"`
	Tokens       int64  `json:"tokens"`
	Error        string `json:"error,omitempty"`
	// Plan is the frozen plan as JSON (maintenance.Plan), once one is made.
	Plan          string `json:"plan,omitempty"`
	AppliedCommit string `json:"appliedCommit,omitempty"`
	AppliedAt     string `json:"appliedAt,omitempty"`
	WatchUntil    string `json:"watchUntil,omitempty"`
	// ConfigProposal is the spec changes the mechanic proposed instead of a
	// patch, as JSON (maintenance.ConfigProposal). A case holds one kind of
	// proposal at a time.
	ConfigProposal string `json:"-"`
	// Probation is an applied config change's record as JSON
	// (maintenance.Probation): the revisions it wrote and what it is held to.
	Probation string `json:"-"`
}

// CaseMessage is one turn of a case's conversation, in the API's own JSON.
type CaseMessage struct {
	ID        int64  `json:"id"`
	CaseID    int64  `json:"caseId"`
	Role      string `json:"role" ts:"\"user\" | \"assistant\""`
	Author    string `json:"author,omitempty"`
	Content   string `json:"content"`
	CreatedAt string `json:"createdAt"`
}

const caseCols = `id, app, kind, title, source, status, created_by, created_at, updated_at, closed_at,
	proposal, proposal_base, tokens, error, plan, applied_commit, applied_at, watch_until, config_proposal, probation`

func scanCase(sc scanner) (Case, error) {
	var c Case
	err := sc.Scan(&c.ID, &c.App, &c.Kind, &c.Title, &c.Source, &c.Status, &c.CreatedBy, &c.CreatedAt,
		&c.UpdatedAt, &c.ClosedAt, &c.Proposal, &c.ProposalBase, &c.Tokens, &c.Error,
		&c.Plan, &c.AppliedCommit, &c.AppliedAt, &c.WatchUntil, &c.ConfigProposal, &c.Probation)
	return c, err
}

// CreateCase opens a case in status.
func (s *Store) CreateCase(app, kind, title, source, status, createdBy string) (*Case, error) {
	n := now()
	res, err := s.db.Exec(`INSERT INTO maintenance_cases (app, kind, title, source, status, created_by, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, app, kind, title, source, status, createdBy, n, n)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return s.CaseByID(id)
}

func (s *Store) CaseByID(id int64) (*Case, error) {
	c, err := queryOne(s.db, scanCase, `SELECT `+caseCols+` FROM maintenance_cases WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// ListCases lists cases newest first; open only leaves out closed and failed.
func (s *Store) ListCases(open bool, limit int) ([]Case, error) {
	q := `SELECT ` + caseCols + ` FROM maintenance_cases`
	if open {
		q += ` WHERE status NOT IN ('closed', 'failed')`
	}
	return orEmpty(queryAll(s.rdb, scanCase, q+` ORDER BY id DESC LIMIT ?`, limit))
}

// OpenCaseFor is the newest case still open for a source ("error:12"), or
// ErrNotFound.
func (s *Store) OpenCaseFor(source string) (*Case, error) {
	c, err := queryOne(s.db, scanCase, `SELECT `+caseCols+` FROM maintenance_cases
		WHERE source = ? AND status NOT IN ('closed', 'failed') ORDER BY id DESC LIMIT 1`, source)
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// SetCaseStatus moves a case; errMsg is kept (or cleared, when empty).
// Reaching closed or failed stamps closed_at.
func (s *Store) SetCaseStatus(id int64, status, errMsg string) error {
	n := now()
	closed := ""
	if status == "closed" || status == "failed" {
		closed = n
	}
	_, err := s.db.Exec(`UPDATE maintenance_cases SET status = ?, error = ?, updated_at = ?, closed_at = ? WHERE id = ?`,
		status, errMsg, n, closed, id)
	return err
}

// SetCaseProposal records the patch the mechanic proposed and the commit it
// was made on. It replaces a config proposal: a case proposes one thing.
func (s *Store) SetCaseProposal(id int64, sha, base string) error {
	_, err := s.db.Exec(`UPDATE maintenance_cases SET proposal = ?, proposal_base = ?, config_proposal = '', updated_at = ? WHERE id = ?`,
		sha, base, now(), id)
	return err
}

// SetCaseConfigProposal records the config change the mechanic proposed. It
// replaces a patch proposal.
func (s *Store) SetCaseConfigProposal(id int64, proposal string) error {
	_, err := s.db.Exec(`UPDATE maintenance_cases SET config_proposal = ?, proposal = '', proposal_base = '', updated_at = ? WHERE id = ?`,
		proposal, now(), id)
	return err
}

// SetCaseProbation records an applied config change's probation (empty
// clears it).
func (s *Store) SetCaseProbation(id int64, probation string) error {
	_, err := s.db.Exec(`UPDATE maintenance_cases SET probation = ?, updated_at = ? WHERE id = ?`, probation, now(), id)
	return err
}

// AddCaseTokens charges tokens to a case's budget.
func (s *Store) AddCaseTokens(id, tokens int64) error {
	_, err := s.db.Exec(`UPDATE maintenance_cases SET tokens = tokens + ? WHERE id = ?`, tokens, id)
	return err
}

// AppendCaseMessage adds one turn to a case's conversation.
func (s *Store) AppendCaseMessage(caseID int64, role, author, content string) error {
	n := now()
	return s.withTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO maintenance_case_messages (case_id, role, author, content, created_at) VALUES (?, ?, ?, ?, ?)`,
			caseID, role, author, content, n); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE maintenance_cases SET updated_at = ? WHERE id = ?`, n, caseID)
		return err
	})
}

// CaseMessages is a case's whole conversation, oldest first.
func (s *Store) CaseMessages(caseID int64) ([]CaseMessage, error) {
	return orEmpty(queryAll(s.db, func(sc scanner) (CaseMessage, error) {
		var m CaseMessage
		err := sc.Scan(&m.ID, &m.CaseID, &m.Role, &m.Author, &m.Content, &m.CreatedAt)
		return m, err
	}, `SELECT id, case_id, role, author, content, created_at FROM maintenance_case_messages WHERE case_id = ? ORDER BY id`, caseID))
}

// SetCasePlan records the case's plan (empty clears it).
func (s *Store) SetCasePlan(id int64, plan string) error {
	_, err := s.db.Exec(`UPDATE maintenance_cases SET plan = ?, updated_at = ? WHERE id = ?`, plan, now(), id)
	return err
}

// SetCaseApplied records what applying the plan deployed and until when
// fog watches it.
func (s *Store) SetCaseApplied(id int64, commit, watchUntil string) error {
	n := now()
	_, err := s.db.Exec(`UPDATE maintenance_cases SET applied_commit = ?, applied_at = ?, watch_until = ?, updated_at = ? WHERE id = ?`,
		commit, n, watchUntil, n, id)
	return err
}

// CasesInStatus lists the cases in one status, oldest first.
func (s *Store) CasesInStatus(status string) ([]Case, error) {
	return orEmpty(queryAll(s.db, scanCase, `SELECT `+caseCols+` FROM maintenance_cases WHERE status = ? ORDER BY id`, status))
}

// PruneClosedCases deletes cases closed before the cutoff (RFC3339), and
// their transcripts with them (maintenance_case_messages cascades). Closed
// only: closing a case removes its workspace, while a failed one keeps its
// checkout for a reopen, so deleting its row would strand that directory.
// Open cases are never touched, and reopening clears closed_at, so a case
// reopened mid-pass no longer matches. Returns cases deleted.
func (s *Store) PruneClosedCases(cutoff string) (int64, error) {
	return s.pruneBatched("maintenance_cases", "status = 'closed' AND closed_at != '' AND closed_at < ?", cutoff)
}
