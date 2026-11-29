package maintenance

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/build"
	"gitea.lan/matthew/fog/internal/downstream"
	"gitea.lan/matthew/fog/internal/store"
	"gitea.lan/matthew/fog/internal/vault"
)

// sealedFixture is the case this exists for: fit is sealed and reaches ntfy,
// and ntfy isn't a sealed peer, so the wire is refused and the issues sweep
// says so.
type sealedFixture struct {
	t       *testing.T
	m       *Mechanic
	fit     *store.App
	ntfy    *store.App
	mu      sync.Mutex
	health  map[string]AppHealth
	deploys []string
}

func newSealedFixture(t *testing.T) *sealedFixture {
	t.Helper()
	c := testConfig(t)
	dir := t.TempDir()
	f := &sealedFixture{t: t, health: map[string]AppHealth{}}
	mk := func(name string, spec apps.AppSpec) *store.App {
		a, err := c.Store.CreateApp(name)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(spec)
		r, err := c.Store.CreateRevision(a.ID, string(raw), "test", "op")
		if err != nil {
			t.Fatal(err)
		}
		c.Store.SetAppCurrentRev(a.ID, r.Rev)
		c.Store.SetAppDesiredState(a.ID, "running")
		c.Store.RecordAppVersion(a.ID, "image", "sha256:"+name, spec.Source.Image, r.Rev, "op", 0)
		a, _ = c.Store.AppByName(name)
		f.health[name] = AppHealth{State: "running", Healthy: boolp(true)}
		return a
	}
	f.ntfy = mk("ntfy", apps.AppSpec{Source: apps.Source{Type: "image", Image: "binwiederhier/ntfy:v2"},
		Env: map[string]string{"NTFY_BASE_URL": "http://ntfy"}, Routes: []apps.Route{{Port: 80}}})
	f.fit = mk("fit", apps.AppSpec{Source: apps.Source{Type: "image", Image: "fit:1"}, Network: "sealed",
		Env: map[string]string{"NTFY_URL": "http://ntfy"}, Reach: []string{"ntfy"}})
	c.Store.SyncIssues("sealed-wire-refused", []int64{f.fit.ID}, []store.IssueFinding{{Kind: "sealed-wire-refused",
		AppID: f.fit.ID, AppName: "fit", Severity: "warning", Title: "fit can't reach ntfy"}})
	f.m = &Mechanic{Store: c.Store, Vault: c.Vault, Engine: &apps.Engine{Store: c.Store, Vault: c.Vault.(*vault.Vault),
		Builder: &build.Builder{DataDir: dir, Downstream: &downstream.Repos{Dir: filepath.Join(dir, "downstream")}}},
		DataDir: t.TempDir(), Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	f.m.deploy = func(ctx context.Context, app, actor string) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.deploys = append(f.deploys, app)
		// What a deploy records: the newest revision is the one running.
		a, _ := c.Store.AppByName(app)
		r, _ := c.Store.LatestRevision(a.ID)
		return c.Store.SetAppCurrentRev(a.ID, r.Rev)
	}
	f.m.statuses = func(ctx context.Context) ([]apps.AppStatus, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var out []apps.AppStatus
		for n, h := range f.health {
			out = append(out, apps.AppStatus{Name: n, State: h.State, Healthy: h.Healthy})
		}
		return out, nil
	}
	return f
}

func boolp(b bool) *bool { return &b }

func (f *sealedFixture) setHealth(app string, h AppHealth) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.health[app] = h
}

func (f *sealedFixture) spec(app *store.App) (*store.AppRevision, *apps.AppSpec) {
	f.t.Helper()
	r, s, err := apps.SpecAt(f.m.Store, app.ID, 0)
	if err != nil {
		f.t.Fatal(err)
	}
	return r, s
}

