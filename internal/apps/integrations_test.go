package apps

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gitea.lan/matthew/fog/internal/build"
	"gitea.lan/matthew/fog/internal/store"
)

const glassRepoYAML = `
gettingStarted: hi
integrations:
  offers:
    - id: telemetry
      title: Telemetry
      env:
        GLASS_URL: "{{url}}"
      secrets: [GLASS_API_KEY]
    - id: read
      title: Read access
      consent: true
      env: { GLASS_READ_URL: "{{url}}" }
      secrets: [GLASS_READ_TOKEN]
  wants:
    - offer: hub/calendar
      as: { HUB_TOKEN: GLASS_HUB_TOKEN }
`

// A repo's fog.yaml, as the build reads it, becomes the declaration fog
// records at deploy.
func TestDeclaredFromRepoManifest(t *testing.T) {
	dir := t.TempDir()
	repo := filepath.Join(dir, "builds", "glass", "repo")
	os.MkdirAll(repo, 0o755)
	os.WriteFile(filepath.Join(repo, "fog.yaml"), []byte(glassRepoYAML), 0o644)
	m := (&build.Builder{DataDir: dir}).ReadRepoManifest("glass")

	d, err := DeclaredFrom(m.Integrations)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Offers) != 2 || !d.Offers[1].Consent || d.Offers[0].Env["GLASS_URL"] != URLTemplate ||
		!slices.Equal(d.Offers[1].Secrets, []string{"GLASS_READ_TOKEN"}) {
		t.Fatalf("offers: %+v", d.Offers)
	}
	if len(d.Wants) != 1 || d.Wants[0].As["HUB_TOKEN"] != "GLASS_HUB_TOKEN" {
		t.Fatalf("wants: %+v", d.Wants)
	}
	if again := ParseDeclared(d.JSON()); again == nil || len(again.Offers) != 2 {
		t.Fatalf("round trip: %+v", again)
	}

	if d, err := DeclaredFrom(nil); d != nil || err != nil || d.JSON() != "" {
		t.Fatalf("no block: %v %v", d, err)
	}
	for name, raw := range map[string]map[string]any{
		"misspelt field": {"offers": []any{map[string]any{"id": "x", "title": "X", "secret": []any{"K"}}}},
		"bad offer":      {"offers": []any{map[string]any{"id": "x", "title": "X"}}},
		"bad want":       {"wants": []any{map[string]any{"offer": "glass"}}},
	} {
		if _, err := DeclaredFrom(raw); err == nil || !strings.HasPrefix(err.Error(), "integrations: ") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The spec is the operator's: its connection's address and any offer or
// want it makes under the same name win over the repo's.
func TestEffectiveConnectionAndWants(t *testing.T) {
	d := &Declared{
		Offers: []Offer{{ID: "telemetry", Title: "From the repo", Secrets: []string{"K"}}, {ID: "read", Title: "Read", Secrets: []string{"R"}}},
		Wants:  []Want{{Offer: "hub/calendar"}, {Offer: "glass/read", As: map[string]string{"R": "FROM_REPO"}}},
	}
	bare := &AppSpec{Routes: []Route{{Port: 3000}}}
	c := EffectiveConnection(bare, d)
	if c == nil || c.Port != 3000 || len(c.Offers) != 2 || c.ConnectionURL("glass") != "http://glass:3000" {
		t.Fatalf("no connection in the spec: %+v", c)
	}
	if bare.Connection != nil {
		t.Fatal("the spec must not be changed")
	}

	edited := &AppSpec{Connection: &Connection{Port: 80, Offers: []Offer{{ID: "telemetry", Title: "Operator's", Secrets: []string{"K"}}}},
		Wants: []Want{{Offer: "glass/read", As: map[string]string{"R": "MINE"}}}}
	c = EffectiveConnection(edited, d)
	if c.Port != 80 || len(c.Offers) != 2 || c.Offer("telemetry").Title != "Operator's" || len(edited.Connection.Offers) != 1 {
		t.Fatalf("spec offers win, spec untouched: %+v", c)
	}
	w := EffectiveWants(edited, d)
	if len(w) != 2 || FindWant(w, "glass", "read").Name("R") != "MINE" || FindWant(w, "hub", "calendar") == nil {
		t.Fatalf("wants: %+v", w)
	}

	d.Wants = append(d.Wants, Want{App: "sabnzbd"}, Want{App: "glass", Capabilities: []string{"from the repo"}})
	edited.Wants = append(edited.Wants, Want{App: "glass"})
	w = EffectiveWants(edited, d)
	if len(w) != 4 || w[1].App != "glass" || len(w[1].Capabilities) != 0 || w[3].Provider() != "sabnzbd" || w[3].OfferID() != "" {
		t.Fatalf("app wants: %+v", w)
	}

	if EffectiveConnection(edited, nil) != edited.Connection || EffectiveConnection(bare, nil) != nil {
		t.Fatal("nothing declared: the spec's connection as it is")
	}
}

const denRepoYAML = `
integrations:
  wants:
    - offer: herald/notify
      signals:
        - id: laundry.done
          title: Laundry finished
          blurb: The washer finished its cycle.
          urgency: active
        - id: door_open-2
          title: Door left open
    - app: stream
`

// A want's signals are read from the repo's fog.yaml, recorded with the
// declaration, and travel with the want that wins: the spec's, when it
// names the same offer.
func TestDeclaredSignals(t *testing.T) {
	dir := t.TempDir()
	repo := filepath.Join(dir, "builds", "homehub", "repo")
	os.MkdirAll(repo, 0o755)
	os.WriteFile(filepath.Join(repo, "fog.yaml"), []byte(denRepoYAML), 0o644)
	d, err := DeclaredFrom((&build.Builder{DataDir: dir}).ReadRepoManifest("homehub").Integrations)
	if err != nil {
		t.Fatal(err)
	}
	want := []Signal{
		{ID: "laundry.done", Title: "Laundry finished", Blurb: "The washer finished its cycle.", Urgency: "active"},
		{ID: "door_open-2", Title: "Door left open"},
	}
	if len(d.Wants) != 2 || !slices.Equal(d.Wants[0].Signals, want) || d.Wants[1].Signals != nil {
		t.Fatalf("wants: %+v", d.Wants)
	}
	again := ParseDeclared(d.JSON())
	if again == nil || !slices.Equal(again.Wants[0].Signals, want) {
		t.Fatalf("round trip: %+v", again)
	}

	if w := FindWant(EffectiveWants(&AppSpec{}, d), "herald", "notify"); w == nil || !slices.Equal(w.Signals, want) {
		t.Fatalf("the repo's want: %+v", w)
	}
	mine := []Signal{{ID: "mine", Title: "The operator's"}}
	spec := &AppSpec{Wants: []Want{{Offer: "herald/notify", Signals: mine}}}
	if w := FindWant(EffectiveWants(spec, d), "herald", "notify"); !slices.Equal(w.Signals, mine) {
		t.Fatalf("the spec's want wins, signals and all: %+v", w)
	}
	spec.Wants[0].Signals = nil
	if w := FindWant(EffectiveWants(spec, d), "herald", "notify"); len(w.Signals) != 0 {
		t.Fatalf("the spec's want declares none, so none: %+v", w)
	}
}

func TestSignalValidation(t *testing.T) {
	ok := Signal{ID: "laundry.done", Title: "Laundry finished"}
	with := func(change func(*Signal)) []Signal {
		s := ok
		change(&s)
		return []Signal{s}
	}
	many := func(n int) []Signal {
		out := make([]Signal, n)
		for i := range out {
			out[i] = Signal{ID: fmt.Sprintf("s%d", i), Title: "T"}
		}
		return out
	}
	for name, signals := range map[string][]Signal{
		"plain":          {ok},
		"every field":    {{ID: "a.b_c-d.9", Title: "T", Blurb: "B", Urgency: "time-sensitive"}},
		"longest id":     with(func(s *Signal) { s.ID = strings.Repeat("a", 64) }),
		"longest title":  with(func(s *Signal) { s.Title = strings.Repeat("é", 80) }),
		"longest blurb":  with(func(s *Signal) { s.Blurb = strings.Repeat("é", 200) }),
		"longest urgent": with(func(s *Signal) { s.Urgency = strings.Repeat("a", 32) }),
		"a hundred":      many(100),
	} {
		if err := validateWants([]Want{{Offer: "herald/notify", Signals: signals}}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, signals := range map[string][]Signal{
		"no id":             with(func(s *Signal) { s.ID = "" }),
		"capital in id":     with(func(s *Signal) { s.ID = "Laundry.done" }),
		"space in id":       with(func(s *Signal) { s.ID = "laundry done" }),
		"id ends in a dot":  with(func(s *Signal) { s.ID = "laundry." }),
		"id starts with -":  with(func(s *Signal) { s.ID = "-laundry" }),
		"two joiners":       with(func(s *Signal) { s.ID = "laundry..done" }),
		"id too long":       with(func(s *Signal) { s.ID = strings.Repeat("a", 65) }),
		"no title":          with(func(s *Signal) { s.Title = "" }),
		"blank title":       with(func(s *Signal) { s.Title = "  " }),
		"title too long":    with(func(s *Signal) { s.Title = strings.Repeat("a", 81) }),
		"blurb too long":    with(func(s *Signal) { s.Blurb = strings.Repeat("a", 201) }),
		"urgency capital":   with(func(s *Signal) { s.Urgency = "Active" }),
		"urgency digit":     with(func(s *Signal) { s.Urgency = "p1" }),
		"urgency leading -": with(func(s *Signal) { s.Urgency = "-active" }),
		"urgency too long":  with(func(s *Signal) { s.Urgency = strings.Repeat("a", 33) }),
		"same id twice":     {ok, ok},
		"too many":          many(101),
	} {
		if err := validateWants([]Want{{Offer: "herald/notify", Signals: signals}}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// The same id under two wants is two providers' business.
	if err := validateWants([]Want{{Offer: "herald/notify", Signals: []Signal{ok}}, {Offer: "glass/monitoring", Signals: []Signal{ok}}}); err != nil {
		t.Errorf("one id, two wants: %v", err)
	}
	if err := validateWants([]Want{{App: "herald", Signals: []Signal{ok}}}); err == nil || !strings.Contains(err.Error(), "signals") {
		t.Errorf("signals on an app want: %v", err)
	}
	raw := map[string]any{"wants": []any{map[string]any{"offer": "herald/notify",
		"signals": []any{map[string]any{"id": "x", "title": "X", "urgent": true}}}}}
	if _, err := DeclaredFrom(raw); err == nil {
		t.Error("a misspelt signal field was accepted")
	}
}

// The end of a deploy hands the engine's SyncSignals hook what the repo
// declared before and declares now, and writes what it answers into the
// deploy's log as warnings: nothing it says can fail the deploy.
func TestDeploySyncsSignalsAsWarnings(t *testing.T) {
	app := &store.App{Name: "homehub"}
	spec := &AppSpec{}
	was, now := &Declared{}, &Declared{}
	var log strings.Builder

	(&Engine{}).syncSignals(context.Background(), app, spec, was, now, &log)
	if log.Len() != 0 {
		t.Fatalf("no hook, nothing to say: %q", log.String())
	}

	e := &Engine{SyncSignals: func(_ context.Context, a *store.App, s *AppSpec, w, n *Declared) []string {
		if a != app || s != spec || w != was || n != now {
			t.Errorf("hook called with %v %v %v %v", a, s, w, n)
		}
		return nil
	}}
	e.syncSignals(context.Background(), app, spec, was, now, &log)
	if log.Len() != 0 {
		t.Fatalf("every provider told: %q", log.String())
	}

	e.SyncSignals = func(context.Context, *store.App, *AppSpec, *Declared, *Declared) []string {
		return []string{"herald wasn't told which signals homehub sends: it couldn't be reached"}
	}
	e.syncSignals(context.Background(), app, spec, was, now, &log)
	if log.String() != "WARNING: herald wasn't told which signals homehub sends: it couldn't be reached\n" {
		t.Fatalf("log: %q", log.String())
	}
}
