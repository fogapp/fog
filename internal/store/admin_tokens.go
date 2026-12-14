// Admin tokens: named credentials for driving fog from outside a browser
// (docs/admin-contract.md). Kept as MCP tokens are: a digest only, looked up
// by digest, one per client so each can be revoked alone and the audit log
// can say which one acted.
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"time"
)

// The scopes an admin token is minted with.
const (
	// AdminScopeRead reads /admin/v1 and may ask what an apply would do.
	AdminScopeRead = "read"
	// AdminScopeWrite may also change things.
	AdminScopeWrite = "write"
)

type AdminToken struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Scope string `json:"scope" ts:"\"read\" | \"write\""`
	// RFC3339. LastUsedAt is empty until the token authenticates a request,
	// and lags by up to lastSeenThrottle after that.
	CreatedAt  string `json:"createdAt"`
	LastUsedAt string `json:"lastUsedAt,omitempty"`
}

// CanWrite reports whether the token may change anything.
func (t *AdminToken) CanWrite() bool { return t.Scope == AdminScopeWrite }

// CreateAdminToken records a new named token. A name already in use is
// ErrNameTaken.
func (s *Store) CreateAdminToken(name, digest, scope string) (*AdminToken, error) {
	createdAt := now()
	var id int64
	err := s.withTx(func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM admin_tokens WHERE name = ?`, name).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return ErrNameTaken
		}
		res, err := tx.Exec(`INSERT INTO admin_tokens (name, digest, scope, created_at) VALUES (?, ?, ?, ?)`,
			name, digest, scope, createdAt)
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		return err
	})
	if err != nil {
		return nil, err
	}
	return &AdminToken{ID: id, Name: name, Scope: scope, CreatedAt: createdAt}, nil
}

func (s *Store) ListAdminTokens() ([]AdminToken, error) {
	return orEmpty(queryAll(s.db, scanAdminToken, `SELECT `+adminTokenCols+` FROM admin_tokens ORDER BY created_at, id`))
}

const adminTokenCols = `id, name, scope, created_at, COALESCE(last_used_at, '')`

func scanAdminToken(sc scanner) (AdminToken, error) {
	var t AdminToken
	err := sc.Scan(&t.ID, &t.Name, &t.Scope, &t.CreatedAt, &t.LastUsedAt)
	return t, err
}

// AdminTokenByDigest resolves a presented token and records that it was
// used, at most once per lastSeenThrottle (MCPTokenByDigest says why).
func (s *Store) AdminTokenByDigest(digest string) (*AdminToken, error) {
	t, err := ptr(queryOne(s.rdb, scanAdminToken, `SELECT `+adminTokenCols+` FROM admin_tokens WHERE digest = ?`, digest))
	if err != nil {
		return nil, err
	}
	at, perr := time.Parse(time.RFC3339, t.LastUsedAt)
	if perr == nil && time.Since(at) < lastSeenThrottle {
		return t, nil
	}
	used := now()
	if _, err := s.db.Exec(`UPDATE admin_tokens SET last_used_at = ? WHERE id = ?`, used, t.ID); err == nil {
		t.LastUsedAt = used
	}
	return t, nil
}

// AdminTokenByID fetches one token without touching last_used_at.
func (s *Store) AdminTokenByID(id int64) (*AdminToken, error) {
	return ptr(queryOne(s.db, scanAdminToken, `SELECT `+adminTokenCols+` FROM admin_tokens WHERE id = ?`, id))
}

func (s *Store) DeleteAdminToken(id int64) error {
	res, err := s.db.Exec(`DELETE FROM admin_tokens WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// OpenBeside opens the database of a fogd that may be running, for one short
// write from fogd's own command line (`fogd token create`). Unlike Open it
// creates nothing and migrates nothing: a command of one release must never
// change the schema under the daemon of another. A database with no
// admin_tokens table belongs to a fogd older than the command, and is
// refused.
func OpenBeside(path string) (*Store, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("no fog database at %s: %w", path, err)
	}
	open := func(pragmas string) (*sql.DB, error) {
		return sql.Open("sqlite", fmt.Sprintf("file:%s?_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)%s", sqliteURIPath(path), pragmas))
	}
	db, err := open("")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'admin_tokens'`).Scan(&n); err != nil || n == 0 {
		db.Close()
		if err == nil {
			err = errors.New("this database is from a fog without admin tokens: update and restart fogd first")
		}
		return nil, err
	}
	rdb, err := open("&_pragma=query_only(1)")
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db, rdb: rdb, path: path}, nil
}
