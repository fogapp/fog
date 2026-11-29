package apps

import (
	"slices"
	"testing"
)

// An app's manifest says what it is; what fog and its operator decided
// since — secrets an integration added, where a volume lives in Drive, a
// hostname, the backup hour, every acknowledgement — must survive bringing
// the app up to date with it. Clerk's files volume and FILES_ROOT were in
// its manifest for weeks and never reached the running app: this is how
// they get there without losing anything else.
func TestMergeManifestAddsWhatTheManifestSaysAndKeepsWhatFogAdded(t *testing.T) {
	t.Parallel()
	hour := 3
	current := AppSpec{
		Source:                Source{Type: "git", Repo: "ssh://git/clerk.git", Branch: "main", BuildArgs: map[string]string{"GIT_REV": "{{commit}}"}},
		Env:                   map[string]string{"RAILS_ENV": "production", "THINK_URL": "http://think"},
		Secrets:               []string{"SECRET_KEY_BASE", "GLASS_API_KEY"},
		Volumes:               []Volume{{Name: "storage", Mount: "/rails/storage", Files: "Apps/Clerk/storage", Owner: "1000:1000"}},
		Routes:                []Route{{Host: "clerk.example", Port: 80}},
		Reach:                 []string{"glass"},
		Backup:                &BackupSpec{Enabled: true, HourUTC: &hour},
		Health:                &Health{Path: "/up"},
		AcknowledgeHostAccess: []string{"/srv/media"},
	}
	manifest := AppSpec{
		Source:  Source{Type: "git", Repo: "ssh://git/clerk.git", Branch: "main", BuildArgs: map[string]string{"GIT_REV": "{{commit}}"}},
		Env:     map[string]string{"RAILS_ENV": "production", "FILES_ROOT": "/clerk-files"},
		Secrets: []string{"SECRET_KEY_BASE"},
		Volumes: []Volume{
			{Name: "storage", Mount: "/rails/storage", Owner: "1000:1000"},
			{Name: "files", Mount: "/clerk-files", Owner: "1000:1000"},
		},
		Routes:                []Route{{Port: 80}},
		Backup:                &BackupSpec{Enabled: true},
		DeployStrategy:        "swap",
		AcknowledgeHostAccess: []string{"/"},
		AcknowledgeRawSockets: true,
	}

	merged, changes, err := MergeManifest(current, manifest)
	if err != nil {
		t.Fatal(err)
	}
	if merged.Env["FILES_ROOT"] != "/clerk-files" || merged.Env["THINK_URL"] != "http://think" {
		t.Errorf("env = %v", merged.Env)
	}
	if !slices.Equal(merged.Secrets, []string{"SECRET_KEY_BASE", "GLASS_API_KEY"}) {
		t.Errorf("secrets = %v", merged.Secrets)
	}
	if len(merged.Volumes) != 2 || merged.Volumes[0].Files != "Apps/Clerk/storage" || merged.Volumes[1].Mount != "/clerk-files" {
		t.Errorf("volumes = %+v", merged.Volumes)
	}
	if merged.Routes[0].Host != "clerk.example" || !slices.Equal(merged.Reach, []string{"glass"}) {
		t.Errorf("routes = %+v, reach = %v", merged.Routes, merged.Reach)
	}
	if merged.Backup.HourUTC == nil || *merged.Backup.HourUTC != 3 || merged.Health.Path != "/up" || merged.DeployStrategy != "swap" {
		t.Errorf("backup = %+v, health = %+v, strategy = %q", merged.Backup, merged.Health, merged.DeployStrategy)
	}
	if !slices.Equal(merged.AcknowledgeHostAccess, []string{"/srv/media"}) || merged.AcknowledgeRawSockets {
		t.Errorf("a manifest acknowledged something: %v, raw sockets %v", merged.AcknowledgeHostAccess, merged.AcknowledgeRawSockets)
	}

	want := []ManifestChange{
		{"env", "FILES_ROOT", "added"},
		{"env", "THINK_URL", "kept"},
		{"secrets", "GLASS_API_KEY", "kept"},
		{"reach", "glass", "kept"},
		{"volumes", "files", "added"},
		{"deploy strategy", "", "added"},
	}
	if !slices.Equal(changes, want) {
		t.Errorf("changes =\n%v\nwant\n%v", changes, want)
	}
}

func TestMergeManifestRefusesTheOtherKindOfSource(t *testing.T) {
	t.Parallel()
	_, _, err := MergeManifest(AppSpec{Source: Source{Type: "git", Repo: "r"}}, AppSpec{Source: Source{Type: "image", Image: "x:1"}})
	if err == nil {
		t.Fatal("merged an image manifest over a git app")
	}
}

