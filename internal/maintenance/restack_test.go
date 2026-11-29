package maintenance

import (
	"context"
	"errors"
	"testing"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/vault"
)

func (g *gitFixture) engine() *apps.Engine {
	g.t.Helper()
	v := g.c.Vault.(*vault.Vault)
	// A public repo's key is empty: git needs none.
	if err := (vault.Secrets{Store: g.c.Store, Vault: v}).Put(g.app.ID, apps.SecretDeployKey, ""); err != nil {
		g.t.Fatal(err)
	}
	return &apps.Engine{Store: g.c.Store, Vault: v, Builder: g.b}
}

func TestRestackFollowsUpstreamOrRaisesTheConflict(t *testing.T) {
	ctx := context.Background()
	g := newGitFixture(t)
	e := g.engine()
	if res, err := Restack(ctx, e, g.app, g.spec, "op", true); res != nil || err != nil {
		t.Fatalf("an unpatched app restacked: %+v %v", res, err)
	}
	unlock := g.b.Downstream.Lock("fin")
	stack, _ := OpenStack(ctx, g.b, *g.app, g.spec)
	stack.Apply(ctx, "--- a/app.py\n+++ b/app.py\n@@ -1 +1 @@\n-a = 1\n+a = 2\n", "Local fix", "")
	unlock()

	head := g.upstreamCommit("other.py", "b = 1\n", "upstream moves")
	res, err := Restack(ctx, e, g.app, g.spec, "op", true)
	if err != nil || res == nil || res.Tip == "" || len(res.Kept) != 1 {
		t.Fatalf("restack = %+v, %v", res, err)
	}
	if stack.Base(ctx) != head {
		t.Fatal("the stack isn't on upstream's head")
	}

	g.upstreamCommit("app.py", "a = 3\n", "upstream changes the same line")
	res, err = Restack(ctx, e, g.app, g.spec, "op", true)
	if !errors.Is(err, ErrRestackConflict) || res == nil || res.Conflict == nil {
		t.Fatalf("conflict = %+v, %v", res, err)
	}
	notices, _ := g.c.Store.ActiveNotices()
	if len(notices) != 1 || notices[0].Kind != NoticeRestackConflict {
		t.Fatalf("notices = %+v", notices)
	}
	if d := Drift(ctx, g.b, *g.app, g.spec); d.Conflict == nil {
		t.Fatal("drift doesn't show the conflict")
	}
}
