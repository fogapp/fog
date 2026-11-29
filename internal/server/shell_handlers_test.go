package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/build"
	"gitea.lan/matthew/fog/internal/identity"
	"gitea.lan/matthew/fog/internal/signin"
	"gitea.lan/matthew/fog/internal/store"
)

// A person is shown the apps fog guards that let them in — and for an app
// that declares fog-shell/1, its entry, its count for them, and what it does
// with a person.
func TestShellListsWhatAPersonMayOpen(t *testing.T) {
	t.Parallel()

	s, h := newTestServer(t)
	admin := setup(t, h)
	dave := inviteAndJoin(t, h, admin, "dave", "correct horse battery")
	s.store.SetSetting(store.SettingBaseDomain, idpDomain)
	httpsSetup(t, s)

	var mu sync.Mutex
	asked := map[string]string{} // app → the person it was asked about
	appServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/fog/shell" {
			http.NotFound(w, r)
			return
		}
		app := r.Header.Get("Authorization")
		mu.Lock()
		asked[app] = r.URL.Query().Get("person")
		mu.Unlock()
		switch app {
		case "Bearer chat-token":
			fmt.Fprint(w, `{"badge":3}`)
		case "Bearer feed-token":
			fmt.Fprint(w, `{"badge":-4}`)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	t.Cleanup(appServer.Close)
	s.appGrantEndpointFn = func(_ context.Context, a *store.App) (string, string, error) {
		return appServer.URL, a.Name + "-token", nil
	}

	manifest := signin.Manifest{Contract: signin.Contract, Redirect: "/auth/oidc/callback", Logout: "/auth/oidc/backchannel",
		Roles: []string{"admin", "member"}, Default: map[string]string{"operator": "admin", "member": "member"}}
	guarded := func(name, audience string, shell build.ShellManifest) {
		t.Helper()
		id, _ := appWithToken(t, s, name)
		withSpec(t, s, id, apps.AppSpec{Routes: []apps.Route{{Port: 80}}})
		app, _ := s.store.AppByName(name)
		if _, err := s.signin.Register(app, "https://"+name+"."+idpDomain, issuerURL, "", manifest); err != nil {
			t.Fatal(err)
		}
		if err := s.store.PutSigninPolicy(store.SigninPolicy{AppID: id, Audience: audience}); err != nil {
			t.Fatal(err)
		}
		if err := s.store.SetAppShell(id, shell.JSON()); err != nil {
			t.Fatal(err)
		}
	}
	guarded("chat", store.AudienceHousehold, build.ShellManifest{Contract: build.ShellContract,
		Nav:    &build.ShellNav{Label: "Chat", Icon: "message-square", Badge: true},
		Person: &build.ShellPerson{Label: "Message", Path: "/with/{address}"}})
	guarded("feed", store.AudienceHousehold, build.ShellManifest{Contract: build.ShellContract,
		Nav: &build.ShellNav{Label: "Feed", Path: "/today", Badge: true}})
	guarded("stream", store.AudienceOperator, build.ShellManifest{})
	// Behind fog's gate, with no sign-in of its own; and one fog doesn't
	// guard at all, which is not fog's to offer.
	gateID, _ := appWithToken(t, s, "wiki")
	withSpec(t, s, gateID, apps.AppSpec{Routes: []apps.Route{{Port: 80, Auth: true}}})
	s.store.PutSigninPolicy(store.SigninPolicy{AppID: gateID, Audience: store.AudienceHousehold})
	openID, _ := appWithToken(t, s, "open")
	withSpec(t, s, openID, apps.AppSpec{Routes: []apps.Route{{Port: 80}}})

	read := func(c *http.Cookie) map[string]map[string]any {
		t.Helper()
		w := do(t, h, "GET", "/api/shell", "", withCookie(c))
		if w.Code != http.StatusOK {
			t.Fatalf("shell: %d %s", w.Code, w.Body)
		}
		out := map[string]map[string]any{}
		for _, a := range decode(t, w)["apps"].([]any) {
			m := a.(map[string]any)
			out[m["app"].(string)] = m
		}
		return out
	}

	got := read(dave)
	if len(got) != 3 || got["chat"] == nil || got["feed"] == nil || got["wiki"] == nil {
		t.Fatalf("dave sees %v, want chat, feed and wiki", got)
	}
	chat := got["chat"]
	nav := chat["nav"].(map[string]any)
	if chat["url"] != "https://chat."+idpDomain || nav["label"] != "Chat" || nav["icon"] != "message-square" || nav["url"] != "https://chat."+idpDomain+"/" || nav["badge"] != float64(3) {
		t.Fatalf("chat: %v", chat)
	}
	if p := chat["person"].(map[string]any); p["label"] != "Message" || p["url"] != "https://chat."+idpDomain+"/with/{address}" {
		t.Fatalf("chat's person action: %v", p)
	}
	// A count that is nonsense shows nothing; an unknown icon is the default.
	if nav := got["feed"]["nav"].(map[string]any); nav["badge"] != float64(0) || nav["icon"] != "layout-grid" || nav["url"] != "https://feed."+idpDomain+"/today" {
		t.Fatalf("feed: %v", got["feed"])
	}
	if got["wiki"]["nav"] != nil || got["wiki"]["url"] != "https://wiki."+idpDomain {
		t.Fatalf("wiki: %v", got["wiki"])
	}
	// The app was asked about the person signed in, by address, and only
	// the apps that keep a count were asked.
	daveRow, _ := s.store.PersonByHandle("dave")
	mu.Lock()
	if want := identity.Address(s.fed.InstanceID(), daveRow.UID); asked["Bearer chat-token"] != want || len(asked) != 2 {
		t.Fatalf("asked %v, want chat and feed about %s", asked, want)
	}
	mu.Unlock()

	// The operator is let into what is the operator's too.
	if got := read(admin); len(got) != 4 || got["stream"] == nil {
		t.Fatalf("the operator sees %v, want stream as well", got)
	}
	// An app that reads the people directory is told what the other apps
	// do with each person — never its own action back.
	actions := func(app string) []any {
		t.Helper()
		w := do(t, h, "GET", "/app/v1/people", "", withBearer("apptoken-"+app))
		if w.Code != http.StatusOK {
			t.Fatalf("%s reading people: %d %s", app, w.Code, w.Body)
		}
		for _, p := range decode(t, w)["people"].([]any) {
			if m := p.(map[string]any); m["handle"] == "dave" {
				return m["actions"].([]any)
			}
		}
		t.Fatalf("%s: dave is not in the directory", app)
		return nil
	}
	got1 := actions("stream")
	want := "https://chat." + idpDomain + "/with/person:" + s.fed.InstanceID() + "%2F" + daveRow.UID
	if len(got1) != 1 || got1[0].(map[string]any)["label"] != "Message" || got1[0].(map[string]any)["app"] != "chat" || got1[0].(map[string]any)["url"] != want {
		t.Fatalf("stream is told %v, want chat's Message at %s", got1, want)
	}
	if own := actions("chat"); len(own) != 0 {
		t.Fatalf("chat is told its own action: %v", own)
	}
	if w := do(t, h, "GET", "/api/shell", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("signed out: %d", w.Code)
	}
}
