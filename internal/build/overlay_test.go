package build

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gitea.lan/matthew/fog/internal/downstream"
)

// An app with local patches builds its stack, not the branch head — and
// keeps doing so across rebuilds, because the stack lives outside the
// checkout a build resets. Rolling back to a stack built before still finds
// it after the stack has moved on.
func TestFetchBuildsTheLocalStack(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	origin := filepath.Join(t.TempDir(), "origin")
	os.MkdirAll(origin, 0o755)
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = origin
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "--initial-branch=main", ".")
	os.WriteFile(filepath.Join(origin, "f"), []byte("upstream\n"), 0o644)
	git("add", "-A")
	git("commit", "-m", "one")

	dir := t.TempDir()
	b := &Builder{DataDir: dir, Downstream: &downstream.Repos{Dir: filepath.Join(dir, "downstream")}}
	ctx := t.Context()
	head, err := b.Fetch(ctx, "app", origin, "main", "", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	d, err := b.Downstream.Create(ctx, "app", b.CheckoutDir("app"), head)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Apply(ctx, "--- a/f\n+++ b/f\n@@ -1 +1 @@\n-upstream\n+patched\n", "Patch f", ""); err != nil {
		t.Fatal(err)
	}
	stack := d.Local(ctx)

	for range 2 {
		got, err := b.Fetch(ctx, "app", origin, "main", "", io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		if got != stack {
			t.Fatalf("built %s, want the stack %s", got, stack)
		}
		if body, _ := os.ReadFile(filepath.Join(b.CheckoutDir("app"), "f")); string(body) != "patched\n" {
			t.Fatalf("working tree holds %q", body)
		}
	}

	// The stack moves on; the one built before can still be rebuilt.
	if _, err := d.Apply(ctx, "--- a/f\n+++ b/f\n@@ -1 +1 @@\n-patched\n+patched twice\n", "Again", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Fetch(ctx, "app", origin, "main", "", io.Discard); err != nil {
		t.Fatal(err)
	}
	got, err := b.FetchCommit(ctx, "app", origin, "main", stack, "", io.Discard)
	if err != nil || got != stack {
		t.Fatalf("rollback to the earlier stack: %s, %v", got, err)
	}

	// Upstream's new commits reach the downstream repository with a refresh,
	// without anything checked out changing.
	os.WriteFile(filepath.Join(origin, "g"), []byte("new\n"), 0o644)
	git("add", "-A")
	git("commit", "-m", "two")
	if err := b.RefreshUpstream(ctx, "app", origin, "main", ""); err != nil {
		t.Fatal(err)
	}
	if d.Upstream(ctx, "main") != git("rev-parse", "HEAD") {
		t.Fatal("the refresh didn't reach the downstream repository")
	}
	if body, _ := os.ReadFile(filepath.Join(b.CheckoutDir("app"), "f")); string(body) != "patched\n" {
		t.Fatalf("a refresh changed the checkout: %q", body)
	}

	if err := b.Remove("app"); err != nil {
		t.Fatal(err)
	}
	if b.Downstream.Get("app") != nil {
		t.Fatal("a removed app kept its downstream repository in place")
	}
}
