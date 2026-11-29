package maintenance

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitea.lan/matthew/fog/internal/build"
	"gitea.lan/matthew/fog/internal/downstream"
)

func TestFogItselfIsPatchedRebuiltOnTheNewReleaseAndSigned(t *testing.T) {
	ctx := context.Background()
	g := newGitFixture(t) // its origin stands in for fog's own repository
	g.git("tag", "v1.0.0")
	c := g.c
	c.Store.SetSetting(SettingFogRepo, g.origin)
	dir := t.TempDir()
	b := &build.Builder{DataDir: dir, Downstream: &downstream.Repos{Dir: filepath.Join(dir, "downstream")}}
	var built string
	self := &Self{Store: c.Store, Vault: c.Vault, Builder: b, Version: "v1.0.0", DataDir: dir,
		build: func(ctx context.Context, checkout, out, version string, log io.Writer) error {
			body, _ := os.ReadFile(filepath.Join(checkout, "app.py"))
			built = version + "|" + string(body)
			return os.WriteFile(filepath.Join(out, "fogd"), []byte(built), 0o755)
		}}
	if d := self.Drift(ctx); d.Note == "" || d.App != FogApp {
		t.Fatalf("before a fetch = %+v", d)
	}
	if err := self.Fetch(ctx); err != nil {
		t.Fatal(err)
	}
	app, spec := self.App(ctx)
	if app.DeployedCommit != g.git("rev-parse", "v1.0.0") {
		t.Fatalf("running = %s", app.DeployedCommit)
	}
	if self.LocalChanges() != "" {
		t.Fatal("an unpatched fog refuses releases")
	}
	if err := self.BuildAndInstall(ctx, false, "op", nil); err != ErrNoFogPatches {
		t.Fatalf("build with nothing to build: %v", err)
	}

	unlock := b.Downstream.Lock(fogComponent)
	stack, err := OpenStack(ctx, b, *app, spec)
	if err != nil {
		t.Fatal(err)
	}
	stack.Apply(ctx, "--- a/app.py\n+++ b/app.py\n@@ -1 +1 @@\n-a = 1\n+a = 1  # local\n", "Local fog fix", "")
	unlock()
	if !strings.Contains(self.LocalChanges(), "local patches") {
		t.Fatal("a patched fog takes releases as they are")
	}

	// A new release comes out; building "latest" moves the stack onto it.
	g.upstreamCommit("new.py", "n = 1\n", "release work")
	g.git("tag", "v1.1.0")
	self.Fetch(ctx)
	if d := self.Drift(ctx); d.IncomingCount != 1 || len(d.Patches) != 1 {
		t.Fatalf("drift = %+v", d)
	}
	if err := self.BuildAndInstall(ctx, true, "op", nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for self.Build().Running && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	st := self.Build()
	// No updater in a test: everything up to the install happened.
	if !strings.HasPrefix(st.Version, "v1.1.0+fog.") || !strings.Contains(st.Error, "no updater") {
		t.Fatalf("build = %+v", st)
	}
	if !strings.HasPrefix(built, st.Version+"|a = 1  # local") {
		t.Fatalf("built %q", built)
	}
	if stack.Base(ctx) != g.git("rev-parse", "v1.1.0") {
		t.Fatal("the stack isn't on the new release")
	}
	bin := filepath.Join(dir, "maintenance", "fog-build", "fogd")
	if err := self.verify(bin, st.Version); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(bin, []byte("tampered"), 0o755)
	if err := self.verify(bin, st.Version); err == nil {
		t.Fatal("a changed binary passed")
	}
}
