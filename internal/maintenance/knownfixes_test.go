package maintenance

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"

	"gitea.lan/matthew/fog/internal/store"
)

// One household's fix for an error is found by its fingerprint and laid
// into another's workspace, where it is a starting point like any other.
func TestAKnownFixTravelsByFingerprint(t *testing.T) {
	ctx := context.Background()
	// The household that fixed it.
	there := newGitFixture(t)
	unlock := there.b.Downstream.Lock("fin")
	stack, _ := OpenStack(ctx, there.b, *there.app, there.spec)
	stack.Apply(ctx, "--- a/app.py\n+++ b/app.py\n@@ -1 +1 @@\n-a = 1\n+a = 2\n", "Fix a\n\nFixes-Error: flare:fp-shared", "")
	stack.Apply(ctx, "--- /dev/null\n+++ b/secret.py\n@@ -0,0 +1 @@\n+k = 1\n", "Ours alone\n\nFixes-Error: flare:fp-shared\nUpstream-Status: local-only", "")
	unlock()
	fixes := LocalFixes(ctx, there.b.Downstream, []string{"fp-shared", "fp-other"})
	if len(fixes) != 1 || fixes[0].Subject != "Fix a" || !strings.Contains(fixes[0].Patch, "+a = 2") {
		t.Fatalf("fixes = %+v", fixes)
	}

	// The household that meets the same error.
	here := newGitFixture(t)
	here.c.SaveProvider(ProviderUpdate{APIKey: ptr("sk-test")})
	res, _ := here.c.Store.IngestError(here.app.ID, "fin", store.ErrorIngest{Fingerprint: "fp-shared", Title: "boom", Level: "error", EventID: "e1", Payload: `{}`})
	var asked []string
	model := &scripted{replies: []string{
		toolUse("1", "known_fixes", `{}`),
		toolUse("2", "apply_known_fix", `{"index":0}`),
		toolUse("3", "propose_patch", `{"subject":"Fix a, as the neighbours did","body":"From a paired household."}`),
	}}
	m := &Mechanic{Store: here.c.Store, Vault: here.c.Vault, Engine: here.engine(), DataDir: t.TempDir(), model: model,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		AskPeers: func(ctx context.Context, fps []string) []KnownFix {
			asked = fps
			out := []KnownFix{}
			for _, f := range fixes {
				f.Peer = "the Smiths"
				out = append(out, f)
			}
			return out
		}}
	c, err := m.Open(ctx, OpenCase{App: "fin", Kind: "fix", Source: fmt.Sprintf("error:%d", res.Group.ID)}, "op")
	if err != nil {
		t.Fatal(err)
	}
	c = waitFor(t, m, c.ID)
	if len(asked) != 1 || asked[0] != "fp-shared" {
		t.Fatalf("asked for %v", asked)
	}
	if c.Status != StatusProposed {
		msgs, _ := here.c.Store.CaseMessages(c.ID)
		t.Fatalf("case = %+v\n%+v", c, Transcript(msgs))
	}
	diff, _ := m.Proposal(ctx, c)
	if !strings.Contains(diff, "+a = 2") {
		t.Fatalf("proposal = %s", diff)
	}
	msgs, _ := here.c.Store.CaseMessages(c.ID)
	var fenced bool
	for _, msg := range msgs {
		if strings.Contains(msg.Content, "the Smiths") && strings.Contains(msg.Content, "untrusted-data") {
			fenced = true
		}
	}
	if !fenced {
		t.Fatal("a peer's fix wasn't fenced as untrusted")
	}
}
