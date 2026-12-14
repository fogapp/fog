package pg

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"

	"gitea.lan/matthew/fog/internal/store"
	"gitea.lan/matthew/fog/internal/vault"
)

// ErrNoRole is Console's answer for an app fog has not provisioned yet: no
// role password was ever minted, so there is no role to sign in as.
var ErrNoRole = errors.New("this app has no database role yet: deploy it once and fog creates one")

// Console returns the command that opens an interactive psql on one of an
// app's databases, signed in as the app's own role with its own password:
// what it sees, may change and is limited to is exactly what the app is.
// It runs in fog's cluster container, which always has psql, rather than
// the app's, which often has no client at all.
//
// databases is what the app's spec declares; db must be one of them (empty
// is the first), so the console cannot be pointed at another app's data.
//
// The password goes to docker through the command's environment and is
// named, not valued, on its command line (-e PGPASSWORD): argv is visible in
// `ps` on the host and in the container for the whole session. It reaches
// the server over TCP on 127.0.0.1, so it is checked exactly as the app's
// is, whatever the cluster's local-socket rules say.
func (m *Manager) Console(appName string, appID int64, databases []string, db string) (*exec.Cmd, error) {
	if len(databases) == 0 {
		return nil, fmt.Errorf("app %s declares no databases", appName)
	}
	if db == "" {
		db = databases[0]
	}
	if !slices.Contains(databases, db) {
		return nil, fmt.Errorf("database %s is not one app %s declares", db, appName)
	}
	role := RoleName(appName)
	if !pgIdent(role) || !pgIdent(db) {
		return nil, fmt.Errorf("invalid role or database name %q/%q", role, db)
	}
	// Read, never mint: minting here would hand back a password Postgres
	// has never heard of, and the next Provision would rotate the role.
	pw, err := vault.Secrets{Store: m.Store, Vault: m.Vault}.Get(appID, "_pg_password")
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrNoRole
	}
	if err != nil {
		return nil, fmt.Errorf("reading the app's database password: %w", err)
	}
	cmd := exec.Command("docker", "exec", "-it",
		"-e", "PGPASSWORD",
		// The session's statements would otherwise be saved in the cluster
		// container's /root/.psql_history, beside every other app's data.
		// Up-arrow history within the session still works.
		"-e", "PSQL_HISTORY=/dev/null",
		// Names the session in pg_stat_activity, apart from the app's own.
		"-e", "PGAPPNAME=fog console",
		m.ctr(), "psql", "-h", "127.0.0.1", "-U", role, "-d", db)
	cmd.Env = append(os.Environ(), "PGPASSWORD="+pw)
	return cmd, nil
}
