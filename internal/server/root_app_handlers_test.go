package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"gitea.lan/matthew/fog/internal/store"
)

// The domain can be sent to an app with an address, and to nothing; not to
// an app with no route, one that doesn't exist, or past an app whose own
// address is the domain.
func TestRootAppChoice(t *testing.T) {
	t.Parallel()

	srv, h := newTestServer(t)
	c := setup(t, h)
	put := func(name, spec string) {
		a, err := srv.store.CreateApp(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := srv.store.CreateRevision(a.ID, spec, "", "t"); err != nil {
			t.Fatal(err)
		}
	}

	if w := do(t, h, "PUT", "/api/domain/root-app", `{"app":"stream"}`, withCookie(c)); w.Code != http.StatusBadRequest {
		t.Fatalf("no domain yet: want 400, got %d %s", w.Code, w.Body)
	}
	srv.store.SetSetting(store.SettingBaseDomain, "home.example.com")
	put("stream", `{"source":{"type":"image","image":"x"},"routes":[{"port":80}]}`)
	put("worker", `{"source":{"type":"image","image":"x"}}`)

	w := do(t, h, "GET", "/api/domain/root-app", "", withCookie(c))
	var res rootAppResponse
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || w.Code != http.StatusOK {
		t.Fatalf("get: %d %s", w.Code, w.Body)
	}
	if res.App != "" || len(res.Candidates) != 1 || res.Candidates[0] != (rootAppCandidate{Name: "stream", URL: "https://stream.home.example.com"}) {
		t.Fatalf("state: %+v", res)
	}

	for _, app := range []string{"worker", "nope"} {
		if w := do(t, h, "PUT", "/api/domain/root-app", `{"app":"`+app+`"}`, withCookie(c)); w.Code != http.StatusBadRequest {
			t.Errorf("%s: want 400, got %d %s", app, w.Code, w.Body)
		}
	}
	if v, _ := srv.store.GetSetting(store.SettingRootApp); v != "" {
		t.Fatalf("a refused choice was saved: %q", v)
	}

	if w := do(t, h, "PUT", "/api/domain/root-app", `{"app":"stream"}`, withCookie(c)); w.Code != http.StatusOK {
		t.Fatalf("choose stream: %d %s", w.Code, w.Body)
	}
	if v, _ := srv.store.GetSetting(store.SettingRootApp); v != "stream" {
		t.Fatalf("saved %q", v)
	}
	if w := do(t, h, "PUT", "/api/domain/root-app", `{"app":""}`, withCookie(c)); w.Code != http.StatusOK {
		t.Fatalf("choose none: %d %s", w.Code, w.Body)
	}
	if v, _ := srv.store.GetSetting(store.SettingRootApp); v != "" {
		t.Fatalf("saved %q", v)
	}

	put("site", `{"source":{"type":"image","image":"x"},"routes":[{"host":"home.example.com","port":80}]}`)
	if w := do(t, h, "PUT", "/api/domain/root-app", `{"app":"stream"}`, withCookie(c)); w.Code != http.StatusConflict {
		t.Fatalf("domain is site's: want 409, got %d %s", w.Code, w.Body)
	}

	if w := do(t, h, "PUT", "/api/domain/root-app", `{"app":""}`); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated: want 401, got %d", w.Code)
	}
}
