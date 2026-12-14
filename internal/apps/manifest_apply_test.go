package apps

import (
	"slices"
	"testing"
)

func applied(t *testing.T, current, previous, manifest AppSpec) (AppSpec, []ManifestChange) {
	t.Helper()
	out, changes, err := ApplyManifest(current, previous, manifest)
	if err != nil {
		t.Fatal(err)
	}
	return out, changes
}

// A repository that declares an app is applied on every commit. What the
// declaration stops naming has to go, or a deleted line in the file is a
// variable the app runs with for ever; and what fog added here — an
// integration's secret, a wired mount, a volume's place in Drive — is in no
// declaration, so no apply may take it.
func TestApplyManifestRemovesWhatTheDeclarationDroppedAndKeepsWhatFogAdded(t *testing.T) {
	t.Parallel()
	previous := AppSpec{
		Source:      Source{Type: "image", Image: "ghcr.io/x/paperclip:1"},
		Env:         map[string]string{"TZ": "Etc/UTC", "OLD_FLAG": "1"},
		Secrets:     []string{"SESSION_KEY", "OLD_KEY"},
		Volumes:     []Volume{{Name: "data", Mount: "/data"}, {Name: "cache", Mount: "/cache"}},
		Routes:      []Route{{Port: 8080}, {Port: 9090}},
		Health:      &Health{Path: "/healthz"},
		MemoryLimit: "1g",
		Command:     []string{"serve"},
	}
	current := previous
	current.Env = map[string]string{"TZ": "Etc/UTC", "OLD_FLAG": "1", "GLASS_URL": "http://glass"}
	current.Secrets = []string{"SESSION_KEY", "OLD_KEY", "GLASS_API_KEY"}
	current.Volumes = []Volume{
		{Name: "data", Mount: "/data", Files: "Apps/Paperclip/data"},
		{Name: "cache", Mount: "/cache"},
		{Name: "downloads", Mount: "/downloads", Follows: "sabnzbd/downloads"},
	}
	current.Reach = []string{"glass"}
	current.AcknowledgeRawSockets = true

	manifest := AppSpec{
		Source:  Source{Type: "image", Image: "ghcr.io/x/paperclip:2"},
		Env:     map[string]string{"TZ": "Europe/London"},
		Secrets: []string{"SESSION_KEY"},
		Volumes: []Volume{{Name: "data", Mount: "/data"}},
		Routes:  []Route{{Port: 8080}},
	}

	out, changes := applied(t, current, previous, manifest)

	if out.Source.Image != "ghcr.io/x/paperclip:2" {
		t.Errorf("image = %q", out.Source.Image)
	}
	if len(out.Env) != 2 || out.Env["TZ"] != "Europe/London" || out.Env["GLASS_URL"] != "http://glass" {
		t.Errorf("env = %v", out.Env)
	}
	if !slices.Equal(out.Secrets, []string{"SESSION_KEY", "GLASS_API_KEY"}) {
		t.Errorf("secrets = %v", out.Secrets)
	}
	if len(out.Volumes) != 2 || out.Volumes[0].Files != "Apps/Paperclip/data" || out.Volumes[1].Name != "downloads" {
		t.Errorf("volumes = %+v", out.Volumes)
	}
	if len(out.Routes) != 1 || out.Routes[0].Port != 8080 {
		t.Errorf("routes = %+v", out.Routes)
	}
	if out.Health != nil || out.MemoryLimit != "" || out.Command != nil {
		t.Errorf("health = %+v, memory = %q, command = %v", out.Health, out.MemoryLimit, out.Command)
	}
	if !slices.Equal(out.Reach, []string{"glass"}) || !out.AcknowledgeRawSockets {
		t.Errorf("reach = %v, raw sockets = %v", out.Reach, out.AcknowledgeRawSockets)
	}

	for _, want := range []ManifestChange{
		{"env", "OLD_FLAG", "removed"},
		{"env", "TZ", "changed"},
		{"env", "GLASS_URL", "kept"},
		{"secrets", "OLD_KEY", "removed"},
		{"volumes", "cache", "removed"},
		{"volumes", "downloads", "kept"},
		{"source", "", "changed"},
		{"routes", "", "changed"},
		{"health", "", "removed"},
		{"memory limit", "", "removed"},
		{"command", "", "removed"},
	} {
		if !slices.Contains(changes, want) {
			t.Errorf("changes lack %+v: %+v", want, changes)
		}
	}
	if !Changed(changes) {
		t.Error("Changed = false for an apply that changes the spec")
	}
}

