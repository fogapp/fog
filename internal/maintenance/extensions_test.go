package maintenance

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
)

func TestPatchesInsideTheSeamAreExtensions(t *testing.T) {
	ctx := context.Background()
	g := newGitFixture(t)
	g.upstreamCommit("fog.yaml", "extensions:\n  contract: fog-extensions/1\n  dir: plugins\n  about: every .py file in plugins/ is imported at boot\n", "declare a seam")
	g.deploy()
	unlock := g.b.Downstream.Lock("fin")
	stack, err := OpenStack(ctx, g.b, *g.app, g.spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stack.Apply(ctx, "--- /dev/null\n+++ b/plugins/tag.py\n@@ -0,0 +1 @@\n+TAG = 1\n", "Tag transfers", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := stack.Apply(ctx, "--- a/app.py\n+++ b/app.py\n@@ -1 +1 @@\n-a = 1\n+a = 2\n", "Edit the app", ""); err != nil {
		t.Fatal(err)
	}
	unlock()
	d := Drift(ctx, g.b, *g.app, g.spec)
	if d.Extensions == nil || d.Extensions.DirPrefix() != "plugins/" {
		t.Fatalf("extensions = %+v", d.Extensions)
	}
	if !d.Patches[0].Extension || d.Patches[1].Extension {
		t.Fatalf("patches = %+v", d.Patches)
	}

	// A change case is told about the seam.
	g.c.SaveProvider(ProviderUpdate{APIKey: ptr("sk-test")})
	m := &Mechanic{Store: g.c.Store, Vault: g.c.Vault, Engine: g.engine(), DataDir: t.TempDir(),
		model: &scripted{replies: []string{reply("ok")}}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	c, err := m.Open(ctx, OpenCase{App: "fin", Kind: "change", Prompt: "tag transfers"}, "op")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, c.ID)
	if brief := firstText(t, g, c.ID); !strings.Contains(brief, "plugins/") || !strings.Contains(brief, "imported at boot") {
		t.Fatalf("brief = %s", brief)
	}
}
