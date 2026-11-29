package maintenance

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A change made as a mod keeps its intent beside the stack; when upstream
// rewrites the code under it, a port case re-makes it on the new version
// and the plan puts it in place of the old patch.
func TestAModIsPortedOntoANewUpstream(t *testing.T) {
	ctx := context.Background()
	g := newGitFixture(t)
	g.c.SaveProvider(ProviderUpdate{APIKey: ptr("sk-test")})
	e := g.engine()
	model := &scripted{replies: []string{
		toolUse("1", "ws_edit", `{"path":"app.py","old":"a = 1","new":"a = 1\nb = a * 2"}`),
		toolUse("2", "propose_patch", `{"subject":"Add b","body":"Doubles a.","mod":{"name":"doubler","intent":"Expose b, twice a, beside a.","tests":["test_b.py"]}}`),
	}}
	m := &Mechanic{Store: g.c.Store, Vault: g.c.Vault, Engine: e, DataDir: t.TempDir(), model: model,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	m.deploy = func(ctx context.Context, app, actor string) error { g.deploy(); return nil }

	c, err := m.Open(ctx, OpenCase{App: "fin", Kind: "change", Prompt: "add b"}, "op")
	if err != nil {
		t.Fatal(err)
	}
	c = waitFor(t, m, c.ID)
	plan, err := m.MakePlan(ctx, c.ID)
	if err != nil || plan.Mod != "doubler" {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	if err := m.Approve(ctx, c.ID, plan.Hash, "op"); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, m, c.ID, StatusWatching)
	stack := g.b.Downstream.Get("fin")
	mods := stack.Mods(ctx)
	if len(mods) != 1 || mods[0].Intent != "Expose b, twice a, beside a." || mods[0].Patches != 1 {
		t.Fatalf("mods = %+v", mods)
	}

	// Upstream rewrites the line the mod sits beside.
	onto := g.upstreamCommit("app.py", "a = 10  # upstream's\n", "upstream rewrites a")
	if _, err := Restack(ctx, e, g.app, g.spec, "op", true); !errors.Is(err, ErrRestackConflict) {
		t.Fatalf("restack = %v", err)
	}
	model.replies = []string{
		toolUse("3", "ws_edit", `{"path":"app.py","old":"a = 10  # upstream's","new":"a = 10  # upstream's\nb = a * 2"}`),
		toolUse("4", "propose_patch", `{"subject":"Add b","body":"Re-made on the new a."}`),
	}
	port, err := m.Open(ctx, OpenCase{App: "fin", Kind: "port", Source: "restack:fin:" + onto}, "op")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(firstText(t, g, port.ID), "Expose b, twice a") {
		t.Fatal("the port's brief doesn't carry the mod's intent")
	}
	port = waitFor(t, m, port.ID)
	if body, _ := os.ReadFile(filepath.Join(workspaceDir(m.DataDir, port.ID), "app.py")); !strings.Contains(string(body), "upstream's\nb = a * 2") {
		t.Fatalf("the port wasn't made on the new upstream: %q", body)
	}
	plan, err = m.MakePlan(ctx, port.ID)
	if err != nil || plan.Replaces == "" || plan.Onto != onto || plan.Mod != "doubler" {
		t.Fatalf("port plan = %+v, %v", plan, err)
	}
	if err := m.Approve(ctx, port.ID, plan.Hash, "op"); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, m, port.ID, StatusWatching)
	if stack.Base(ctx) != onto || stack.LastConflict() != nil {
		t.Fatal("the stack isn't on the new upstream")
	}
	patches, _ := stack.Patches(ctx)
	if len(patches) != 1 || patches[0].Mod != "doubler" {
		t.Fatalf("stack = %+v", patches)
	}
}

func firstText(t *testing.T, g *gitFixture, caseID int64) string {
	t.Helper()
	msgs, _ := g.c.Store.CaseMessages(caseID)
	if len(msgs) == 0 {
		t.Fatal("no messages")
	}
	return msgs[0].Content
}

func TestADetachedAppIsNoLongerBehind(t *testing.T) {
	ctx := context.Background()
	g := newGitFixture(t)
	unlock := g.b.Downstream.Lock("fin")
	stack, _ := OpenStack(ctx, g.b, *g.app, g.spec)
	stack.SetDetached(true)
	unlock()
	g.upstreamCommit("x.py", "x\n", "upstream moves")
	g.b.RefreshUpstream(ctx, "fin", g.origin, "main", "")
	d := Drift(ctx, g.b, *g.app, g.spec)
	if !d.Detached || d.IncomingCount != 1 {
		t.Fatalf("drift = %+v", d)
	}
}
