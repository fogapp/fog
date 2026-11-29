package maintenance

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/store"
)

// fakeDevop is Devop's /fog/issues surface, as much of it as fog uses.
type fakeDevop struct {
	calls []string
	// sent is the last body PUT, per key.
	sent map[string]map[string]any
	// answer is what it says of every key it knows.
	answer DevopAnswer
	// fail refuses every call; lost answers 404 to a GET.
	fail error
	lost bool
}

type gone struct{}

func (gone) Error() string  { return "Devop answered 404 Not Found" }
func (gone) NotFound() bool { return true }

func (f *fakeDevop) call(_ context.Context, app *store.App, method, path string, body any) ([]byte, error) {
	if app.Name != DevopApp {
		return nil, errors.New("called " + app.Name)
	}
	f.calls = append(f.calls, method+" "+path)
	if f.fail != nil {
		return nil, f.fail
	}
	key := strings.TrimPrefix(path, devopIssues)
	switch method {
	case http.MethodPut:
		raw, _ := json.Marshal(body)
		var m map[string]any
		json.Unmarshal(raw, &m)
		f.sent[key] = m
		f.lost = false
	case http.MethodGet:
		if f.lost || f.sent[key] == nil {
			return nil, gone{}
		}
	case http.MethodDelete:
		a := f.answer
		a.Key, a.State = key, "withdrawn"
		return json.Marshal(a)
	}
	a := f.answer
	a.Key = key
	if a.State == "" {
		a.State = "standing"
	}
	return json.Marshal(a)
}

type handoffFixture struct {
	t     *testing.T
	st    *store.Store
	devop *Devop
	fake  *fakeDevop
	app   *store.App
	group *store.ErrorGroup
	now   time.Time
}

