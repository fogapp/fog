package maintenance

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/build"
	"gitea.lan/matthew/fog/internal/downstream"
	"gitea.lan/matthew/fog/internal/store"
)

// gitFixture is an upstream repository and a builder that has built it once,
// for an app named "fin" the store says runs that build.
type gitFixture struct {
	t      *testing.T
	origin string
	b      *build.Builder
	c      Config
	app    *store.App
	spec   *apps.AppSpec
}

func (g *gitFixture) git(args ...string) string {
	g.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = g.origin
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Up", "GIT_AUTHOR_EMAIL=up@x", "GIT_COMMITTER_NAME=Up", "GIT_COMMITTER_EMAIL=up@x",
		"GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		g.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (g *gitFixture) upstreamCommit(file, body, msg string) string {
	g.t.Helper()
	os.WriteFile(filepath.Join(g.origin, file), []byte(body), 0o644)
	g.git("add", "-A")
	g.git("commit", "-q", "-m", msg)
	return g.git("rev-parse", "HEAD")
}

// deploy builds the app the way a deploy fetches it and records the commit.
func (g *gitFixture) deploy() string {
	g.t.Helper()
	sha, err := g.b.Fetch(context.Background(), "fin", g.origin, "main", "", io.Discard)
	if err != nil {
		g.t.Fatal(err)
	}
	if err := g.c.Store.SetAppDeployedCommit(g.app.ID, sha); err != nil {
		g.t.Fatal(err)
	}
	g.app, _ = g.c.Store.AppByName("fin")
	return sha
}

func newGitFixture(t *testing.T) *gitFixture {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	c := testConfig(t)
	dir := t.TempDir()
	g := &gitFixture{t: t, origin: filepath.Join(dir, "origin"), c: c,
		b: &build.Builder{DataDir: dir, Downstream: &downstream.Repos{Dir: filepath.Join(dir, "downstream")}}}
	os.MkdirAll(g.origin, 0o755)
	g.git("init", "-q", "--initial-branch=main", ".")
	g.upstreamCommit("app.py", "a = 1\n", "first")
	app, err := c.Store.CreateApp("fin")
	if err != nil {
		t.Fatal(err)
	}
	g.app = app
	g.spec = &apps.AppSpec{Source: apps.Source{Type: "git", Repo: g.origin}, UpdatePolicy: "notify"}
	raw, _ := json.Marshal(g.spec)
	if _, err := c.Store.CreateRevision(app.ID, string(raw), "test", "op"); err != nil {
		t.Fatal(err)
	}
	g.deploy()
	return g
}

func TestDriftShowsBothDirections(t *testing.T) {
	ctx := context.Background()
	g := newGitFixture(t)
	d := Drift(ctx, g.b, *g.app, g.spec)
	if d.IncomingCount != 0 || len(d.Patches) != 0 || d.Pending || d.Base != g.app.DeployedCommit {
		t.Fatalf("fresh drift = %+v", d)
	}

	unlock := g.b.Downstream.Lock("fin")
	stack, err := OpenStack(ctx, g.b, *g.app, g.spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stack.Apply(ctx, "--- a/app.py\n+++ b/app.py\n@@ -1 +1 @@\n-a = 1\n+a = 2\n", "Local fix", ""); err != nil {
		t.Fatal(err)
	}
	unlock()
	d = Drift(ctx, g.b, *g.app, g.spec)
	if len(d.Patches) != 1 || !d.Pending {
		t.Fatalf("after a patch = %+v", d)
	}
	built := g.deploy()
	if built != stack.Local(ctx) {
		t.Fatalf("deploy built %s, not the stack", built)
	}

	g.upstreamCommit("other.py", "b = 1\n", "upstream moves")
	key := ""
	if err := g.b.RefreshUpstream(ctx, "fin", g.origin, "main", key); err != nil {
		t.Fatal(err)
	}
	d = Drift(ctx, g.b, *g.app, g.spec)
	if d.IncomingCount != 1 || d.Incoming[0].Subject != "upstream moves" || d.Pending || len(d.Patches) != 1 {
		t.Fatalf("after upstream moved = %+v", d)
	}
}

func TestPatchesNeedAGitAppThatHasDeployed(t *testing.T) {
	ctx := context.Background()
	g := newGitFixture(t)
	img := &apps.AppSpec{Source: apps.Source{Type: "image", Image: "x"}}
	if _, err := OpenStack(ctx, g.b, *g.app, img); err != ErrNotGit {
		t.Fatalf("image app: %v", err)
	}
	never := *g.app
	never.DeployedCommit = ""
	if _, err := OpenStack(ctx, g.b, never, g.spec); err == nil {
		t.Fatal("an app that never deployed got a stack")
	}
}

// An emptied stack follows the app forward: a patch made after a newer
// upstream deploy goes on top of what runs, not on the commit the first
// patch was made against.
func TestAnEmptyStackFollowsTheDeployedCommit(t *testing.T) {
	ctx := context.Background()
	g := newGitFixture(t)
	stack, err := OpenStack(ctx, g.b, *g.app, g.spec)
	if err != nil {
		t.Fatal(err)
	}
	g.upstreamCommit("other.py", "b = 1\n", "upstream moves")
	newer := g.deploy()
	stack, err = OpenStack(ctx, g.b, *g.app, g.spec)
	if err != nil {
		t.Fatal(err)
	}
	if stack.Base(ctx) != newer {
		t.Fatalf("base %s, want the deployed %s", stack.Base(ctx), newer)
	}
}
