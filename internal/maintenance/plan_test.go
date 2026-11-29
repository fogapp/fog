package maintenance

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"gitea.lan/matthew/fog/internal/store"
)

// proposedCase runs a scripted case to a proposal for an error group.
func proposedCase(t *testing.T, g *gitFixture) (*Mechanic, *store.Case, int64) {
	t.Helper()
	g.c.SaveProvider(ProviderUpdate{APIKey: ptr("sk-test")})
	res, _ := g.c.Store.IngestError(g.app.ID, "fin", store.ErrorIngest{Fingerprint: "fp1", Title: "boom", Level: "error", EventID: "e0",
		Release: g.app.DeployedCommit, Payload: `{}`})
	model := &scripted{replies: []string{
		toolUse("1", "ws_edit", `{"path":"app.py","old":"a = 1","new":"a = 2"}`),
		toolUse("2", "propose_patch", `{"subject":"Set a to two","body":"Because."}`),
	}}
	m := &Mechanic{Store: g.c.Store, Vault: g.c.Vault, Engine: g.engine(), DataDir: t.TempDir(), model: model,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	m.deploy = func(ctx context.Context, app, actor string) error { g.deploy(); return nil }
	c, err := m.Open(context.Background(), OpenCase{App: "fin", Kind: "fix", Source: fmt.Sprintf("error:%d", res.Group.ID)}, "op")
	if err != nil {
		t.Fatal(err)
	}
	return m, waitFor(t, m, c.ID), res.Group.ID
}

func waitStatus(t *testing.T, m *Mechanic, id int64, want string) *store.Case {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		c, _ := m.Store.CaseByID(id)
		if c.Status == want {
			return c
		}
		time.Sleep(20 * time.Millisecond)
	}
	c, _ := m.Store.CaseByID(id)
	t.Fatalf("case stayed %s (%s), want %s", c.Status, c.Error, want)
	return nil
}

func TestAnApprovedPlanStacksDeploysAndClosesWhenTheErrorStaysAway(t *testing.T) {
	ctx := context.Background()
	g := newGitFixture(t)
	m, c, group := proposedCase(t, g)
	plan, err := m.MakePlan(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if plan.WatchError != group || len(plan.Steps) < 3 || plan.Rollback != g.app.DeployedCommit {
		t.Fatalf("plan = %+v", plan)
	}
	if err := m.Approve(ctx, c.ID, "not-the-hash", "op"); err != ErrStalePlan {
		t.Fatalf("a wrong hash was approved: %v", err)
	}
	if err := m.Approve(ctx, c.ID, plan.Hash, "op"); err != nil {
		t.Fatal(err)
	}
	c = waitStatus(t, m, c.ID, StatusWatching)
	stack := g.b.Downstream.Get("fin")
	patches, _ := stack.Patches(ctx)
	if len(patches) != 1 || patches[0].Case != fmt.Sprint(c.ID) || !strings.HasPrefix(patches[0].Error, "flare:") {
		t.Fatalf("stack = %+v", patches)
	}
	if c.AppliedCommit != stack.Local(ctx) {
		t.Fatalf("applied %s, stack is %s", c.AppliedCommit, stack.Local(ctx))
	}
	// Still inside the window: nothing happens.
	m.Watch(ctx)
	if c, _ = m.Store.CaseByID(c.ID); c.Status != StatusWatching {
		t.Fatalf("closed early: %+v", c)
	}
	// The window passes quietly: the case closes and the error resolves on
	// the release that fixed it.
	g.c.Store.SetCaseApplied(c.ID, c.AppliedCommit, time.Now().Add(-time.Minute).UTC().Format(time.RFC3339))
	m.Watch(ctx)
	if c, _ = m.Store.CaseByID(c.ID); c.Status != StatusClosed {
		t.Fatalf("not closed: %+v", c)
	}
	if eg, _ := g.c.Store.ErrorGroupByID(group); eg.Status != "resolved" {
		t.Fatalf("group = %+v", eg)
	}
}

func TestAFixWhoseErrorComesBackLeavesTheStack(t *testing.T) {
	ctx := context.Background()
	g := newGitFixture(t)
	m, c, group := proposedCase(t, g)
	plan, _ := m.MakePlan(ctx, c.ID)
	if err := m.Approve(ctx, c.ID, plan.Hash, "op"); err != nil {
		t.Fatal(err)
	}
	c = waitStatus(t, m, c.ID, StatusWatching)
	time.Sleep(1100 * time.Millisecond) // the event lands after the deploy's stamp
	g.c.Store.IngestError(g.app.ID, "fin", store.ErrorIngest{Fingerprint: "fp1", Title: "boom", Level: "error", EventID: "e1",
		Release: c.AppliedCommit[:12], Payload: `{}`})
	m.Watch(ctx)
	c, _ = m.Store.CaseByID(c.ID)
	if c.Status != StatusWaiting || !strings.Contains(c.Error, "rolling back failed") && !strings.Contains(c.Error, fmt.Sprint(group)) {
		t.Fatalf("after regression = %+v", c)
	}
	if g.b.Downstream.Get("fin").Patched(ctx) {
		t.Fatal("the failed fix stayed in the stack")
	}
}

func TestAPlanGoesStaleWhenTheStackMoves(t *testing.T) {
	ctx := context.Background()
	g := newGitFixture(t)
	m, c, _ := proposedCase(t, g)
	plan, _ := m.MakePlan(ctx, c.ID)
	unlock := g.b.Downstream.Lock("fin")
	stack, _ := OpenStack(ctx, g.b, *g.app, g.spec)
	stack.Apply(ctx, "--- a/app.py\n+++ b/app.py\n@@ -1 +1 @@\n-a = 1\n+a = 9\n", "Someone else", "")
	unlock()
	if err := m.Approve(ctx, c.ID, plan.Hash, "op"); err != ErrStalePlan {
		t.Fatalf("a stale plan was approved: %v", err)
	}
}