func gitApp(t *testing.T, st *store.Store, name, sourceType string) *store.App {
	t.Helper()
	app, err := st.CreateApp(name)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(&apps.AppSpec{Source: apps.Source{Type: sourceType, Repo: "https://gitea.example/home/" + name + ".git"}})
	if _, err := st.CreateRevision(app.ID, string(raw), "test", "op"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetAppDesiredState(app.ID, "running"); err != nil {
		t.Fatal(err)
	}
	st.SetAppCurrentRev(app.ID, 1)
	app, _ = st.AppByName(name)
	return app
}

const boom = `{"exception":{"values":[{"type":"NoMethodError","value":"undefined method 'name' for nil","stacktrace":{"frames":[
	{"filename":"lib/rack.rb","function":"call","lineno":3},
	{"filename":"app/controllers/feed_controller.rb","function":"index","lineno":12,"in_app":true,"context_line":"    author.name"}]}}]}}`

func newHandoffFixture(t *testing.T) *handoffFixture {
	t.Helper()
	st := testConfig(t).Store
	f := &handoffFixture{t: t, st: st, fake: &fakeDevop{sent: map[string]map[string]any{}}, now: time.Now().UTC()}
	gitApp(t, st, DevopApp, "git")
	f.app = gitApp(t, st, "hub", "git")
	st.SetAppDeployedCommit(f.app.ID, "aaaa1111")
	f.app, _ = st.AppByName("hub")
	res, err := st.IngestError(f.app.ID, "hub", store.ErrorIngest{Fingerprint: "fp1", Title: "NoMethodError: undefined method 'name' for nil",
		Culprit: "FeedController#index", Level: "error", EventID: "e0", Release: "aaaa1111", Payload: boom})
	if err != nil {
		t.Fatal(err)
	}
	f.group = res.Group
	f.devop = &Devop{Store: st, Call: f.fake.call, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Link: func(*store.ErrorGroup) string { return "https://fog.example/inbox?tab=errors" },
		now:  func() time.Time { return f.now }}
	return f
}

func (f *handoffFixture) handoff() *store.Handoff {
	f.t.Helper()
	h, err := f.st.HandoffFor(handoffSource(f.group.ID))
	if err != nil {
		f.t.Fatal(err)
	}
	return h
}

func (f *handoffFixture) merged() {
	f.fake.answer.Issue = &DevopIssue{ID: "i1", URL: "https://devop.example/issues/i1", State: "open",
		Fix: &DevopFix{Kind: "fix", State: "merged", PullNumber: 7}}
}

func TestHandOffTellsDevopWhatFogSaw(t *testing.T) {
	f := newHandoffFixture(t)
	f.fake.answer.Issue = &DevopIssue{ID: "i1", URL: "https://devop.example/issues/i1", State: "open",
		Investigation: &DevopInvestigation{Status: "queued"}}
	source := handoffSource(f.group.ID)
	h, err := f.devop.Submit(context.Background(), source, "op")
	if err != nil {
		t.Fatal(err)
	}
	sent := f.fake.sent[source]
	if sent["title"] != "hub · NoMethodError: undefined method 'name' for nil" || sent["app"] != "hub" || sent["severity"] != "warning" ||
		sent["link"] != "https://fog.example/inbox?tab=errors" {
		t.Fatalf("sent %+v", sent)
	}
	details, _ := sent["details"].(string)
	for _, want := range []string{"NoMethodError: undefined method 'name' for nil", "* app/controllers/feed_controller.rb:12 in index", "> author.name", "  lib/rack.rb:3 in call"} {
		if !strings.Contains(details, want) {
			t.Fatalf("details lack %q:\n%s", want, details)
		}
	}
	v := View(*h)
	if h.Status != HandoffStanding || h.BaseCommit != "aaaa1111" || v.Devop == nil || v.Devop.Issue.Investigation.Status != "queued" {
		t.Fatalf("handoff %+v, devop %+v", h, v.Devop)
	}

	// Said again, it is the same handoff.
	if _, err := f.devop.Submit(context.Background(), source, "op"); err != nil {
		t.Fatal(err)
	}
	if list, _ := f.st.ListHandoffs(false, 10); len(list) != 1 {
		t.Fatalf("%d handoffs", len(list))
	}
}

func TestDevopTakesOnlyWhatItCanFixAtTheSource(t *testing.T) {
	f := newHandoffFixture(t)
	if !f.devop.Takes(f.app) {
		t.Fatal("a git app's error is Devop's")
	}
	if image := gitApp(t, f.st, "sonarr", "image"); f.devop.Takes(image) {
		t.Fatal("an image has no source for Devop to fix")
	}
	devop, _ := f.st.AppByName(DevopApp)
	f.st.SetAppDesiredState(devop.ID, "stopped")
	if f.devop.Available() || f.devop.Takes(f.app) {
		t.Fatal("a stopped Devop takes nothing")
	}
	if _, err := f.devop.Submit(context.Background(), handoffSource(f.group.ID), "op"); !errors.Is(err, ErrNoDevop) {
		t.Fatalf("err = %v", err)
	}
}

func TestNewErrorGoesToDevopWhenHandingOverIsOn(t *testing.T) {
	f := newHandoffFixture(t)
	m := &Mechanic{Store: f.st, Vault: testConfig(t).Vault, Devop: f.devop, Log: f.devop.Log}
	if st := m.LoadSettings(); st.HandOff || !st.Devop {
		t.Fatalf("settings %+v", st)
	}
	m.Noticed(f.app, f.group)
	if len(f.fake.calls) != 0 {
		t.Fatalf("handed over unasked: %v", f.fake.calls)
	}
	m.SaveSettings(Settings{HandOff: true})
	if !f.devop.Noticed(context.Background(), f.app, f.group) {
		t.Fatal("not handed over")
	}
	if f.handoff().Status != HandoffStanding {
		t.Fatal("no standing handoff")
	}

	// A Devop that refuses leaves the error with the mechanic.
	f.fake.fail = errors.New("Devop answered 503")
	if f.devop.Noticed(context.Background(), f.app, f.group) {
		t.Fatal("a refused hand-over counted as handed over")
	}
}

func TestResolvingOrIgnoringTheErrorWithdrawsIt(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()
	f.devop.Submit(ctx, handoffSource(f.group.ID), "op")
	f.devop.Tick(ctx)
	if h := f.handoff(); h.Status != HandoffStanding || h.CheckedAt == "" {
		t.Fatalf("after a read: %+v", h)
	}
	f.st.ResolveErrorGroup(f.group.ID, "")
	f.devop.Tick(ctx)
	if last := f.fake.calls[len(f.fake.calls)-1]; last != "DELETE /fog/issues/"+handoffSource(f.group.ID) {
		t.Fatalf("last call %q", last)
	}
	if h := f.handoff(); h.Status != HandoffWithdrawn || h.WithdrawnAt == "" {
		t.Fatalf("handoff %+v", h)
	}
	n := len(f.fake.calls)
	f.devop.Tick(ctx)
	if len(f.fake.calls) != n {
		t.Fatal("a withdrawn handoff was asked about again")
	}
}

func TestQuietAfterDevopsMergeResolvesAndWithdraws(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()
	f.devop.Submit(ctx, handoffSource(f.group.ID), "op")

	// A deploy before Devop has merged anything is only remembered.
	f.st.SetAppDeployedCommit(f.app.ID, "bbbb2222")
	f.devop.Tick(ctx)
	if h := f.handoff(); h.BaseCommit != "bbbb2222" || h.WatchCommit != "" {
		t.Fatalf("before a merge: %+v", h)
	}

	// Merged, but not deployed yet: nothing to watch.
	f.merged()
	f.devop.Tick(ctx)
	if h := f.handoff(); h.WatchCommit != "" {
		t.Fatalf("watching %s with nothing deployed", h.WatchCommit)
	}

	// The deploy that follows the merge is watched.
	f.st.SetAppDeployedCommit(f.app.ID, "cccc3333")
	f.devop.Tick(ctx)
	if h := f.handoff(); h.WatchCommit != "cccc3333" || h.WatchSince == "" {
		t.Fatalf("after the deploy: %+v", h)
	}
	f.now = f.now.Add(handoffWatch - time.Minute)
	f.devop.Tick(ctx)
	if g, _ := f.st.ErrorGroupByID(f.group.ID); g.Status != "open" {
		t.Fatalf("resolved early: %s", g.Status)
	}

	f.now = f.now.Add(2 * time.Minute)
	f.devop.Tick(ctx)
	g, _ := f.st.ErrorGroupByID(f.group.ID)
	if g.Status != "resolved" || g.ResolvedRel != "cccc3333" {
		t.Fatalf("group %s as of %q", g.Status, g.ResolvedRel)
	}
	if h := f.handoff(); h.Status != HandoffWithdrawn {
		t.Fatalf("handoff %+v", h)
	}
}

func TestErrorBackOnTheNewDeployKeepsItStanding(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()
	f.devop.Submit(ctx, handoffSource(f.group.ID), "op")
	f.merged()
	f.st.SetAppDeployedCommit(f.app.ID, "cccc3333")
	f.devop.Tick(ctx)
	f.st.IngestError(f.app.ID, "hub", store.ErrorIngest{Fingerprint: "fp1", Title: "NoMethodError", Level: "error", EventID: "e1",
		Release: "cccc3333", Payload: `{}`})
	f.now = f.now.Add(handoffWatch + time.Minute)
	f.devop.Tick(ctx)
	h := f.handoff()
	if h.Status != HandoffStanding || h.WatchCommit != "" || h.BaseCommit != "cccc3333" {
		t.Fatalf("handoff %+v", h)
	}
	if g, _ := f.st.ErrorGroupByID(f.group.ID); g.Status == "resolved" {
		t.Fatal("resolved an error that came back")
	}
}

func TestADevopThatLostItIsToldAgain(t *testing.T) {
	f := newHandoffFixture(t)
	ctx := context.Background()
	source := handoffSource(f.group.ID)
	f.devop.Submit(ctx, source, "op")
	f.fake.lost = true
	f.devop.Tick(ctx)
	want := []string{"PUT /fog/issues/" + source, "GET /fog/issues/" + source, "PUT /fog/issues/" + source}
	if strings.Join(f.fake.calls, ",") != strings.Join(want, ",") {
		t.Fatalf("calls %v", f.fake.calls)
	}
	if f.handoff().Status != HandoffStanding {
		t.Fatal("no longer standing")
	}
}
