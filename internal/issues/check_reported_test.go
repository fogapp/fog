package issues

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"gitea.lan/matthew/fog/internal/appcall"
	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/build"
	"gitea.lan/matthew/fog/internal/store"
)

// reporting is an app that answers GET /fog/issues with whatever answer
// holds, and remembers how it was asked.
type reporting struct {
	mu     sync.Mutex
	status int
	answer string
	auth   string
}

func (a *reporting) say(status int, answer string) {
	a.mu.Lock()
	a.status, a.answer = status, answer
	a.mu.Unlock()
}

func (a *reporting) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.auth = r.Method + " " + r.URL.Path + " " + r.Header.Get("Authorization")
	w.WriteHeader(a.status)
	w.Write([]byte(a.answer))
}

// reportedScanner is a scanner with think installed and declaring
// fog-issues/1, answered by app; down takes the app away.
func reportedScanner(t *testing.T, app *reporting) (sc *Scanner, st *store.Store, pushed *[]string, think *store.App, down *bool) {
	t.Helper()
	sc, st, pushed = testScanner(t, nil)
	srv := httptest.NewServer(app)
	t.Cleanup(srv.Close)
	think, err := st.CreateApp("think")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetAppContracts(think.ID, []string{build.IssuesContract}); err != nil {
		t.Fatal(err)
	}
	spec, _ := json.Marshal(apps.AppSpec{Routes: []apps.Route{{Port: 8080}}})
	if _, err := st.CreateRevision(think.ID, string(spec), "", "test"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(store.SettingBaseDomain, "home.example"); err != nil {
		t.Fatal(err)
	}
	down = new(bool)
	sc.Apps = appcall.New(func(ctx context.Context, list []store.App) []apps.AppEndpoint {
		out := make([]apps.AppEndpoint, len(list))
		for i := range list {
			if *down {
				out[i].Err = errors.New("no running container")
			} else {
				out[i] = apps.AppEndpoint{Base: srv.URL, Token: "tok-" + list[i].Name}
			}
		}
		return out
	})
	return sc, st, pushed, think, down
}

func openIssues(t *testing.T, st *store.Store) []store.Issue {
	t.Helper()
	list, err := st.ListIssues([]string{"open", "acked"}, 500)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func TestAnAppsOwnIssuesAreFiledAndResolveWhenItStopsReportingThem(t *testing.T) {
	app := &reporting{}
	sc, st, pushed, think, _ := reportedScanner(t, app)
	// An app that doesn't report issues is never asked.
	if _, err := st.CreateApp("hook"); err != nil {
		t.Fatal(err)
	}
	app.say(200, `{"issues":[
		{"id":"machine-no-address-5328","severity":"critical","title":" studio can't be asked for a model ",
		 "detail":"It reports to think but gives no address.","fix":"Restart think on studio.","url":"/machines"},
		{"id":"model-unanswered-chat","severity":"loud","title":"Nothing can answer chat","url":"https://elsewhere.example/"},
		{"id":"Bad Id","title":"skipped: not an id"},
		{"id":"no-title","title":"  "},
		{"id":"machine-no-address-5328","title":"skipped: said twice"},
		{"id":"fyi","severity":"info","title":"For what it's worth","url":"//elsewhere.example/x"}]}`)
	sc.SweepReported(context.Background())

	if app.auth != "GET /fog/issues Bearer tok-think" {
		t.Errorf("fog asks with the app's own token: %q", app.auth)
	}
	got := openIssues(t, st)
	if len(got) != 3 {
		t.Fatalf("three of the six are issues: %+v", got)
	}
	by := map[string]store.Issue{}
	for _, i := range got {
		if i.Kind != KindAppReported || i.AppID != think.ID || i.AppName != "think" {
			t.Errorf("an app's issue is the app's: %+v", i)
		}
		by[i.Subject] = i
	}
	first := by["machine-no-address-5328"]
	if first.Severity != "critical" || first.Title != "studio can't be asked for a model" || first.Detail != "It reports to think but gives no address." ||
		first.Fix != "Restart think on studio." || first.FixURL != "https://think.home.example/machines" {
		t.Errorf("%+v", first)
	}
	// A severity fog doesn't know is a warning, and a link that isn't a
	// path on the app is the app's page in fog.
	if i := by["model-unanswered-chat"]; i.Severity != "warning" || i.FixURL != "/apps/think" {
		t.Errorf("%+v", i)
	}
	if i := by["fyi"]; i.Severity != "info" || i.FixURL != "/apps/think" {
		t.Errorf("%+v", i)
	}
	if len(*pushed) != 1 || (*pushed)[0] != "Issue: studio can't be asked for a model" {
		t.Errorf("a critical issue is pushed once, like any other: %v", *pushed)
	}
	if Categories[KindAppReported] != "app" {
		t.Errorf("category %q", Categories[KindAppReported])
	}

	// Acknowledged, it stays quiet while the app keeps saying the same.
	if err := st.AckIssue(first.ID); err != nil {
		t.Fatal(err)
	}
	sc.SweepReported(context.Background())
	if i, _ := st.IssueByID(first.ID); i.Status != "acked" || len(*pushed) != 1 {
		t.Errorf("%+v %v", i, *pushed)
	}

	// The app stops reporting two of them: they resolve, the other stays.
	app.say(200, `{"issues":[{"id":"fyi","severity":"info","title":"For what it's worth"}]}`)
	sc.SweepReported(context.Background())
	if got := openIssues(t, st); len(got) != 1 || got[0].Subject != "fyi" {
		t.Fatalf("%+v", got)
	}
	// And an empty list resolves the rest.
	app.say(200, `{"issues":[]}`)
	sc.SweepReported(context.Background())
	if got := openIssues(t, st); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestAnAppThatCantBeAskedKeepsItsIssues(t *testing.T) {
	app := &reporting{}
	sc, st, _, think, down := reportedScanner(t, app)
	one := `{"issues":[{"id":"machine-offline","title":"studio is away"}]}`
	app.say(200, one)
	sc.SweepReported(context.Background())
	if len(openIssues(t, st)) != 1 {
		t.Fatal("filed")
	}
	for name, break_ := range map[string]func(){
		"refuses":         func() { app.say(500, `{"issues":[]}`) },
		"isn't JSON":      func() { app.say(200, `<html>`) },
		"has no list":     func() { app.say(200, `{}`) },
		"null for a list": func() { app.say(200, `{"issues":null}`) },
		"isn't running":   func() { *down = true },
	} {
		break_()
		sc.SweepReported(context.Background())
		if got := openIssues(t, st); len(got) != 1 || got[0].Subject != "machine-offline" {
			t.Fatalf("an app that %s is not an app with nothing wrong: %+v", name, got)
		}
		*down = false
		app.say(200, one)
	}
	// The full sweep, as someone pressing Scan runs it, asks the apps too.
	app.say(200, `{"issues":[]}`)
	sc.checksOverride = []check{}
	sc.Sweep(context.Background())
	if got := openIssues(t, st); len(got) != 0 {
		t.Fatalf("%+v", got)
	}

	// An app that no longer declares the contract has nothing reported.
	app.say(200, one)
	sc.SweepReported(context.Background())
	if err := st.SetAppContracts(think.ID, []string{}); err != nil {
		t.Fatal(err)
	}
	sc.SweepReported(context.Background())
	if got := openIssues(t, st); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestALongAnswerIsTrimmedNotRefused(t *testing.T) {
	app := &reporting{}
	sc, st, _, _, _ := reportedScanner(t, app)
	var many []reportedIssue
	for n := range 60 {
		many = append(many, reportedIssue{ID: fmt.Sprintf("n-%02d", n), Title: strings.Repeat("t", 300), Detail: strings.Repeat("é", 2500)})
	}
	raw, _ := json.Marshal(map[string]any{"issues": many})
	app.say(200, string(raw))
	sc.SweepReported(context.Background())
	got := openIssues(t, st)
	if len(got) != maxReported {
		t.Fatalf("%d issues taken of 60", len(got))
	}
	for _, i := range got {
		if n := len([]rune(i.Title)); n != maxReportedTitle {
			t.Fatalf("title of %d characters", n)
		}
		if n := len([]rune(i.Detail)); n != maxReportedText || !strings.HasSuffix(i.Detail, "…") {
			t.Fatalf("detail of %d characters", n)
		}
	}
}
