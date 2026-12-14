package pg

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"

	"gitea.lan/matthew/fog/internal/store/storetest"
	"gitea.lan/matthew/fog/internal/vault"
)

// The console signs in as the app's own role, on the database asked for,
// with the password fog keeps for it, and nowhere else: another app's
// database is refused by the server, and a database the app doesn't declare
// is refused before anything runs.
//
//	FOG_PG_INTEGRATION=1 go test ./internal/pg/ -run TestConsole -v
func TestConsole(t *testing.T) {
	m := startBarePG(t)
	dir := t.TempDir()
	st, err := storetest.Open(filepath.Join(dir, "fog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	vlt, err := vault.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	m.Store, m.Vault = st, vlt
	feed, err := st.CreateApp("feed")
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateApp("other-app")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := m.Console("feed", feed.ID, []string{"feed_production"}, ""); !errors.Is(err, ErrNoRole) {
		t.Fatalf("before provisioning: want ErrNoRole, got %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	dbs := []string{"feed_production", "feed_production_cache"}
	provisionLike(t, ctx, m, "feed", feed.ID, dbs)
	provisionLike(t, ctx, m, "other-app", other.ID, []string{"other_production"})

	out := runConsole(t, m, "feed", feed.ID, dbs, "", `SELECT 'who=' || current_user || '@' || current_database();`)
	if !strings.Contains(out, "who=feed@feed_production") {
		t.Fatalf("default database: want feed@feed_production, got:\n%s", out)
	}
	out = runConsole(t, m, "feed", feed.ID, dbs, "feed_production_cache", `SELECT 'who=' || current_user || '@' || current_database();`)
	if !strings.Contains(out, "who=feed@feed_production_cache") {
		t.Fatalf("second database: want feed@feed_production_cache, got:\n%s", out)
	}
	// The role is the app's: it can write its own database.
	out = runConsole(t, m, "feed", feed.ID, dbs, "", `CREATE TABLE t (id int); INSERT INTO t VALUES (7); SELECT 'sum=' || sum(id) FROM t;`)
	if !strings.Contains(out, "sum=7") {
		t.Fatalf("writing its own database: got:\n%s", out)
	}

	if _, err := m.Console("feed", feed.ID, dbs, "other_production"); err == nil {
		t.Fatal("a database the app doesn't declare must be refused")
	}
	// Even with the name smuggled into the declared list, the server refuses
	// the app's role on another app's database.
	out = runConsole(t, m, "feed", feed.ID, []string{"other_production"}, "", `SELECT 'who=' || current_user;`)
	if strings.Contains(out, "who=feed") || !strings.Contains(out, "permission denied") {
		t.Fatalf("another app's database must be refused by the server, got:\n%s", out)
	}
}

// provisionLike leaves an app's role and databases as Provision does —
// password minted into the vault under the key Provision uses, a LOGIN role
// with it, each database owned by the role and closed to PUBLIC — without
// Provision's compose bring-up, which a bare container can't take.
func provisionLike(t *testing.T, ctx context.Context, m *Manager, app string, id int64, dbs []string) {
	t.Helper()
	pw, err := m.vaultSecret(id, "_pg_password")
	if err != nil {
		t.Fatal(err)
	}
	role := RoleName(app)
	sql := fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD '%s';`, role, pw)
	for _, db := range dbs {
		sql += fmt.Sprintf(` CREATE DATABASE %s OWNER %s; REVOKE CONNECT ON DATABASE %s FROM PUBLIC; GRANT CONNECT ON DATABASE %s TO %s;`, db, role, db, db, role)
	}
	// One statement at a time: CREATE DATABASE can't run in the implicit
	// transaction a multi-statement string gets.
	for _, stmt := range strings.SplitAfter(sql, ";") {
		if strings.TrimSpace(stmt) == "" {
			continue
		}
		if _, err := m.psql(ctx, "postgres", stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
}

// runConsole runs one console session on a pty, the way the terminal page
// does, typing sql and \q, and returns everything it printed.
func runConsole(t *testing.T, m *Manager, app string, id int64, dbs []string, db, sql string) string {
	t.Helper()
	cmd, err := m.Console(app, id, dbs, db)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(cmd.Args, " "), mustPassword(t, m, id)) {
		t.Fatal("the role's password must not be on the command line")
	}
	tty, err := pty.Start(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer tty.Close()
	var buf bytes.Buffer
	done := make(chan struct{})
	go func() { io.Copy(&buf, tty); close(done) }()
	tty.Write([]byte("\\pset pager off\n" + sql + "\n\\q\n"))
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	select {
	case <-waited:
	case <-time.After(30 * time.Second):
		cmd.Process.Kill()
		t.Fatalf("console did not exit; output:\n%s", buf.String())
	}
	tty.Close()
	<-done
	return buf.String()
}

func mustPassword(t *testing.T, m *Manager, id int64) string {
	t.Helper()
	pw, err := vault.Secrets{Store: m.Store, Vault: m.Vault}.Get(id, "_pg_password")
	if err != nil {
		t.Fatal(err)
	}
	return pw
}
