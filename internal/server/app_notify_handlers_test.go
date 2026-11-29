package server

import (
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/identity"
	"gitea.lan/matthew/fog/internal/push"
	"gitea.lan/matthew/fog/internal/store"
)

// An app granted notify reaches the household's people where each asked to
// be reached, with its own words, linking only to its own pages — and
// learns nothing of who turned notifications on.
func TestAppNotify(t *testing.T) {
	t.Parallel()

	s, h := newTestServer(t)
	admin := setup(t, h)
	inviteAndJoin(t, h, admin, "dave", "correct horse battery")
	s.store.SetSetting(store.SettingBaseDomain, "home.example")
	hubID, hub := appWithToken(t, s, "hub")
	spec := apps.AppSpec{Routes: []apps.Route{{Port: 80}}}
	withSpec(t, s, hubID, spec)

	var mu sync.Mutex
	var got []push.Notification
	s.push.SendPush = func(sub store.PushSub, payload []byte) error {
		var n push.Notification
		json.Unmarshal(payload, &n)
		mu.Lock()
		got = append(got, n)
		mu.Unlock()
		return nil
	}
	pushed := func(n int) []push.Notification {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for {
			mu.Lock()
			out := append([]push.Notification(nil), got...)
			mu.Unlock()
			if len(out) >= n || time.Now().After(deadline) {
				return out
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	dave, _ := s.store.PersonByHandle("dave")
	s.store.PutPushSub(dave.ID, 0, "https://push.example/dave", "p", "a")
	s.store.MergePersonPrefs(dave.ID, `{"pushEnabled":true}`)
	daveAddr := identity.Address(s.fed.InstanceID(), dave.UID)

	one := `{"notifications":[{"to":"dave","title":"Dinner at 7","body":"Kim added it to Friday","url":"/events/12","tag":"event-12"}]}`

	// Not without the grant.
	if w := do(t, h, "POST", "/app/v1/notify", one, withBearer(hub)); w.Code != http.StatusForbidden {
		t.Fatalf("without the grant: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "POST", "/app/v1/notify", one); w.Code != http.StatusUnauthorized {
		t.Fatalf("without a token: %d", w.Code)
	}
	spec.Uses = []string{apps.UsesNotify}
	withSpec(t, s, hubID, spec)

	w := do(t, h, "POST", "/app/v1/notify", one, withBearer(hub))
	if w.Code != http.StatusAccepted {
		t.Fatalf("notify: %d %s", w.Code, w.Body)
	}
	if r := decode(t, w); r["accepted"] != float64(1) || r["sent"] != float64(1) {
		t.Fatalf("answer: %v", r)
	}
	ps := pushed(1)
	if len(ps) != 1 || ps[0].Title != "Dinner at 7" || ps[0].Body != "Kim added it to Friday" || ps[0].URL != "https://hub.home.example/events/12" || ps[0].Tag != "app-hub-event-12" {
		t.Fatalf("pushed: %+v", ps)
	}

	// By address too; with no url it opens the app. Someone who turned
	// nothing on is accepted and not sent — and the answer names no one.
	body := `{"notifications":[{"to":"` + daveAddr + `","title":"By address"},{"to":"admin","title":"Nobody home"}]}`
	w = do(t, h, "POST", "/app/v1/notify", body, withBearer(hub))
	if r := decode(t, w); w.Code != http.StatusAccepted || r["accepted"] != float64(2) || r["sent"] != float64(1) {
		t.Fatalf("two people: %d %s", w.Code, w.Body)
	}
	ps = pushed(2)
	if len(ps) != 2 || ps[1].Title != "By address" || ps[1].URL != "https://hub.home.example" || ps[1].Tag != "app-hub" {
		t.Fatalf("pushed: %+v", ps)
	}

	// What an app may not say.
	for name, body := range map[string]string{
		"nothing":                 `{"notifications":[]}`,
		"no title":                `{"notifications":[{"to":"dave","title":" "}]}`,
		"someone else's page":     `{"notifications":[{"to":"dave","title":"x","url":"https://evil.example/x"}]}`,
		"another app's page":      `{"notifications":[{"to":"dave","title":"x","url":"https://feed.home.example/x"}]}`,
		"a scheme-relative link":  `{"notifications":[{"to":"dave","title":"x","url":"//evil.example/x"}]}`,
		"a plain-http page":       `{"notifications":[{"to":"dave","title":"x","url":"http://hub.home.example/x"}]}`,
		"another household's own": `{"notifications":[{"to":"person:01ARZ3NDEKTSV4RRFFQ69G5FAV/01ARZ3NDEKTSV4RRFFQ69G5FAV","title":"x"}]}`,
		"no one":                  `{"notifications":[{"to":"","title":"x"}]}`,
	} {
		if w := do(t, h, "POST", "/app/v1/notify", body, withBearer(hub)); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if n := len(pushed(2)); n != 2 {
		t.Fatalf("a refused call still pushed: %d", n)
	}
	// Its own host, spelled out, is fine.
	ok := `{"notifications":[{"to":"dave","title":"x","url":"https://hub.home.example/y?z=1"}]}`
	if w := do(t, h, "POST", "/app/v1/notify", ok, withBearer(hub)); w.Code != http.StatusAccepted {
		t.Fatalf("its own host: %d %s", w.Code, w.Body)
	}
	if ps = pushed(3); len(ps) != 3 || ps[2].URL != "https://hub.home.example/y?z=1" {
		t.Fatalf("pushed: %+v", ps)
	}
}
