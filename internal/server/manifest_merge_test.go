package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/build"
)

// The Config page brings an installed app up to date with its manifest: the
// app's own <name>.fog.yaml from its repository, or one pasted. The answer
// is the spec it would have and what that changes; nothing is saved.
func TestManifestMergeReadsTheRepositoryAndSavesNothing(t *testing.T) {
	t.Parallel()
	srv, h := newTestServer(t)
	c := setup(t, h)
	app, err := srv.store.CreateApp("clerk")
	if err != nil {
		t.Fatal(err)
	}
	current := `{"source":{"type":"git","repo":"ssh://git/clerk.git"},"env":{"THINK_URL":"http://think"},"secrets":["GLASS_API_KEY"]}`
	if _, err := srv.store.CreateRevision(app.ID, current, "", "test"); err != nil {
		t.Fatal(err)
	}

	// Without a checkout there is nothing to read, and the page says so.
	w := do(t, h, "POST", "/api/apps/clerk/manifest", `{}`, withCookie(c))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("no checkout: %d %s", w.Code, w.Body)
	}

	b := &build.Builder{DataDir: t.TempDir()}
	srv.engine = &apps.Engine{Builder: b, Store: srv.store}
	repo := b.CheckoutDir("clerk")
	os.MkdirAll(repo, 0o755)
	os.WriteFile(filepath.Join(repo, "clerk.fog.yaml"), []byte(`
name: clerk
spec:
  source: {type: git, repo: "ssh://git/clerk.git"}
  env: {FILES_ROOT: /clerk-files}
  volumes:
    - {name: files, mount: /clerk-files, owner: "1000:1000"}
`), 0o644)

	w = do(t, h, "POST", "/api/apps/clerk/manifest", `{}`, withCookie(c))
	if w.Code != http.StatusOK {
		t.Fatalf("merge: %d %s", w.Code, w.Body)
	}
	var got manifestMerge
	json.Unmarshal(w.Body.Bytes(), &got)
	if got.From != "repository" || got.File != "clerk.fog.yaml" || got.Spec.Env["FILES_ROOT"] != "/clerk-files" ||
		got.Spec.Env["THINK_URL"] != "http://think" || len(got.Spec.Volumes) != 1 || len(got.Spec.Secrets) != 1 {
		t.Fatalf("merge = %+v", got)
	}
	if spec, _ := apps.LatestSpec(srv.store, app.ID); len(spec.Volumes) != 0 {
		t.Fatalf("the merge saved a revision: %+v", spec)
	}

	// A pasted manifest for another app is refused.
	body, _ := json.Marshal(map[string]string{"yaml": "name: hub\nspec:\n  source: {type: git, repo: r}\n"})
	w = do(t, h, "POST", "/api/apps/clerk/manifest", string(body), withCookie(c))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `for \"hub\"`) {
		t.Fatalf("another app's manifest: %d %s", w.Code, w.Body)
	}
}
