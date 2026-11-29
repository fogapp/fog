package issues

import (
	"context"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/store/storetest"
)

// A volume and an env var added to clerk.fog.yaml after clerk was imported
// are filed against clerk, with the way to bring them in; one the operator
// took out isn't, and an app with nothing new, or no manifest, is assessed
// and clear.
func TestManifestNews(t *testing.T) {
	st, err := storetest.Open(filepath.Join(t.TempDir(), "fog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	clerk, err := st.CreateApp("clerk")
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range []string{
		`{"source":{"type":"git","repo":"r"},"env":{"RAILS_ENV":"production","DEBUG":"1"}}`,
		`{"source":{"type":"git","repo":"r"},"env":{"RAILS_ENV":"production"}}`,
	} {
		if _, err := st.CreateRevision(clerk.ID, spec, "", "t"); err != nil {
			t.Fatal(err)
		}
	}
	current, err := apps.LatestSpec(st, clerk.ID)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"clerk.fog.yaml": `name: clerk
spec:
  source: {type: git, repo: r}
  env: {RAILS_ENV: production, DEBUG: "1", FILES_ROOT: /clerk-files}
  volumes:
    - {name: files, mount: /clerk-files}
`,
	}
	sc := &Scanner{Store: st, RepoFile: func(app, name string) ([]byte, error) {
		if s, ok := files[name]; ok {
			return []byte(s), nil
		}
		return nil, fs.ErrNotExist
	}}
	sn := &snapshot{apps: []appInfo{{app: *clerk, spec: current}}}

	rep := sc.checkManifestNews(context.Background(), sn)
	if len(rep.evaluated) != 1 || len(rep.findings) != 1 {
		t.Fatalf("report = %+v", rep)
	}
	f := rep.findings[0]
	if f.Kind != "manifest-additions" || f.AppID != clerk.ID || f.FixURL != "/apps/clerk/config" {
		t.Errorf("finding = %+v", f)
	}
	if !strings.Contains(f.Detail, "`FILES_ROOT`") || !strings.Contains(f.Detail, "`files`") || strings.Contains(f.Detail, "DEBUG") {
		t.Errorf("detail = %s", f.Detail)
	}
	if !strings.Contains(f.Title, "2 things") || !strings.Contains(f.Fix, "Read from repository") {
		t.Errorf("title = %q, fix = %q", f.Title, f.Fix)
	}

	// A value the manifest changed, that no revision had: news too.
	files["clerk.fog.yaml"] = "name: clerk\nspec:\n  source: {type: git, repo: r}\n  env: {RAILS_ENV: production}\n  memoryLimit: 2g\n"
	rep = sc.checkManifestNews(context.Background(), sn)
	if len(rep.findings) != 1 || !strings.Contains(rep.findings[0].Detail, "- memory limit") || strings.Contains(rep.findings[0].Title, "things") {
		t.Fatalf("changed value: %+v", rep)
	}

	// Brought up to date: clear.
	files["clerk.fog.yaml"] = "name: clerk\nspec:\n  source: {type: git, repo: r}\n  env: {RAILS_ENV: production}\n"
	if rep := sc.checkManifestNews(context.Background(), sn); len(rep.evaluated) != 1 || len(rep.findings) != 0 {
		t.Fatalf("nothing new: %+v", rep)
	}
	// No manifest at all: assessed, clear.
	delete(files, "clerk.fog.yaml")
	if rep := sc.checkManifestNews(context.Background(), sn); len(rep.evaluated) != 1 || len(rep.findings) != 0 {
		t.Fatalf("no manifest: %+v", rep)
	}
	// One that doesn't parse leaves what was filed as it was.
	files["clerk.fog.yaml"] = "name: [clerk"
	if rep := sc.checkManifestNews(context.Background(), sn); len(rep.evaluated) != 0 {
		t.Fatalf("unparseable manifest assessed: %+v", rep)
	}
}
