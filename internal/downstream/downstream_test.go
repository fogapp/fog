package downstream

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fixture is an upstream repository, the build checkout cloned from it, and
// the downstream repos directory — the three places a patched app's code is.
type fixture struct {
	t        *testing.T
	upstream string
	checkout string
	repos    *Repos
}

func sh(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=Upstream", "-c", "user.email=up@example.com", "-c", "init.defaultBranch=main"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	f := &fixture{t: t, upstream: filepath.Join(dir, "up"), checkout: filepath.Join(dir, "checkout"),
		repos: &Repos{Dir: filepath.Join(dir, "downstream")}}
	os.MkdirAll(f.upstream, 0o755)
	sh(t, f.upstream, "init", "--quiet")
	f.commit("app.txt", "one\ntwo\nthree\n4\n5\n6\n7\n8\n9\nten\n", "first")
	sh(t, dir, "clone", "--quiet", f.upstream, f.checkout)
	return f
}

// commit writes a file upstream and commits it, returning the sha.
func (f *fixture) commit(name, body, msg string) string {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.upstream, name), []byte(body), 0o644); err != nil {
		f.t.Fatal(err)
	}
	sh(f.t, f.upstream, "add", name)
	sh(f.t, f.upstream, "commit", "--quiet", "-m", msg)
	return sh(f.t, f.upstream, "rev-parse", "HEAD")
}

// pull brings the checkout up to upstream, the way a build fetch does.
func (f *fixture) pull() { sh(f.t, f.checkout, "fetch", "--quiet", "origin") }

func (f *fixture) head() string { return sh(f.t, f.checkout, "rev-parse", "origin/main") }

// mbox is a format-patch of one change made on top of base.
func (f *fixture) mbox(base, name, body, msg string) string {
	f.t.Helper()
	dir := filepath.Join(f.t.TempDir(), "w")
	sh(f.t, filepath.Dir(dir), "clone", "--quiet", f.upstream, dir)
	sh(f.t, dir, "checkout", "--quiet", base)
	os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644)
	sh(f.t, dir, "add", name)
	sh(f.t, dir, "commit", "--quiet", "-m", msg)
	return sh(f.t, dir, "format-patch", "--stdout", "-1", "HEAD") + "\n"
}

