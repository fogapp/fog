package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"gitea.lan/matthew/fog/internal/auth"
	"gitea.lan/matthew/fog/internal/config"
	"gitea.lan/matthew/fog/internal/server"
	"gitea.lan/matthew/fog/internal/store"
)

// A server no browser has opened gets its first admin token from its own
// shell: `fogd token create` prints the token alone on stdout, keeps only
// its digest, and works beside a daemon holding the same database.
func TestTokenCommandMintsListsAndRevokes(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FOG_DATA_DIR", dir)
	st, err := store.Open(config.FromEnv().DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close() // the daemon's own handle, held throughout

	var out, errb bytes.Buffer
	if code, done := command([]string{"token", "create", "--name", "ci", "--scope", "read"}, &out, &errb); !done || code != 0 {
		t.Fatalf("create: code=%d err=%q", code, errb.String())
	}
	token := strings.TrimSpace(out.String())
	if !strings.HasPrefix(token, server.AdminTokenPrefix) || strings.Contains(errb.String(), token) {
		t.Fatalf("stdout = %q, stderr = %q", out.String(), errb.String())
	}
	tok, err := st.AdminTokenByDigest(auth.DigestToken(token))
	if err != nil || tok.Name != "ci" || tok.CanWrite() {
		t.Fatalf("the daemon's view of the token: %+v, %v", tok, err)
	}

	errb.Reset()
	if code, _ := command([]string{"token", "create", "--name", "ci"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "already exists") {
		t.Errorf("a second ci: code=%d err=%q", code, errb.String())
	}
	if code, _ := command([]string{"token", "create", "--name", "x", "--scope", "root"}, &out, &errb); code != 1 {
		t.Errorf("an unknown scope: code=%d", code)
	}

	out.Reset()
	if code, _ := command([]string{"token", "list"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "ci\tread") {
		t.Errorf("list: code=%d out=%q", code, out.String())
	}
	if code, _ := command([]string{"token", "revoke", "ci"}, &out, &errb); code != 0 {
		t.Fatalf("revoke: code=%d err=%q", code, errb.String())
	}
	if _, err := st.AdminTokenByDigest(auth.DigestToken(token)); err == nil {
		t.Error("the revoked token still resolves")
	}
}

// The command never creates or migrates a database: with none where fogd
// keeps its own, it says so and leaves nothing behind.
func TestTokenCommandNeedsAnExistingDatabase(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FOG_DATA_DIR", dir)
	var out, errb bytes.Buffer
	if code, _ := command([]string{"token", "create", "--name", "ci"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "no fog database") {
		t.Fatalf("code=%d err=%q", code, errb.String())
	}
	if m, _ := filepath.Glob(filepath.Join(dir, "*")); len(m) != 0 {
		t.Errorf("left behind: %v", m)
	}
}
