package apps

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gitea.lan/matthew/fog/internal/build"
	"gitea.lan/matthew/fog/internal/dockerx"
)

func requiresEngine(t *testing.T) *Engine {
	t.Helper()
	t.Setenv("DOCKER_SOCK", filepath.Join(t.TempDir(), "none.sock"))
	e := reviewEngine(t)
	e.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	e.Docker = dockerx.New()
	e.Builder = &build.Builder{DataDir: t.TempDir()}
	return e
}

// An app that requires another is refused while that one is missing, and
// from its first revision is connected to it: in uses, so fog hands it the
// connection, and in reach, so the network lets it through.
func TestRequiredAppMustBeInstalledAndIsConnected(t *testing.T) {
	e := requiresEngine(t)
	ctx := context.Background()
	spot := func() *AppSpec {
		return &AppSpec{Source: Source{Type: "image", Image: "spot:1"}, Requires: []string{"searxng"}}
	}
	err := e.Create(ctx, "spot", spot(), nil, "admin")
	if err == nil || !strings.Contains(err.Error(), "spot needs searxng, which isn't installed") {
		t.Fatalf("created without what it requires: %v", err)
	}
	if _, err := e.Store.AppByName("spot"); err == nil {
		t.Fatal("the refused app holds its name")
	}

	searxng := &AppSpec{Source: Source{Type: "image", Image: "searxng:1"}, Connection: &Connection{Port: 8080}}
	if err := e.Create(ctx, "searxng", searxng, nil, "admin"); err != nil {
		t.Fatal(err)
	}
	if err := e.Create(ctx, "spot", spot(), nil, "admin"); err != nil {
		t.Fatal(err)
	}
	app, _ := e.Store.AppByName("spot")
	got, err := LatestSpec(e.Store, app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(got.Uses, "searxng") || !slices.Contains(got.Reach, "searxng") {
		t.Fatalf("not connected to what it requires: uses %v, reach %v", got.Uses, got.Reach)
	}

	// Disconnecting a requirement doesn't hold: the next save connects it.
	got.Uses, got.Reach = nil, nil
	if err := e.UpdateSpec(ctx, "spot", got, nil, "disconnect", "admin"); err != nil {
		t.Fatal(err)
	}
	got, _ = LatestSpec(e.Store, app.ID)
	if !slices.Contains(got.Uses, "searxng") || !slices.Contains(got.Reach, "searxng") {
		t.Fatalf("a requirement was disconnected: uses %v, reach %v", got.Uses, got.Reach)
	}
}

// A required app can't be deleted from under the app that requires it,
// and can once that app is gone.
func TestRequiredAppIsNotDeletedWhileRequired(t *testing.T) {
	e := requiresEngine(t)
	ctx := context.Background()
	if err := e.Create(ctx, "searxng", &AppSpec{Source: Source{Type: "image", Image: "searxng:1"}}, nil, "admin"); err != nil {
		t.Fatal(err)
	}
	if err := e.Create(ctx, "spot", &AppSpec{Source: Source{Type: "image", Image: "spot:1"}, Requires: []string{"searxng"}}, nil, "admin"); err != nil {
		t.Fatal(err)
	}
	err := e.Delete(ctx, "searxng", false, "admin")
	var required *RequiredError
	if !errors.As(err, &required) || !slices.Equal(required.By, []string{"spot"}) {
		t.Fatalf("deleted a required app: %v", err)
	}
	if got := err.Error(); got != "searxng can't be deleted while spot needs it. Delete spot first." {
		t.Fatalf("refusal reads %q", got)
	}
	if _, err := e.Store.AppByName("searxng"); err != nil {
		t.Fatal("the refused delete removed the app")
	}
	if err := e.Delete(ctx, "spot", false, "admin"); err != nil {
		t.Fatal(err)
	}
	if err := e.Delete(ctx, "searxng", false, "admin"); err != nil {
		t.Fatalf("still required by a deleted app: %v", err)
	}
}

// A new requirement is checked on every save; one the app already holds is
// not, so an app whose requirement went missing can still be saved.
func TestRequirementAddedLaterIsChecked(t *testing.T) {
	e := requiresEngine(t)
	ctx := context.Background()
	if err := e.Create(ctx, "spot", &AppSpec{Source: Source{Type: "image", Image: "spot:1"}}, nil, "admin"); err != nil {
		t.Fatal(err)
	}
	needs := &AppSpec{Source: Source{Type: "image", Image: "spot:1"}, Requires: []string{"searxng"}}
	if err := e.UpdateSpec(ctx, "spot", needs, nil, "requires", "admin"); err == nil {
		t.Fatal("saved a requirement on an app that isn't installed")
	}
}

func TestRequiresIsValidated(t *testing.T) {
	for _, requires := range [][]string{{"Not A Name"}, {"searxng", "searxng"}, {UsesEvents}} {
		s := &AppSpec{Source: Source{Type: "image", Image: "spot:1"}, Requires: requires}
		if err := s.Validate(); err == nil {
			t.Errorf("requires %v validated", requires)
		}
	}
	e := requiresEngine(t)
	own := &AppSpec{Source: Source{Type: "image", Image: "spot:1"}, Requires: []string{"spot"}}
	if err := e.Create(context.Background(), "spot", own, nil, "admin"); err == nil || !strings.Contains(err.Error(), "can't require itself") {
		t.Fatalf("an app required itself: %v", err)
	}
}