func TestAPatchStackIsKeptWithItsUpstreamStatus(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	base := f.head()
	r, err := f.repos.Create(ctx, "fin", f.checkout, base)
	if err != nil {
		t.Fatal(err)
	}
	if r.Patched(ctx) || f.repos.Get("fin") == nil || f.repos.Get("other") != nil {
		t.Fatal("a new repository has an empty stack")
	}

	added, err := r.Apply(ctx, f.mbox(base, "app.txt", "one\nTWO\nthree\n4\n5\n6\n7\n8\n9\nten\n", "Shout two\n\nFixes-Error: flare:abc"), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(added) != 1 || added[0].Subject != "Shout two" || added[0].Author != "Upstream" || added[0].Error != "flare:abc" || added[0].Status != StatusLocal {
		t.Fatalf("added = %+v", added)
	}
	if _, err := r.Apply(ctx, "--- a/app.txt\n+++ b/app.txt\n@@ -10 +10 @@\n-ten\n+TEN\n", "Shout ten", "Op <op@home>"); err != nil {
		t.Fatal(err)
	}
	patches, _ := r.Patches(ctx)
	if len(patches) != 2 || patches[1].Author != "Op" || !r.Patched(ctx) {
		t.Fatalf("patches = %+v", patches)
	}

	if err := r.SetStatus(ctx, patches[0].SHA, "proposed https://git.example/up/pulls/7"); err != nil {
		t.Fatal(err)
	}
	patches, _ = r.Patches(ctx)
	if patches[0].Status != StatusProposed || patches[0].Detail != "https://git.example/up/pulls/7" || patches[0].Error != "flare:abc" {
		t.Fatalf("after status = %+v", patches[0])
	}
	if patches[1].Subject != "Shout ten" {
		t.Fatalf("the patch above was lost: %+v", patches)
	}
	if err := r.SetStatus(ctx, patches[0].SHA, "maybe"); err == nil {
		t.Fatal("an unknown status was taken")
	}

	mail, err := r.FormatPatch(ctx, patches[0].SHA)
	if err != nil || !strings.Contains(mail, "Upstream-Status: proposed") || !strings.HasPrefix(mail, "From ") {
		t.Fatalf("format-patch = %q, %v", mail, err)
	}
	if _, err := r.FormatPatch(ctx, base); err == nil {
		t.Fatal("an upstream commit was offered as a patch")
	}

	if err := r.Drop(ctx, patches[0].SHA); err != nil {
		t.Fatal(err)
	}
	patches, _ = r.Patches(ctx)
	if len(patches) != 1 || patches[0].Subject != "Shout ten" {
		t.Fatalf("after drop = %+v", patches)
	}
	diff, err := r.Show(ctx, patches[0].SHA)
	if err != nil || !strings.Contains(diff, "+TEN") {
		t.Fatalf("show = %q, %v", diff, err)
	}
}

func TestAPatchThatDoesNotApplyChangesNothing(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	base := f.head()
	r, err := f.repos.Create(ctx, "fin", f.checkout, base)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Apply(ctx, "--- a/nope.txt\n+++ b/nope.txt\n@@ -1 +1 @@\n-x\n+y\n", "Nope", ""); err == nil {
		t.Fatal("a diff against a missing file applied")
	}
	if r.Patched(ctx) || r.Local(ctx) != base {
		t.Fatal("a failed apply moved the stack")
	}
	if _, err := r.Apply(ctx, "From 123\nnot a patch", "", ""); err == nil {
		t.Fatal("garbage applied")
	}
}

func TestIncomingIsReadFromWhatTheCheckoutFetched(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	base := f.head()
	r, _ := f.repos.Create(ctx, "fin", f.checkout, base)
	f.commit("other.txt", "x\n", "upstream one")
	f.commit("other.txt", "y\n", "upstream two")
	f.pull()
	if err := r.FetchFrom(ctx, f.checkout); err != nil {
		t.Fatal(err)
	}
	up := r.Upstream(ctx, "main")
	if up != f.head() {
		t.Fatalf("upstream = %q", up)
	}
	in, err := Log(ctx, r.Path(), r.Base(ctx), up, 50)
	if err != nil || len(in) != 2 || in[0].Subject != "upstream two" {
		t.Fatalf("incoming = %+v, %v", in, err)
	}
	if n := Count(ctx, f.checkout, base, f.head()); n != 2 {
		t.Fatalf("count = %d", n)
	}
}

func TestRetireKeepsTheWorkButFreesTheName(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	if _, err := f.repos.Create(ctx, "fin", f.checkout, f.head()); err != nil {
		t.Fatal(err)
	}
	if err := f.repos.Retire("fin"); err != nil {
		t.Fatal(err)
	}
	if f.repos.Get("fin") != nil {
		t.Fatal("still there")
	}
	kept, _ := filepath.Glob(filepath.Join(f.repos.Dir, ".retired", "fin-*.git"))
	if len(kept) != 1 {
		t.Fatalf("retired = %v", kept)
	}
	if err := f.repos.Retire("never"); err != nil {
		t.Fatal(err)
	}
}

func TestRestackKeepsWhatAppliesDropsWhatUpstreamTookAndStopsOnAConflict(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	base := f.head()
	r, _ := f.repos.Create(ctx, "fin", f.checkout, base)
	lines := "one\ntwo\nthree\n4\n5\n6\n7\n8\n9\nten\n"
	if _, err := r.Apply(ctx, f.mbox(base, "app.txt", strings.Replace(lines, "one", "ONE", 1), "Upper one"), "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Apply(ctx, "--- a/app.txt\n+++ b/app.txt\n@@ -10 +10 @@\n-ten\n+TEN\n", "Upper ten", ""); err != nil {
		t.Fatal(err)
	}

	// Upstream takes the first patch as it is, and adds a file of its own.
	f.commit("app.txt", strings.Replace(lines, "one", "ONE", 1), "Upper one")
	onto := f.commit("new.txt", "x\n", "unrelated")
	f.pull()
	r.FetchFrom(ctx, f.checkout)

	dry, err := r.Restack(ctx, onto, false)
	if err != nil || dry.Conflict != nil || len(dry.Kept) != 1 || len(dry.Upstreamed) != 1 || dry.Upstreamed[0].Subject != "Upper one" {
		t.Fatalf("dry run = %+v, %v", dry, err)
	}
	if r.Base(ctx) != base {
		t.Fatal("a dry run moved the stack")
	}
	res, err := r.Restack(ctx, onto, true)
	if err != nil || res.Tip == "" {
		t.Fatalf("restack = %+v, %v", res, err)
	}
	if r.Base(ctx) != onto || r.Local(ctx) != res.Tip {
		t.Fatal("the stack didn't move")
	}
	patches, _ := r.Patches(ctx)
	if len(patches) != 1 || patches[0].Subject != "Upper ten" {
		t.Fatalf("after restack = %+v", patches)
	}

	// Upstream now changes the line the remaining patch changes.
	conflicting := f.commit("app.txt", strings.Replace(strings.Replace(lines, "one", "ONE", 1), "ten", "Ten!", 1), "Ten differently")
	f.pull()
	r.FetchFrom(ctx, f.checkout)
	before := r.Local(ctx)
	res, err = r.Restack(ctx, conflicting, true)
	if err != nil || res.Conflict == nil || res.Conflict.Subject != "Upper ten" || res.Conflict.Files[0] != "app.txt" {
		t.Fatalf("conflict = %+v, %v", res, err)
	}
	if r.Local(ctx) != before || r.Base(ctx) != onto {
		t.Fatal("a conflicted restack changed the stack")
	}
	if c := r.LastConflict(); c == nil || c.Onto != conflicting {
		t.Fatalf("last conflict = %+v", c)
	}
	// Dropping the patch in the way lets the restack through and clears it.
	r.Drop(ctx, patches[0].SHA)
	if res, err := r.Restack(ctx, conflicting, true); err != nil || res.Conflict != nil {
		t.Fatalf("after dropping: %+v, %v", res, err)
	}
	if r.LastConflict() != nil || r.Patched(ctx) {
		t.Fatal("the conflict record outlived the restack")
	}
}
