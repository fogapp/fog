package apps

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"gitea.lan/matthew/fog/internal/dockerx"
)

// Images are fetched ahead of the switchover by name, missing ones only.
func TestPullMissingAsksOnlyForWhatIsMissing(t *testing.T) {
	logPath := fakeDockerCLI(t, "")
	e := swapEngine(t, &fakeDockerAPI{}, "app")
	var out bytes.Buffer
	if err := e.pullMissing(context.Background(), "app", &out); err != nil {
		t.Fatal(err)
	}
	if got := cliLog(t, logPath); !strings.Contains(got, "compose pull --policy missing --quiet") {
		t.Fatalf("docker was asked:\n%s", got)
	}
}

// A pull that fails outright — a registry that refuses, a Compose too old
// for the flag — is not the deploy's failure yet: the step that needs the
// image meets it and reports it.
func TestPullMissingLeavesAFailureToTheStepThatNeedsTheImage(t *testing.T) {
	fakeDockerCLI(t, "echo 'unknown flag: --policy' >&2; exit 1")
	e := swapEngine(t, &fakeDockerAPI{}, "app")
	var out bytes.Buffer
	if err := e.pullMissing(context.Background(), "app", &out); err != nil {
		t.Fatalf("a failed pull ahead of time failed the deploy: %v", err)
	}
	if !strings.Contains(out.String(), "unknown flag: --policy") || !strings.Contains(out.String(), "carrying on") {
		t.Errorf("the deploy log does not say what happened:\n%s", out.String())
	}
}

// One cancelled by whoever is deploying stops the deploy.
func TestPullMissingStopsWhenTheDeployIsCancelled(t *testing.T) {
	fakeDockerCLI(t, "exit 1")
	e := swapEngine(t, &fakeDockerAPI{}, "app")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := e.pullMissing(ctx, "app", io.Discard); err == nil {
		t.Fatal("a cancelled deploy carried on past the pull")
	}
}

// imageAPI is the Engine API's image half: what each name points at, and
// every tag request, which moves a name.
type imageAPI struct {
	mu     sync.Mutex
	names  map[string]string // "repo:tag" → image ID
	tagged []string
}

func (a *imageAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	p := r.URL.Path
	if i := strings.Index(p, "/images/"); i >= 0 {
		p = p[i+len("/images/"):]
	}
	switch {
	case r.Method == http.MethodGet && strings.HasSuffix(p, "/json"):
		id, ok := a.names[strings.TrimSuffix(p, "/json")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"Id": id})
	case r.Method == http.MethodPost && strings.HasSuffix(p, "/tag"):
		name := r.URL.Query().Get("repo") + ":" + r.URL.Query().Get("tag")
		a.names[name] = strings.TrimSuffix(p, "/tag")
		a.tagged = append(a.tagged, name)
		w.WriteHeader(http.StatusCreated)
	default:
		http.NotFound(w, r)
	}
}

// A pull cut off partway has moved some of an app's tags and not others.
// Put back, each names what it named before; one that never moved, one
// pinned to a digest and one that was not here are left alone.
func TestHoldTagsPutsBackOnlyWhatMoved(t *testing.T) {
	api := &imageAPI{names: map[string]string{
		"ghcr.io/x/app:latest": "sha256:app1",
		"redis:7":              "sha256:redis1",
	}}
	sockDir, err := os.MkdirTemp("", "fog")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(sockDir) })
	sock := filepath.Join(sockDir, "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go http.Serve(ln, api)
	t.Setenv("DOCKER_SOCK", sock)
	e := &Engine{Docker: dockerx.New(), Log: slog.New(slog.NewTextHandler(io.Discard, nil))}

	spec := &AppSpec{Aux: []AuxService{
		{Name: "cache", Image: "redis:7"},
		{Name: "db", Image: "postgres@sha256:abc"},
		{Name: "new", Image: "meili:1"},
	}}
	spec.Source.Image = "ghcr.io/x/app:latest"
	putBack := e.HoldTags(context.Background(), spec)

	// The pull got as far as the app's own image, and one not here before.
	api.mu.Lock()
	api.names["ghcr.io/x/app:latest"] = "sha256:app2"
	api.names["meili:1"] = "sha256:meili1"
	api.mu.Unlock()

	moved := putBack(context.Background())
	if len(moved) != 1 || moved[0] != "ghcr.io/x/app:latest" {
		t.Fatalf("put back %v, want only the app's own tag", moved)
	}
	if got := api.names["ghcr.io/x/app:latest"]; got != "sha256:app1" {
		t.Errorf("the app's tag names %s, want the image it named before the pull", got)
	}
	if len(api.tagged) != 1 {
		t.Errorf("tag requests: %v, want one", api.tagged)
	}
}
