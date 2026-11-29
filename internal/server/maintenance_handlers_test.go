package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/maintenance"
	"gitea.lan/matthew/fog/internal/store"
	"gitea.lan/matthew/fog/internal/vault"
)

func TestMaintenanceProviderNeverReturnsTheKey(t *testing.T) {
	_, h := newTestServer(t)
	c := setup(t, h)
	w := do(t, h, "PUT", "/api/maintenance/provider", `{"apiKey":"sk-ant-secret","model":"claude-sonnet-5-5"}`, withCookie(c), withOrigin("http://example.com"))
	if w.Code != http.StatusOK {
		t.Fatalf("put: %d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "sk-ant-secret") {
		t.Fatal("the key came back in the answer")
	}
	var p struct {
		Model  string `json:"model"`
		KeySet bool   `json:"keySet"`
	}
	json.Unmarshal(w.Body.Bytes(), &p)
	if !p.KeySet || p.Model != "claude-sonnet-5-5" {
		t.Fatalf("provider = %+v", p)
	}
	if w := do(t, h, "PUT", "/api/maintenance/provider", `{"glassUrl":"file:///etc"}`, withCookie(c), withOrigin("http://example.com")); w.Code != http.StatusBadRequest {
		t.Fatalf("bad url: %d", w.Code)
	}
	if w := do(t, h, "GET", "/api/maintenance/provider", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("signed out: %d", w.Code)
	}
}

// Maintenance starts off, refuses new cases while off, and a PUT changes
// only the fields it names.
func TestMaintenanceSettingsSwitch(t *testing.T) {
	_, h := newTestServer(t)
	c := setup(t, h)
	opts := []func(*http.Request){withCookie(c), withOrigin("http://example.com")}
	type settings struct {
		Enabled         bool `json:"enabled"`
		AutoInvestigate bool `json:"autoInvestigate"`
	}
	read := func(w interface{ Bytes() []byte }) settings {
		var s settings
		json.Unmarshal(w.Bytes(), &s)
		return s
	}

	w := do(t, h, "GET", "/api/maintenance/settings", "", opts...)
	if w.Code != http.StatusOK || read(w.Body) != (settings{}) {
		t.Fatalf("default: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "POST", "/api/maintenance/cases", `{"source":"issue:1","kind":"fix"}`, opts...); w.Code != http.StatusConflict {
		t.Fatalf("open case while off: %d %s", w.Code, w.Body)
	}

	do(t, h, "PUT", "/api/maintenance/settings", `{"enabled":true}`, opts...)
	w = do(t, h, "PUT", "/api/maintenance/settings", `{"autoInvestigate":true}`, opts...)
	if got := read(w.Body); got != (settings{Enabled: true, AutoInvestigate: true}) {
		t.Fatalf("after two partial puts: %+v", got)
	}
	w = do(t, h, "PUT", "/api/maintenance/settings", `{"enabled":false}`, opts...)
	if got := read(w.Body); got != (settings{AutoInvestigate: true}) {
		t.Fatalf("after turning off: %+v", got)
	}
}

// Handing over needs a Devop to hand to: without one the switch still
// saves, the settings say there is none, and a hand-over is refused.
func TestHandingOverNeedsADevop(t *testing.T) {
	_, h := newTestServer(t)
	c := setup(t, h)
	opts := []func(*http.Request){withCookie(c), withOrigin("http://example.com")}
	w := do(t, h, "PUT", "/api/maintenance/settings", `{"handOff":true}`, opts...)
	var s struct {
		HandOff bool `json:"handOff"`
		Devop   bool `json:"devop"`
	}
	json.Unmarshal(w.Body.Bytes(), &s)
	if w.Code != http.StatusOK || !s.HandOff || s.Devop {
		t.Fatalf("settings: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "POST", "/api/maintenance/handoffs", `{"source":"error:1"}`, opts...); w.Code != http.StatusConflict {
		t.Fatalf("hand over with no Devop: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "GET", "/api/maintenance/handoffs", "", opts...); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "DELETE", "/api/maintenance/handoffs/9", "", opts...); w.Code != http.StatusNotFound {
		t.Fatalf("take back nothing: %d %s", w.Code, w.Body)
	}
}

func TestDevopsRefusalSaysWhatDevopSaid(t *testing.T) {
	resp := &http.Response{Status: "422 Unprocessable Content", StatusCode: 422}
	err := devopRefusal(resp, []byte(`{"errors":["title is required","severity is one of critical, warning, notice"]}`))
	if err.Error() != "Devop: title is required" {
		t.Fatalf("err = %v", err)
	}
	var nf maintenance.NotFound
	if errors.As(err, &nf) && nf.NotFound() {
		t.Fatal("a 422 read as a 404")
	}
	err = devopRefusal(&http.Response{Status: "404 Not Found", StatusCode: 404}, nil)
	if !errors.As(err, &nf) || !nf.NotFound() || err.Error() != "Devop answered 404 Not Found" {
		t.Fatalf("err = %v", err)
	}
}

// The mechanic connects itself to think as fog connects an app: think mints
// a key for "fog", which stays in the vault, and takes it back on disconnect.
func TestTheMechanicConnectsToThinkWithAKeyOfItsOwn(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, h)
	as := []func(*http.Request){withCookie(c), withOrigin("http://example.com")}
	view := func(w *httptest.ResponseRecorder) (p maintenance.Provider) {
		t.Helper()
		if w.Code != http.StatusOK {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		json.Unmarshal(w.Body.Bytes(), &p)
		return p
	}
	if p := view(do(t, h, "GET", "/api/maintenance/provider", "", as...)); p.Think != maintenance.ThinkAbsent || p.Ready {
		t.Fatalf("with no think: %+v", p)
	}
	if w := do(t, h, "POST", "/api/maintenance/provider/think", "", as...); w.Code != http.StatusBadRequest {
		t.Fatalf("nothing to connect to: %d %s", w.Code, w.Body)
	}

	var asked []string
	think := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		asked = append(asked, r.Method+" "+r.URL.Path+" "+string(body)+" "+r.Header.Get("Authorization"))
		switch {
		case r.Method == "POST" && r.URL.Path == "/fog/integrations":
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `{"id":"7","secrets":{"THINK_API_KEY":"tfk_for_fog"}}`)
		case r.Method == "DELETE" && r.URL.Path == "/fog/integrations/7":
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(think.Close)
	id, _ := appWithToken(t, s, "think")
	withSpec(t, s, id, apps.AppSpec{Routes: []apps.Route{{Port: 8080}}, Connection: &apps.Connection{Port: 8081,
		Offers: []apps.Offer{{ID: "compute", Title: "AI models", Env: map[string]string{"THINK_URL": "{{url}}"}, Secrets: []string{"THINK_API_KEY"}}}}})
	s.store.SetAppCurrentRev(id, 1)
	s.store.SetAppDesiredState(id, "running")
	s.appGrantEndpointFn = func(context.Context, *store.App) (string, string, error) { return think.URL, "apptoken-think", nil }

	if p := view(do(t, h, "GET", "/api/maintenance/provider", "", as...)); p.Think != maintenance.ThinkAvailable || p.Ready {
		t.Fatalf("installed, not connected: %+v", p)
	}
	w := do(t, h, "POST", "/api/maintenance/provider/think", "", as...)
	if p := view(w); p.Think != maintenance.ThinkConnected || !p.Ready || p.KeySet {
		t.Fatalf("connected: %+v", p)
	}
	if strings.Contains(w.Body.String(), "tfk_for_fog") {
		t.Fatal("think's key came back in the answer")
	}
	if len(asked) != 1 || asked[0] != `POST /fog/integrations {"consumer":"fog","offer":"compute"} Bearer apptoken-think` {
		t.Fatalf("think was asked: %v", asked)
	}
	if key, err := (vault.Secrets{Store: s.store, Vault: s.vault}).Get(0, maintenance.SecretThinkKey); err != nil || key != "tfk_for_fog" {
		t.Fatalf("the key is the vault's: %q %v", key, err)
	}
	if base, err := (thinkLink{s}).Base(context.Background()); err != nil || base != think.URL {
		t.Fatalf("where the mechanic asks think: %q %v", base, err)
	}

	if p := view(do(t, h, "DELETE", "/api/maintenance/provider/think", "", as...)); p.Think != maintenance.ThinkAvailable || p.Ready {
		t.Fatalf("disconnected: %+v", p)
	}
	if len(asked) != 2 || !strings.HasPrefix(asked[1], "DELETE /fog/integrations/7 ") {
		t.Fatalf("think takes its key back: %v", asked)
	}
}
