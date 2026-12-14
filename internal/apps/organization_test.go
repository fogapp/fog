package apps

import (
	"slices"
	"strings"
	"testing"

	"gitea.lan/matthew/fog/internal/store"
)

func imageSpec() AppSpec { return AppSpec{Source: Source{Type: "image", Image: "example/app:1"}} }

// A folder is a heading in the sidebar: one short line, spelled as shown.
// A dependency is another app's name, and only that.
func TestFolderAndDependenciesAreValidated(t *testing.T) {
	t.Parallel()
	ok := imageSpec()
	ok.Folder, ok.Dependencies = "Infrastructure", []string{"sabnzbd", "fit-collector"}
	if err := ok.Validate(); err != nil {
		t.Fatalf("a plain folder and two dependencies: %v", err)
	}
	for _, f := range []string{" Infrastructure", "a/b", "two\nlines", strings.Repeat("x", 33)} {
		s := imageSpec()
		s.Folder = f
		if s.Validate() == nil {
			t.Errorf("folder %q was accepted", f)
		}
	}
	for _, deps := range [][]string{{"Not A Name"}, {"sabnzbd", "sabnzbd"}, {""}} {
		s := imageSpec()
		s.Dependencies = deps
		if s.Validate() == nil {
			t.Errorf("dependencies %q were accepted", deps)
		}
	}
	self := imageSpec()
	self.Dependencies = []string{"hook"}
	if checkAuxNames("hook", &self) == nil {
		t.Error("an app was allowed to be its own dependency")
	}
}

// An app is a dependency while an installed app names it: both directions
// come from the one reading, a name nothing installed has is in neither,
// and two parents are both listed.
func TestDependencyLinksReadBothWays(t *testing.T) {
	t.Parallel()
	list := []store.App{{ID: 1, Name: "fit"}, {ID: 2, Name: "fit-collector"}, {ID: 3, Name: "hook"}, {ID: 4, Name: "sabnzbd"}, {ID: 5, Name: "sonarr"}}
	specs := map[int64]*AppSpec{
		1: {Dependencies: []string{"fit-collector"}},
		2: {},
		3: {Dependencies: []string{"sabnzbd", "not-installed", "hook"}},
		// 4 has no readable spec.
		5: {Dependencies: []string{"sabnzbd"}},
	}
	deps, parents := dependencyLinks(list, specs)
	if got := deps["hook"]; !slices.Equal(got, []string{"sabnzbd"}) {
		t.Errorf("hook depends on %v, want only the installed sabnzbd", got)
	}
	if got := parents["sabnzbd"]; !slices.Equal(got, []string{"hook", "sonarr"}) {
		t.Errorf("sabnzbd is a dependency of %v, want hook and sonarr", got)
	}
	if got := parents["fit-collector"]; !slices.Equal(got, []string{"fit"}) {
		t.Errorf("fit-collector is a dependency of %v", got)
	}
	if len(parents["hook"]) != 0 || len(parents["not-installed"]) != 0 {
		t.Errorf("parents = %v: an app naming itself, or a name nothing has, made a dependency", parents)
	}
}

// A manifest prescribes a folder; the operator's own choice outlives a
// manifest update. Dependencies are a union, like uses. Neither is worth
// an issue on an app that has run happily without it.
func TestMergeManifestPrescribesAFolderAndAddsDependencies(t *testing.T) {
	t.Parallel()
	manifest := imageSpec()
	manifest.Folder, manifest.Dependencies = "Infrastructure", []string{"fit-collector"}

	fresh, changes, err := MergeManifest(imageSpec(), manifest)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Folder != "Infrastructure" || !slices.Equal(fresh.Dependencies, []string{"fit-collector"}) {
		t.Errorf("merged = folder %q, dependencies %v", fresh.Folder, fresh.Dependencies)
	}
	if !slices.Contains(changes, ManifestChange{"folder", "", "added"}) || !slices.Contains(changes, ManifestChange{"dependencies", "fit-collector", "added"}) {
		t.Errorf("changes = %v, want the folder and the dependency added", changes)
	}
	if news, _ := ManifestNews(imageSpec(), manifest, nil); len(news) != 0 {
		t.Errorf("news = %v: where an app is filed is not worth an issue", news)
	}

	chosen := imageSpec()
	chosen.Folder, chosen.Dependencies = "Health", []string{"gadgetbridge"}
	kept, _, err := MergeManifest(chosen, manifest)
	if err != nil {
		t.Fatal(err)
	}
	if kept.Folder != "Health" {
		t.Errorf("folder = %q: the manifest overrode the one chosen here", kept.Folder)
	}
	if !slices.Equal(kept.Dependencies, []string{"fit-collector", "gadgetbridge"}) {
		t.Errorf("dependencies = %v, want the manifest's then the app's own", kept.Dependencies)
	}
}

// A declaration applied from outside is the whole truth: its folder wins,
// and what it stops naming goes, while what was added here stays.
func TestApplyManifestOwnsTheFolderItDeclares(t *testing.T) {
	t.Parallel()
	previous := imageSpec()
	previous.Folder, previous.Dependencies = "Infrastructure", []string{"old-helper"}
	current := previous
	current.Dependencies = []string{"old-helper", "added-here"}

	moved := imageSpec()
	moved.Folder = "Plumbing"
	out, _, err := ApplyManifest(current, previous, moved)
	if err != nil {
		t.Fatal(err)
	}
	if out.Folder != "Plumbing" || !slices.Equal(out.Dependencies, []string{"added-here"}) {
		t.Errorf("applied = folder %q, dependencies %v", out.Folder, out.Dependencies)
	}

	out, _, err = ApplyManifest(current, previous, imageSpec())
	if err != nil {
		t.Fatal(err)
	}
	if out.Folder != "" {
		t.Errorf("folder = %q after the declaration dropped it", out.Folder)
	}
}
