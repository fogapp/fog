package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/catalog"
	"gitea.lan/matthew/fog/internal/store"
)

// An app installed from the catalog keeps the entry it was made from, so
// Config can say what was changed here since and what the catalog asks for
// that the app lacks. ntfy's entry has a start command; here a save has
// dropped it, as one did to Paperclip.
func TestAppOriginSaysWhatChangedHereAndUpstream(t *testing.T) {
	t.Parallel()
	srv, h := newTestServer(t)
	c := setup(t, h)
	entry, ok := srv.catalogEntry("fog-catalog", "ntfy")
	if !ok || len(entry.Spec.Command) == 0 {
		t.Fatalf("the seed catalog's ntfy entry has no command to lose: %+v", entry.Spec)
	}
	app, err := srv.store.CreateApp("push")
	if err != nil {
		t.Fatal(err)
	}
	// The entry as the catalog had it on the day: without the health check
	// it has now, so the catalog has moved since.
	original := entry.Spec
	original.Health = nil
	srv.recordOrigin("push", store.AppOrigin{Kind: "catalog", Catalog: "fog-catalog", Entry: "ntfy"}, original)

	current := original
	current.Command = nil
	current.Env = map[string]string{"NTFY_BASE_URL": "https://push.example"}
	raw, _ := json.Marshal(current)
	if _, err := srv.store.CreateRevision(app.ID, string(raw), "", "test"); err != nil {
		t.Fatal(err)
	}

	w := do(t, h, "GET", "/api/apps/push/origin", "", withCookie(c))
	if w.Code != http.StatusOK {
		t.Fatalf("origin: %d %s", w.Code, w.Body)
	}
	var got appOriginView
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Kind != "catalog" || got.Catalog != "fog-catalog" || got.Entry != "ntfy" || got.InstalledAt == "" {
		t.Errorf("origin = %+v", got)
	}
	for _, want := range []apps.SpecChange{{Section: "command", What: "removed"}, {Section: "env", Item: "NTFY_BASE_URL", What: "added"}} {
		if !slices.Contains(got.Edits, want) {
			t.Errorf("edits lack %+v: %+v", want, got.Edits)
		}
	}
	up := got.Upstream
	if up == nil || up.From != "catalog" || up.Guessed || up.Label != "fog-catalog · ntfy" {
		t.Fatalf("upstream = %+v", up)
	}
	if !slices.Contains(up.Since, apps.SpecChange{Section: "health", What: "added"}) || len(up.Since) != 1 {
		t.Errorf("since = %+v", up.Since)
	}
	if !slices.Contains(up.Behind, apps.ManifestChange{Section: "command", What: "added"}) ||
		!slices.Contains(up.Behind, apps.ManifestChange{Section: "health", What: "added"}) {
		t.Errorf("behind = %+v", up.Behind)
	}

	// Compare, with nothing pasted, reads the catalog entry: the command
	// comes back and what was added here stays.
	w = do(t, h, "POST", "/api/apps/push/manifest", `{}`, withCookie(c))
	if w.Code != http.StatusOK {
		t.Fatalf("merge: %d %s", w.Code, w.Body)
	}
	var merged manifestMerge
	if err := json.Unmarshal(w.Body.Bytes(), &merged); err != nil {
		t.Fatal(err)
	}
	if merged.From != "catalog" || !slices.Equal(merged.Spec.Command, entry.Spec.Command) || merged.Spec.Env["NTFY_BASE_URL"] == "" {
		t.Errorf("merge = %+v", merged)
	}

	// The scanner is told the same manifest; an app with no record is not.
	if spec, label, ok := srv.CatalogManifest(*app, &current); !ok || label != "fog-catalog · ntfy" || len(spec.Command) == 0 {
		t.Errorf("CatalogManifest = %+v %q %v", spec, label, ok)
	}
}

// An app from before origins were kept: fog can match it to the catalog by
// name and image, says that it is a guess, and claims no edits.
func TestAppOriginGuessesTheCatalogEntryByName(t *testing.T) {
	t.Parallel()
	srv, h := newTestServer(t)
	c := setup(t, h)
	entry, _ := srv.catalogEntry("fog-catalog", "ntfy")
	for name, image := range map[string]string{"ntfy": imageRepo(entry.Spec.Source.Image) + ":v2", "other": "example/other:1"} {
		app, err := srv.store.CreateApp(name)
		if err != nil {
			t.Fatal(err)
		}
		spec, _ := json.Marshal(apps.AppSpec{Source: apps.Source{Type: "image", Image: image}})
		if _, err := srv.store.CreateRevision(app.ID, string(spec), "", "test"); err != nil {
			t.Fatal(err)
		}
	}
	var got appOriginView
	w := do(t, h, "GET", "/api/apps/ntfy/origin", "", withCookie(c))
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%d %s %v", w.Code, w.Body, err)
	}
	if got.Kind != "" || got.Edits != nil || got.Upstream == nil || !got.Upstream.Guessed || got.Upstream.Since != nil {
		t.Errorf("guessed origin = %+v upstream %+v", got, got.Upstream)
	}
	if !slices.Contains(got.Upstream.Behind, apps.ManifestChange{Section: "command", What: "added"}) {
		t.Errorf("behind = %+v", got.Upstream.Behind)
	}
	app, _ := srv.store.AppByName("ntfy")
	if _, _, ok := srv.CatalogManifest(*app, &apps.AppSpec{Source: apps.Source{Type: "image", Image: entry.Spec.Source.Image}}); ok {
		t.Error("a guess is not grounds for an issue")
	}

	got = appOriginView{}
	w = do(t, h, "GET", "/api/apps/other/origin", "", withCookie(c))
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Kind != "" || got.Upstream != nil {
		t.Errorf("an app no catalog lists: %s", w.Body)
	}
	if w := do(t, h, "POST", "/api/apps/other/manifest", `{}`, withCookie(c)); w.Code != http.StatusBadRequest {
		t.Errorf("nothing to read: %d %s", w.Code, w.Body)
	}
}

// A secret a catalog entry only offers is declared at install only when it
// was given a value, so one the app lacks is neither removed nor missing.
func TestAsInstalledLeavesOutOptionalSecretsTheAppLacks(t *testing.T) {
	spec := apps.AppSpec{Secrets: []string{"AUTH", "ANTHROPIC_API_KEY", "OPENAI_API_KEY"}}
	options := []catalog.Option{
		{Key: "auth", Target: "secret:AUTH", Required: true},
		{Key: "a", Target: "secret:ANTHROPIC_API_KEY"},
		{Key: "o", Target: "secret:OPENAI_API_KEY"},
	}
	got := asInstalled(spec, options, &apps.AppSpec{Secrets: []string{"OPENAI_API_KEY"}})
	if !slices.Equal(got.Secrets, []string{"AUTH", "OPENAI_API_KEY"}) {
		t.Errorf("secrets = %v", got.Secrets)
	}
	if len(spec.Secrets) != 3 {
		t.Errorf("the entry's own list was changed: %v", spec.Secrets)
	}
}
