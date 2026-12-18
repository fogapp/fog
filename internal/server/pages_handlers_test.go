package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/auth"
	"gitea.lan/matthew/fog/internal/build"
	"gitea.lan/matthew/fog/internal/identity"
	"gitea.lan/matthew/fog/internal/store"
)

// An app granted pages reads a link to another app's page only as somebody
// signed in to it who gave the link, and learns which of the others it names
// may see what the page says: never anybody the page's own app doesn't let in,
// nor anybody it didn't name.
func TestAppPages(t *testing.T) {
	t.Parallel()

	s, h := newTestServer(t)
	admin := setup(t, h)
	inviteAndJoin(t, h, admin, "dave", "correct horse battery")
	inviteAndJoin(t, h, admin, "erin", "correct horse battery")
	s.store.SetSetting(store.SettingBaseDomain, "home.example")
	inst := s.fed.InstanceID()
	person := func(handle string) (*store.Person, string) {
		p, err := s.store.PersonByHandle(handle)
		if err != nil {
			t.Fatal(err)
		}
		return p, identity.Address(inst, p.UID)
	}
	_, adminAddr := person("admin")
	dave, daveAddr := person("dave")
	erin, erinAddr := person("erin")

	// Crew reads; Devop answers; Hub has pages and doesn't say what they say.
	crewID, crew := appWithToken(t, s, "crew")
	crewSpec := apps.AppSpec{Routes: []apps.Route{{Port: 80}}}
	withSpec(t, s, crewID, crewSpec)
	if err := s.store.PutOIDCClient(store.OIDCClient{ClientID: "crew", AppID: crewID}); err != nil {
		t.Fatal(err)
	}
	devopID, _ := appWithToken(t, s, "devop")
	devopSpec := apps.AppSpec{Routes: []apps.Route{{Port: 80, Auth: true}}}
	withSpec(t, s, devopID, devopSpec)
	s.store.SetAppContracts(devopID, []string{build.PagesContract})
	// Devop is the operator's and Dave's; Erin can't open it.
	s.store.PutSigninPolicy(store.SigninPolicy{AppID: devopID, Audience: store.AudiencePeople, People: map[int64]string{dave.ID: ""}})
	hubID, _ := appWithToken(t, s, "hub")
	withSpec(t, s, hubID, apps.AppSpec{Routes: []apps.Route{{Port: 80}}})

	// A session of Dave's that signed in to Crew, and one that never did.
	session := func(p *store.Person, signedInTo string) string {
		id, err := s.store.CreatePersonSession(p.ID, 0, auth.DigestToken("tok-"+p.Handle+signedInTo), "browser", time.Hour, "", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		sess, _, err := s.store.SessionByID(id)
		if err != nil {
			t.Fatal(err)
		}
		if signedInTo != "" {
			s.store.RecordOIDCSignIn(id, signedInTo, p.ID)
		}
		return sess.SID
	}
	daveSID := session(dave, "crew")
	daveElsewhere := session(dave, "")
	erinSID := session(erin, "crew")

	var calls atomic.Int32
	var asked pagesAsk
	devop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/fog/pages" || r.Header.Get("Authorization") != "Bearer devop-fog-token" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		json.NewDecoder(r.Body).Decode(&asked)
		switch asked.Path {
		case "/issues/1":
			seen := []string{"person:someone/made-up", erinAddr}
			for _, one := range asked.For {
				seen = append(seen, one.Address)
			}
			writeJSON(w, http.StatusOK, map[string]any{"title": "Checkout fails", "kind": "issue", "text": "State: investigating.", "seen_by": seen})
		case "/settings":
			writeJSON(w, http.StatusNotFound, map[string]any{"errors": []string{"Of Devop, an issue can be read from its link."}})
		default:
			http.Error(w, "boom", http.StatusInternalServerError)
		}
	}))
	defer devop.Close()
	s.appGrantEndpointFn = func(ctx context.Context, app *store.App) (string, string, error) {
		return devop.URL, app.Name + "-fog-token", nil
	}

	read := func(url, sid string, with ...string) (int, map[string]any) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"url": url, "poster": map[string]string{"sid": sid}, "with": with})
		w := do(t, h, "POST", "/app/v1/pages", string(body), withBearer(crew))
		return w.Code, decode(t, w)
	}
	issue := "https://devop.home.example/issues/1"
	refused := func(code int, out map[string]any, status int, say string) {
		t.Helper()
		if code != status {
			t.Fatalf("want %d, got %d %v", status, code, out)
		}
		if say != "" && out["error"] != say {
			t.Fatalf("want %q, got %v", say, out)
		}
	}

	// Not without the grant.
	code, out := read(issue, daveSID)
	refused(code, out, http.StatusForbidden, "")
	crewSpec.Uses = []string{apps.UsesPages}
	withSpec(t, s, crewID, crewSpec)

	// Only as somebody signed in to Crew now.
	code, out = read(issue, "")
	refused(code, out, http.StatusForbidden, "Whoever posted that link isn't signed in here any more.")
	code, out = read(issue, "nobody")
	refused(code, out, http.StatusForbidden, "Whoever posted that link isn't signed in here any more.")
	code, out = read(issue, daveElsewhere)
	refused(code, out, http.StatusForbidden, "Whoever posted that link isn't signed in here any more.")

	// Only the household's apps, and only one that says what its pages say.
	code, out = read("https://example.com/issues/1", daveSID)
	refused(code, out, http.StatusNotFound, "That address isn't one of this household's apps.")
	code, out = read("https://hub.home.example/lists/1", daveSID)
	refused(code, out, http.StatusNotFound, "Hub doesn't let other apps read its pages.")

	// Erin can't open Devop, so nothing of it is read as her.
	code, out = read(issue, erinSID)
	refused(code, out, http.StatusForbidden, "You can't open Devop.")
	if calls.Load() != 0 {
		t.Fatalf("Devop was asked %d times before anybody could read it", calls.Load())
	}

	// Dave reads it, for himself, the operator, Erin and a visitor. Devop is
	// asked for Dave and the operator: Erin can't open it, and the visitor is
	// nobody it knows. Of what it says, only those it was asked for count.
	code, out = read(issue, daveSID, adminAddr, erinAddr, "person:01OTHERHOUSE/01VISITOR", daveAddr)
	if code != http.StatusOK || out["title"] != "Checkout fails" || out["text"] != "State: investigating." || out["app"] != "Devop" ||
		out["public_url"] != "https://devop.home.example" || out["reach"] != "house" {
		t.Fatalf("read: %d %v", code, out)
	}
	if len(asked.For) != 2 || asked.For[0].Address != daveAddr || !asked.For[0].Poster || asked.For[1].Address != adminAddr || asked.For[1].Poster {
		t.Fatalf("asked for: %+v", asked.For)
	}
	if seen, _ := out["seen_by"].([]any); len(seen) != 2 || seen[0] != daveAddr || seen[1] != adminAddr {
		t.Fatalf("seen by: %v", out["seen_by"])
	}

	// Kept for a moment: the same read again doesn't ask Devop, and what the
	// operator allows since is read at once.
	devopSpec.PagesLeaveHouse = true
	withSpec(t, s, devopID, devopSpec)
	before := calls.Load()
	code, out = read(issue, daveSID, erinAddr, adminAddr)
	if code != http.StatusOK || out["reach"] != "anywhere" || calls.Load() != before {
		t.Fatalf("kept: %d %v, %d calls", code, out, calls.Load()-before)
	}

	// Devop's own words when it won't, and a failure is said in Crew's terms.
	code, out = read("https://devop.home.example/settings", daveSID)
	refused(code, out, http.StatusNotFound, "Of Devop, an issue can be read from its link.")
	code, out = read("https://devop.home.example/broken", daveSID)
	refused(code, out, http.StatusBadGateway, "Devop couldn't say what that page says just now.")
}
