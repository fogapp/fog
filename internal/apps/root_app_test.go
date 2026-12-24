package apps

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"gitea.lan/matthew/fog/internal/build"
	"gitea.lan/matthew/fog/internal/dockerx"
	"gitea.lan/matthew/fog/internal/store"
)

// A deleted app no longer has the domain sent to it: a later app of the
// same name must be chosen for the domain again, not inherit it.
func TestDeletingTheRootAppClearsIt(t *testing.T) {
	t.Setenv("DOCKER_SOCK", filepath.Join(t.TempDir(), "none.sock"))
	e := reviewEngine(t)
	e.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	e.Docker = dockerx.New()
	e.Builder = &build.Builder{DataDir: t.TempDir()}
	ctx := context.Background()
	for _, name := range []string{"stream", "fin"} {
		if err := e.Create(ctx, name, &AppSpec{Source: Source{Type: "image", Image: name + ":1"}, Routes: []Route{{Port: 80}}}, nil, "admin"); err != nil {
			t.Fatal(err)
		}
	}
	e.Store.SetSetting(store.SettingRootApp, "stream")
	if err := e.Delete(ctx, "fin", false, "admin"); err != nil {
		t.Fatal(err)
	}
	if v, _ := e.Store.GetSetting(store.SettingRootApp); v != "stream" {
		t.Fatalf("deleting another app changed the domain's app to %q", v)
	}
	if err := e.Delete(ctx, "stream", false, "admin"); err != nil {
		t.Fatal(err)
	}
	if v, _ := e.Store.GetSetting(store.SettingRootApp); v != "" {
		t.Fatalf("the domain still names the deleted app: %q", v)
	}
}