// Applying what was applied last time, to an app nothing has touched since,
// must come out as the app's own spec: `fog apply` runs on every commit, and
// one that wrote a revision each time would bury the app's history.
func TestApplyManifestOfTheSameDeclarationChangesNothing(t *testing.T) {
	t.Parallel()
	hour := 4
	manifest := AppSpec{
		Source:  Source{Type: "git", Repo: "ssh://git/clerk.git", Branch: "main", BuildArgs: map[string]string{"GIT_REV": "{{commit}}"}},
		Env:     map[string]string{"RAILS_ENV": "production"},
		Secrets: []string{"SECRET_KEY_BASE"},
		Volumes: []Volume{{Name: "storage", Mount: "/rails/storage"}},
		Routes:  []Route{{Port: 80}},
		Backup:  &BackupSpec{Enabled: true, HourUTC: &hour},
		Health:  &Health{Path: "/up"},
	}
	current := manifest
	current.Env = map[string]string{"RAILS_ENV": "production", "THINK_URL": "http://think"}
	current.Volumes = []Volume{{Name: "storage", Mount: "/rails/storage", Files: "Apps/Clerk/storage"}}
	current.Routes = []Route{{Port: 80, Host: "clerk.example"}}
	current.AcknowledgeHostAccess = []string{"/srv/media"}

	out, changes := applied(t, current, manifest, manifest)
	if !same(out, current) {
		t.Errorf("spec changed:\n got %+v\nwant %+v", out, current)
	}
	if Changed(changes) {
		t.Errorf("changes = %+v", changes)
	}
}

// The first apply to an app made in the UI has no earlier declaration to
// compare with, so it can only add: adopting a running app into a
// repository must not strip what the file's author forgot to write down.
func TestApplyManifestWithNoEarlierDeclarationRemovesNothing(t *testing.T) {
	t.Parallel()
	current := AppSpec{
		Source:  Source{Type: "image", Image: "x:1"},
		Env:     map[string]string{"A": "1", "B": "2"},
		Volumes: []Volume{{Name: "data", Mount: "/data"}},
		Routes:  []Route{{Port: 80}},
		Health:  &Health{Path: "/up"},
	}
	manifest := AppSpec{Source: Source{Type: "image", Image: "x:2"}, Env: map[string]string{"A": "1"}}

	out, changes := applied(t, current, AppSpec{}, manifest)
	if out.Env["B"] != "2" || len(out.Volumes) != 1 || len(out.Routes) != 1 || out.Health == nil {
		t.Errorf("spec lost something: %+v", out)
	}
	if slices.ContainsFunc(changes, func(c ManifestChange) bool { return c.What == "removed" }) {
		t.Errorf("changes = %+v", changes)
	}
}

// A placement or a hostname the declaration once gave and no longer does
// goes back to fog's default; one the operator chose here, which no
// declaration ever named, stays (the test above the last).
func TestApplyManifestDropsAPlacementTheDeclarationNoLongerGives(t *testing.T) {
	t.Parallel()
	previous := AppSpec{
		Source:  Source{Type: "image", Image: "x:1"},
		Volumes: []Volume{{Name: "media", Mount: "/media", Files: "Content/Movies"}},
		Routes:  []Route{{Port: 80, Host: "films.example"}},
		Backup:  &BackupSpec{Enabled: true, HourUTC: new(int)},
	}
	manifest := AppSpec{
		Source:  Source{Type: "image", Image: "x:1"},
		Volumes: []Volume{{Name: "media", Mount: "/media"}},
		Routes:  []Route{{Port: 80}},
		Backup:  &BackupSpec{Enabled: true},
	}
	out, _ := applied(t, previous, previous, manifest)
	if out.Volumes[0].Files != "" || out.Routes[0].Host != "" || out.Backup.HourUTC != nil {
		t.Errorf("volume = %+v, route = %+v, backup = %+v", out.Volumes[0], out.Routes[0], out.Backup)
	}
}
