package apps

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"gitea.lan/matthew/fog/internal/store"
	"gitea.lan/matthew/fog/internal/store/storetest"
)

// An offer's {{public_url}} is where people open the provider. It is set at
// each deploy of the consumer, from the offer as it stands now, so a
// connection made before the offer named it gets it too and it follows the
// domain; the operator's own value for the name stays, and a provider with
// no address under a domain sets nothing.
func TestIntegrationEnvSetsWherePeopleOpenTheProvider(t *testing.T) {
	st, err := storetest.Open(filepath.Join(t.TempDir(), "fog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	mk := func(name string, spec AppSpec) *store.App {
		t.Helper()
		app, err := st.CreateApp(name)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(spec)
		if _, err := st.CreateRevision(app.ID, string(raw), "", "test"); err != nil {
			t.Fatal(err)
		}
		return app
	}
	fin := mk("fin", AppSpec{Source: Source{Type: "image", Image: "fin"}, Routes: []Route{{Port: 80, Host: "money"}}})
	// Fin's repo declares the offer; the connection below was recorded
	// with FIN_URL alone, before the offer named a public address.
	declared := &Declared{Offers: []Offer{{ID: "finance", Title: "Finances", Secrets: []string{"FIN_API_TOKEN"},
		Env: map[string]string{"FIN_URL": "{{url}}", "FIN_PUBLIC_URL": "{{public_url}}", "FIN_DOCS": "{{public_url}}/docs"}}}}
	if err := st.SetAppIntegrations(fin.ID, declared.JSON()); err != nil {
		t.Fatal(err)
	}
	mk("office", AppSpec{Source: Source{Type: "image", Image: "office"}, // no route: nowhere to open it
		Connection: &Connection{Port: 80, Offers: []Offer{{ID: "documents", Title: "Documents",
			Env: map[string]string{"OFFICE_PUBLIC_URL": "{{public_url}}"}, Secrets: []string{"OFFICE_API_TOKEN"}}}}})
	spec := AppSpec{Source: Source{Type: "image", Image: "cometh"},
		Wants: []Want{{Offer: "fin/finance", As: map[string]string{"FIN_DOCS": "LEDGER_DOCS"}}, {Offer: "office/documents"}}}
	cometh := mk("cometh", spec)
	for _, in := range []store.Integration{
		{Provider: "fin", Offer: "finance", RemoteID: "a", Env: []string{"FIN_URL"}},
		{Provider: "office", Offer: "documents", RemoteID: "b"},
		{Provider: "fin", Offer: "gone", RemoteID: "c"},
		{Provider: "nobody", Offer: "x", RemoteID: "d"},
	} {
		in.AppID = cometh.ID
		if err := st.CreateIntegration(&in); err != nil {
			t.Fatal(err)
		}
	}
	e := &Engine{Store: st}

	env := map[string]string{"FIN_URL": "http://fin"}
	var log strings.Builder
	e.integrationEnv(cometh, &spec, env, "home.test", &log)
	if env["FIN_PUBLIC_URL"] != "https://money.home.test" || env["LEDGER_DOCS"] != "https://money.home.test/docs" {
		t.Errorf("fin's public address not set under the names cometh reads: %+v", env)
	}
	if _, ok := env["FIN_DOCS"]; ok {
		t.Errorf("a renamed variable was set under the offer's name too: %+v", env)
	}
	if _, ok := env["OFFICE_PUBLIC_URL"]; ok || !strings.Contains(log.String(), "OFFICE_PUBLIC_URL") {
		t.Errorf("office has no address: want nothing set and the log to say so, got %+v, %q", env, log.String())
	}
	if env["FIN_URL"] != "http://fin" {
		t.Errorf("FIN_URL changed: %q", env["FIN_URL"])
	}

	// What the operator set by hand wins.
	env = map[string]string{"FIN_PUBLIC_URL": "https://fin.example.org"}
	e.integrationEnv(cometh, &spec, env, "home.test", nil)
	if env["FIN_PUBLIC_URL"] != "https://fin.example.org" {
		t.Errorf("the operator's FIN_PUBLIC_URL was overwritten: %q", env["FIN_PUBLIC_URL"])
	}

	// No domain: nothing to open fin at, so nothing is set — and a template
	// an older fog left in the spec is not passed on as a value.
	env = map[string]string{"FIN_PUBLIC_URL": "{{public_url}}"}
	e.integrationEnv(cometh, &spec, env, "", nil)
	if len(env) != 0 {
		t.Errorf("without a domain nothing should be set, got %+v", env)
	}
}
