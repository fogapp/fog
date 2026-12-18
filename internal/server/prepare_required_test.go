package server

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/store"
)

// A SABnzbd installed before its catalog entry declared a connection, as
// the household's SearXNG was when Spot arrived: the app has everything
// the entry has now but that.
func installedWithoutConnection(t *testing.T, s *Server) (int64, apps.AppSpec) {
	t.Helper()
	entry, ok := s.catalogEntry("fog-catalog", "sabnzbd")
	if !ok || entry.Spec.Connection == nil {
		t.Fatalf("the seed catalog's sabnzbd entry declares no connection: %+v", entry.Spec)
	}
	id, _ := appWithToken(t, s, "sabnzbd")
	old := entry.Spec
	old.Connection = nil
	old.Notes = "the operator's own note"
	old.MemoryLimit = "3g"
	withSpec(t, s, id, old)
	s.recordOrigin("sabnzbd", store.AppOrigin{Kind: "catalog", Catalog: "fog-catalog", Entry: "sabnzbd"}, old)
	return id, entry.Spec
}

// Installing an app that requires one already installed gives that one the
// connection its catalog entry declares, and nothing else of the entry:
// the requiring app is told where it is from its first request.
func TestInstallPreparesTheAppItRequires(t *testing.T) {
	t.Parallel()
	s, _ := newTestServer(t)
	s.engine = &apps.Engine{Store: s.store, Vault: s.vault}
	sabID, entry := installedWithoutConnection(t, s)
	before := latestSpec(t, s, sabID)

	finder := apps.AppSpec{Source: apps.Source{Type: "image", Image: "finder"}, Requires: []string{"sabnzbd"}}
	if got := s.prepares(&finder); !reflect.DeepEqual(got, []string{"sabnzbd"}) {
		t.Fatalf("prepares = %v, want sabnzbd", got)
	}
	req := createAppReq{Name: "finder", Spec: finder}
	if err := s.createApp(context.Background(), &req, "operator"); err != nil {
		t.Fatal(err)
	}

	after := latestSpec(t, s, sabID)
	if !reflect.DeepEqual(after.Connection, entry.Connection) {
		t.Fatalf("connection = %+v, want the entry's %+v", after.Connection, entry.Connection)
	}
	after.Connection = nil
	if a, b := mustJSON(t, after), mustJSON(t, before); a != b {
		t.Errorf("more than the connection changed:\n was %s\n now %s", b, a)
	}
	if got := s.prepares(&finder); len(got) != 0 {
		t.Errorf("prepares = %v once prepared", got)
	}
	// Prepared once: a second app that requires it writes no revision.
	rev, _, _ := apps.SpecAt(s.store, sabID, 0)
	s.prepareRequired(context.Background(), "other", &finder, "operator")
	if again, _, _ := apps.SpecAt(s.store, sabID, 0); again.Rev != rev.Rev {
		t.Errorf("prepared twice: revision %d, then %d", rev.Rev, again.Rev)
	}

	// What the requiring app is told: where it is.
	app, _ := s.store.AppByName("finder")
	c, err := s.connectionFor("sabnzbd", latestSpec(t, s, app.ID))
	if err != nil || c.URL == "" || c.Problem == "offers no connection" {
		t.Errorf("connection = %+v, %v", c, err)
	}
}

// An app held for review prepares nothing until somebody has agreed to it;
// a save that comes to require an app prepares it as an install does.
func TestPreparingWaitsForReviewAndFollowsASave(t *testing.T) {
	t.Parallel()
	s, _ := newTestServer(t)
	s.engine = &apps.Engine{Store: s.store, Vault: s.vault}
	sabID, _ := installedWithoutConnection(t, s)

	req := createAppReq{Name: "finder", Review: true,
		Spec: apps.AppSpec{Source: apps.Source{Type: "image", Image: "finder"}, Requires: []string{"sabnzbd"}}}
	if err := s.createApp(context.Background(), &req, "operator"); err != nil {
		t.Fatal(err)
	}
	s.onSpecChanged(context.Background(), "finder")
	if latestSpec(t, s, sabID).Connection != nil {
		t.Fatal("an app nobody has reviewed prepared the app it requires")
	}

	// A requirement added by a save of an app that is nobody's to review.
	plain := apps.AppSpec{Source: apps.Source{Type: "image", Image: "plain"}}
	if err := s.engine.Create(context.Background(), "plain", &plain, nil, "operator"); err != nil {
		t.Fatal(err)
	}
	plain.Requires = []string{"sabnzbd"}
	if err := s.engine.UpdateSpec(context.Background(), "plain", &plain, nil, "requires sabnzbd", "operator"); err != nil {
		t.Fatal(err)
	}
	s.onSpecChanged(context.Background(), "plain")
	if latestSpec(t, s, sabID).Connection == nil {
		t.Error("a save that came to require an app left it unprepared")
	}
}

// An app with no catalog entry, or one whose entry declares no connection,
// is left as it is.
func TestNothingToPrepareWithoutAnEntrysConnection(t *testing.T) {
	t.Parallel()
	s, _ := newTestServer(t)
	s.engine = &apps.Engine{Store: s.store, Vault: s.vault}
	id, _ := appWithToken(t, s, "homemade")
	withSpec(t, s, id, apps.AppSpec{Source: apps.Source{Type: "image", Image: "homemade"}})
	spec := apps.AppSpec{Requires: []string{"homemade", "absent"}}
	if got := s.prepares(&spec); len(got) != 0 {
		t.Errorf("prepares = %v", got)
	}
	if got := s.prepareRequired(context.Background(), "finder", &spec, "operator"); len(got) != 0 {
		t.Errorf("prepared %v", got)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