var sealedPeerProposal = ConfigProposal{Summary: "Make ntfy a sealed peer", Reason: "fit is sealed and needs ntfy",
	Changes: []ConfigChange{{App: "ntfy", Patch: json.RawMessage(`{"sealedPeer":true}`)}},
	Expect:  []ConfigExpect{{IssueGone: "sealed-wire-refused", App: "fit"}, {Wire: "fit → ntfy"}}}

func TestAConfigPreviewShowsTheWireItOpens(t *testing.T) {
	f := newSealedFixture(t)
	pv, err := f.m.PreviewConfig(context.Background(), sealedPeerProposal)
	if err != nil {
		t.Fatal(err)
	}
	if len(pv.Steps) != 1 {
		t.Fatalf("steps = %+v", pv.Steps)
	}
	s := pv.Steps[0]
	if s.App != "ntfy" || !s.Redeploy || !s.Access || s.Version != "sha256:ntfy" || len(s.Fields) != 1 || s.Fields[0].Path != "sealedPeer" || s.Fields[0].After != "true" {
		t.Fatalf("step = %+v", s)
	}
	if len(pv.WiresAdded) != 1 || pv.WiresAdded[0] != "fit → ntfy:80" || len(pv.RefusedCleared) != 1 {
		t.Fatalf("wires = +%v -%v, refused cleared %v", pv.WiresAdded, pv.WiresRemoved, pv.RefusedCleared)
	}
	if strings.Join(pv.Watch, ",") != "fit,ntfy" {
		t.Fatalf("watch = %v", pv.Watch)
	}
}

func TestAConfigPreviewRefusesWhatItCantStandBehind(t *testing.T) {
	f := newSealedFixture(t)
	ctx := context.Background()
	for name, tc := range map[string]struct {
		change ConfigChange
		expect []ConfigExpect
		want   string
	}{
		"a misspelled field":     {ConfigChange{App: "ntfy", Patch: json.RawMessage(`{"sealedPear":true}`)}, nil, "sealedPear"},
		"an approval":            {ConfigChange{App: "ntfy", Patch: json.RawMessage(`{"acknowledgeRawSockets":true}`)}, nil, "operator"},
		"a secret":               {ConfigChange{App: "ntfy", Patch: json.RawMessage(`{"secrets":["TOKEN"]}`)}, nil, "never sees"},
		"nothing":                {ConfigChange{App: "ntfy", Patch: json.RawMessage(`{"sealedPeer":false}`)}, nil, "changes nothing"},
		"a missing app":          {ConfigChange{App: "nope", Patch: json.RawMessage(`{"notes":"x"}`)}, nil, "no app"},
		"fog itself":             {ConfigChange{App: FogApp, Patch: json.RawMessage(`{"notes":"x"}`)}, nil, "patch"},
		"a spec fog refuses":     {ConfigChange{App: "ntfy", Patch: json.RawMessage(`{"network":"sealed","sealedPeer":true}`)}, nil, "sealedPeer"},
		"an issue that isn't":    {ConfigChange{App: "ntfy", Patch: json.RawMessage(`{"sealedPeer":true}`)}, []ConfigExpect{{IssueGone: "nope", App: "fit"}}, "no open issue"},
		"a wire it doesn't open": {ConfigChange{App: "ntfy", Patch: json.RawMessage(`{"notes":"x"}`)}, []ConfigExpect{{Wire: "fit → ntfy"}}, "still no wire"},
	} {
		_, err := f.m.PreviewConfig(ctx, ConfigProposal{Summary: "x", Changes: []ConfigChange{tc.change}, Expect: tc.expect})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want it to mention %q", name, err, tc.want)
		}
	}
}

