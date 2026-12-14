package issues

import (
	"context"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/store"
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

// An app installed from a catalog has no repository to keep a manifest in:
// the entry it was installed from, as the catalog has it now, is read
// instead, and the issue says where to bring it in from.
func TestManifestNewsReadsTheCatalogEntryOfAnInstalledApp(t *testing.T) {
	st, err := storetest.Open(filepath.Join(t.TempDir(), "fog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	clip, err := st.CreateApp("paperclip")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateRevision(clip.ID, `{"source":{"type":"image","image":"clip:1"},"env":{"MODE":"private"}}`, "", "t"); err != nil {
		t.Fatal(err)
	}
	current, err := apps.LatestSpec(st, clip.ID)
	if err != nil {
		t.Fatal(err)
	}
	entry := &apps.AppSpec{Source: apps.Source{Type: "image", Image: "clip:1"}, Env: map[string]string{"MODE": "private", "FEED": "false"}}
	sc := &Scanner{Store: st, CatalogManifest: func(app store.App, _ *apps.AppSpec) (*apps.AppSpec, string, bool) {
		return entry, "fog-catalog · paperclip", app.ID == clip.ID
	}}
	sn := &snapshot{apps: []appInfo{{app: *clip, spec: current}}}
	rep := sc.checkManifestNews(context.Background(), sn)
	if len(rep.evaluated) != 1 || len(rep.findings) != 1 {
		t.Fatalf("report = %+v", rep)
	}
	f := rep.findings[0]
	if !strings.Contains(f.Detail, "`FEED`") || !strings.Contains(f.Detail, "fog-catalog · paperclip") || !strings.Contains(f.Fix, "Read from catalog") {
		t.Errorf("finding = %+v", f)
	}
	// What its store page asked for is the person's answer, not news.
	entry.Env = map[string]string{"MODE": "public"}
	if rep := sc.checkManifestNews(context.Background(), sn); len(rep.findings) != 1 {
		t.Fatalf("a changed value is news: %+v", rep)
	}
	sc.Asked = func(store.App, *apps.AppSpec) []string { return []string{"MODE"} }
	if rep := sc.checkManifestNews(context.Background(), sn); len(rep.evaluated) != 1 || len(rep.findings) != 0 {
		t.Fatalf("an answer given at install: %+v", rep)
	}
	// Up to date with its entry, or from no catalog at all: clear.
	entry.Env = map[string]string{"MODE": "private"}
	if rep := sc.checkManifestNews(context.Background(), sn); len(rep.evaluated) != 1 || len(rep.findings) != 0 {
		t.Fatalf("up to date: %+v", rep)
	}
	sc.CatalogManifest = nil
	if rep := sc.checkManifestNews(context.Background(), sn); len(rep.evaluated) != 1 || len(rep.findings) != 0 {
		t.Fatalf("no catalog: %+v", rep)
	}
}