func TestMergeManifestOfTheSameSpecChangesNothing(t *testing.T) {
	t.Parallel()
	spec := AppSpec{Source: Source{Type: "image", Image: "x:1"}, Env: map[string]string{"A": "1"}, Volumes: []Volume{{Name: "data", Mount: "/data"}}}
	_, changes, err := MergeManifest(spec, spec)
	if err != nil || len(changes) != 0 {
		t.Fatalf("changes = %v, err = %v", changes, err)
	}
}

// Only what a manifest gained that the app has never had is news: a value
// that differs, something the app keeps beyond the manifest, and something
// the operator took out (it is in a past revision) are not.
func TestManifestNewsIsWhatTheAppNeverHad(t *testing.T) {
	t.Parallel()
	imported := AppSpec{
		Source:  Source{Type: "git", Repo: "r"},
		Env:     map[string]string{"RAILS_ENV": "production", "DEBUG": "1"},
		Volumes: []Volume{{Name: "storage", Mount: "/rails/storage"}},
	}
	// The operator dropped DEBUG and changed RAILS_ENV, and fog added a secret.
	current := AppSpec{
		Source:  Source{Type: "git", Repo: "r"},
		Env:     map[string]string{"RAILS_ENV": "staging"},
		Secrets: []string{"GLASS_API_KEY"},
		Volumes: []Volume{{Name: "storage", Mount: "/rails/storage"}},
	}
	manifest := AppSpec{
		Source:  Source{Type: "git", Repo: "r"},
		Env:     map[string]string{"RAILS_ENV": "production", "DEBUG": "1", "FILES_ROOT": "/files"},
		Volumes: []Volume{{Name: "storage", Mount: "/rails/storage"}, {Name: "files", Mount: "/files"}},
		Health:  &Health{Path: "/up"},
		Notes:   "Clerk keeps files.",
	}
	got, err := ManifestNews(current, manifest, []AppSpec{current, imported})
	if err != nil {
		t.Fatal(err)
	}
	want := []ManifestChange{
		{"env", "FILES_ROOT", "added"},
		{"volumes", "files", "added"},
		{"health", "", "added"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("additions =\n%v\nwant\n%v", got, want)
	}

	// A health check the app had once, with another path, was taken out.
	imported.Health = &Health{Path: "/healthz"}
	got, _ = ManifestNews(current, manifest, []AppSpec{current, imported})
	if slices.ContainsFunc(got, func(c ManifestChange) bool { return c.Section == "health" }) {
		t.Errorf("health the app once had is news: %v", got)
	}
}

// A value the manifest changed is news when no revision ever had it, and
// quiet when one did: then the app moved off it here.
func TestManifestNewsHasValuesTheManifestChanged(t *testing.T) {
	t.Parallel()
	src := Source{Type: "git", Repo: "r"}
	imported := AppSpec{Source: src, MemoryLimit: "1g", Env: map[string]string{"WORKERS": "2"}}
	current := imported
	manifest := AppSpec{Source: src, MemoryLimit: "2g", Env: map[string]string{"WORKERS": "2"}}
	got, err := ManifestNews(current, manifest, []AppSpec{current, imported})
	if err != nil {
		t.Fatal(err)
	}
	if want := []ManifestChange{{"memory limit", "", "changed"}}; !slices.Equal(got, want) {
		t.Errorf("news = %v, want %v", got, want)
	}

	// Imported with none, set to 1g here, then raised in the manifest: no
	// revision had 2g, so the raise is news.
	bare := AppSpec{Source: src, Env: map[string]string{"WORKERS": "2"}}
	if got, _ := ManifestNews(current, manifest, []AppSpec{current, bare}); len(got) != 1 {
		t.Errorf("a raise over a value set here is quiet: %v", got)
	}

	// The app ran at 2g once and was lowered here: drift, not news.
	if got, _ := ManifestNews(current, manifest, []AppSpec{current, {Source: src, MemoryLimit: "2g"}}); len(got) != 0 {
		t.Errorf("a value the app had is news: %v", got)
	}

	// Where the app builds from is the server's: a manifest naming another
	// repository is not news.
	if got, _ := ManifestNews(current, AppSpec{Source: Source{Type: "git", Repo: "https://example.com/r.git"}, MemoryLimit: "1g", Env: map[string]string{"WORKERS": "2"}}, []AppSpec{current}); len(got) != 0 {
		t.Errorf("another repository is news: %v", got)
	}

	// An env value changed in the manifest is news the same way.
	manifest.MemoryLimit = "1g"
	manifest.Env = map[string]string{"WORKERS": "4"}
	if got, _ := ManifestNews(current, manifest, []AppSpec{current, imported}); !slices.Equal(got, []ManifestChange{{"env", "WORKERS", "changed"}}) {
		t.Errorf("env news = %v", got)
	}
}