// proposeConfig runs a scripted case for fit to a config proposal.
func (f *sealedFixture) proposeConfig() *store.Case {
	f.t.Helper()
	f.m.config().SaveProvider(ProviderUpdate{APIKey: ptr("sk-test")})
	in, _ := json.Marshal(sealedPeerProposal)
	f.m.model = &scripted{replies: []string{
		toolUse("1", "config_get", `{"app":"ntfy"}`),
		toolUse("2", "propose_config", string(in)),
	}}
	c, err := f.m.Open(context.Background(), OpenCase{App: "fit", Kind: "fix", Prompt: "fit can't send to ntfy"}, "op")
	if err != nil {
		f.t.Fatal(err)
	}
	c = waitFor(f.t, f.m, c.ID)
	if c.Status != StatusProposed || c.ConfigProposal == "" {
		f.t.Fatalf("case = %+v", c)
	}
	return c
}

// approve plans and approves a case and waits for probation.
func (f *sealedFixture) approve(c *store.Case) *store.Case {
	f.t.Helper()
	ctx := context.Background()
	plan, err := f.m.MakePlan(ctx, c.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	if plan.Config == nil || len(plan.Steps) < 4 {
		f.t.Fatalf("plan = %+v", plan)
	}
	if err := f.m.Approve(ctx, c.ID, plan.Hash, "op"); err != nil {
		f.t.Fatal(err)
	}
	return waitStatus(f.t, f.m, c.ID, StatusWatching)
}

// endProbation moves a case's window to the past.
func (f *sealedFixture) endProbation(c *store.Case) {
	f.m.Store.SetCaseApplied(c.ID, "", time.Now().UTC().Add(-time.Second).Format(time.RFC3339))
}

func TestAConfigChangeThatWorksIsKept(t *testing.T) {
	f := newSealedFixture(t)
	c := f.approve(f.proposeConfig())
	r, s := f.spec(f.ntfy)
	if !s.SealedPeer || !strings.Contains(r.Actor, "mechanic") || !strings.Contains(r.Comment, "case") {
		t.Fatalf("ntfy's revision = %+v %+v", r, s)
	}
	if len(f.deploys) != 1 || f.deploys[0] != "ntfy" {
		t.Fatalf("deploys = %v", f.deploys)
	}
	ctx := context.Background()
	f.m.Watch(ctx)
	if c, _ = f.m.Store.CaseByID(c.ID); c.Status != StatusWatching {
		t.Fatalf("probation ended early: %+v", c)
	}
	// The sweep after the change finds the wire no longer refused.
	f.m.Store.SyncIssues("sealed-wire-refused", []int64{f.fit.ID}, nil)
	f.endProbation(c)
	f.m.Watch(ctx)
	c, _ = f.m.Store.CaseByID(c.ID)
	var prob Probation
	json.Unmarshal([]byte(c.Probation), &prob)
	if c.Status != StatusClosed || prob.Outcome != "kept" {
		t.Fatalf("case = %s %q, probation %+v", c.Status, c.Error, prob)
	}
	if _, s := f.spec(f.ntfy); !s.SealedPeer {
		t.Fatal("a kept change was put back")
	}
}

func TestAConfigChangeThatBreaksAnAppGoesBackOnItsOwn(t *testing.T) {
	f := newSealedFixture(t)
	c := f.approve(f.proposeConfig())
	wrote, _ := f.spec(f.ntfy)
	ctx := context.Background()
	f.setHealth("ntfy", AppHealth{State: "running", Healthy: boolp(false)})
	f.m.Watch(ctx) // one strike: noise
	if c, _ = f.m.Store.CaseByID(c.ID); c.Status != StatusWatching {
		t.Fatalf("reverted on one bad probe: %+v", c)
	}
	f.m.Watch(ctx)
	c, _ = f.m.Store.CaseByID(c.ID)
	if c.Status != StatusWaiting || !strings.Contains(c.Error, "ntfy is failing its health check") || !strings.Contains(c.Error, "put back ntfy") {
		t.Fatalf("case = %s %q", c.Status, c.Error)
	}
	r, s := f.spec(f.ntfy)
	if s.SealedPeer || r.Rev != wrote.Rev+1 || !strings.Contains(r.Comment, "put back") {
		t.Fatalf("ntfy after the revert = rev %d %+v (%q)", r.Rev, s, r.Comment)
	}
	if len(f.deploys) != 2 {
		t.Fatalf("the revert didn't deploy ntfy again: %v", f.deploys)
	}
}

func TestAConfigChangeThatDidNothingGoesBack(t *testing.T) {
	f := newSealedFixture(t)
	c := f.approve(f.proposeConfig())
	f.endProbation(c) // the issue is still open
	f.m.Watch(context.Background())
	c, _ = f.m.Store.CaseByID(c.ID)
	if c.Status != StatusWaiting || !strings.Contains(c.Error, "didn't do what it was for") {
		t.Fatalf("case = %s %q", c.Status, c.Error)
	}
	if _, s := f.spec(f.ntfy); s.SealedPeer {
		t.Fatal("the change stayed")
	}
}

func TestARevertLeavesAloneWhatSomeoneSavedSince(t *testing.T) {
	f := newSealedFixture(t)
	c := f.approve(f.proposeConfig())
	_, s := f.spec(f.ntfy)
	s.Notes = "the operator's own edit"
	if err := f.m.Engine.UpdateSpec(context.Background(), "ntfy", s, nil, "edit", "op"); err != nil {
		t.Fatal(err)
	}
	if err := f.m.RevertConfig(context.Background(), c.ID, "op"); err != nil {
		t.Fatal(err)
	}
	c, _ = f.m.Store.CaseByID(c.ID)
	if !strings.Contains(c.Error, "left alone ntfy") {
		t.Fatalf("case = %q", c.Error)
	}
	if _, s := f.spec(f.ntfy); s.Notes != "the operator's own edit" || !s.SealedPeer {
		t.Fatalf("the operator's revision was overwritten: %+v", s)
	}
}

func TestAPlanMadeBeforeSomeoneSavedIsStale(t *testing.T) {
	f := newSealedFixture(t)
	c := f.proposeConfig()
	ctx := context.Background()
	plan, err := f.m.MakePlan(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, s := f.spec(f.ntfy)
	s.Notes = "moved"
	f.m.Engine.UpdateSpec(ctx, "ntfy", s, nil, "edit", "op")
	if err := f.m.Approve(ctx, c.ID, plan.Hash, "op"); err != ErrStalePlan {
		t.Fatalf("approved a stale plan: %v", err)
	}
}

func TestFogRestartedMidApplyPutsTheChangeBack(t *testing.T) {
	f := newSealedFixture(t)
	c := f.approve(f.proposeConfig())
	f.m.Store.SetCaseStatus(c.ID, StatusApplying, "") // as a fogd that stopped half-way leaves it
	f.m.Recover()
	c = waitStatus(t, f.m, c.ID, StatusWaiting)
	if !strings.Contains(c.Error, "put back ntfy") {
		t.Fatalf("case = %q", c.Error)
	}
	if _, s := f.spec(f.ntfy); s.SealedPeer {
		t.Fatal("half a change survived a restart")
	}
}

func TestACaseOnProbationCantBeClosed(t *testing.T) {
	f := newSealedFixture(t)
	c := f.approve(f.proposeConfig())
	if err := f.m.Close(c.ID, "op"); err == nil {
		t.Fatal("closed a case with a change on probation")
	}
	if err := f.m.KeepConfig(c.ID, "op"); err != nil {
		t.Fatal(err)
	}
	if c, _ = f.m.Store.CaseByID(c.ID); c.Status != StatusClosed {
		t.Fatalf("case = %s", c.Status)
	}
}

func TestMergePatch(t *testing.T) {
	var doc, patch any
	json.Unmarshal([]byte(`{"a":1,"b":{"c":2,"d":3},"e":[1,2]}`), &doc)
	json.Unmarshal([]byte(`{"a":null,"b":{"c":5},"e":[3]}`), &patch)
	got, _ := json.Marshal(mergePatch(doc, patch))
	if string(got) != `{"b":{"c":5,"d":3},"e":[3]}` {
		t.Fatalf("got %s", got)
	}
}
