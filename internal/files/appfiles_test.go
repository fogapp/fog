package files

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// clerkMounts is a Clerk with a small state volume and a large files
// volume marked blobs, as AppMounts would report them.
func clerkMounts(m *Manager) func() []MountedPath {
	return func() []MountedPath {
		root := m.Root()
		return []MountedPath{
			{Path: filepath.Join(root, "Apps", "Clerk", "storage"), App: "clerk", Mount: "/rails/storage", Volume: "storage", Class: "state"},
			{Path: filepath.Join(root, "Apps", "Clerk", "files"), App: "clerk", Mount: "/clerk-files", Volume: "files", Class: "blobs"},
			{Path: filepath.Join(root, "Apps", "Stream", "cache"), App: "stream", Mount: "/cache", Volume: "cache", Class: "cache"},
		}
	}
}

func appFilesRow(t *testing.T, m *Manager) Placement {
	t.Helper()
	for _, p := range m.Status().Placements {
		if p.Folder == AppFilesFolder {
			return p
		}
	}
	t.Fatal("no App files placement in the status")
	return Placement{}
}

// Moving the Large app files carries only the blobs volume to the new
// disk and binds it back over its folder inside Apps; the app's state
// stays where it was.
func TestAppFilesMove(t *testing.T) {
	fb := useFakeBinds(t)
	m := newManager(t)
	m.MountedPaths = clerkMounts(m)
	write(t, m, "Apps/Clerk/storage/clerk.db", "db")
	write(t, m, "Apps/Clerk/files/ab/cd.bin", "photo")
	m.List("", ListOpts{})

	var stopped []string
	m.StopAppsUnder = func(_ context.Context, path string) ([]string, error) {
		stopped = append(stopped, path)
		return []string{"clerk"}, nil
	}
	var started []string
	m.StartApps = func(_ context.Context, names []string) error { started = names; return nil }

	nas := filepath.Join(t.TempDir(), "nas", "fog-app-files")
	job, err := m.MovePlacement(AppFilesFolder, nas, "move")
	if err != nil {
		t.Fatal(err)
	}
	if j := waitJob(t, m, job.ID); j.State != "done" {
		t.Fatalf("job = %+v", j)
	}
	mp := filepath.Join(m.Root(), "Apps", "Clerk", "files")
	src := filepath.Join(nas, "Clerk", "files")
	if b, err := os.ReadFile(filepath.Join(src, "ab", "cd.bin")); err != nil || string(b) != "photo" {
		t.Fatalf("moved file: %v %q", err, b)
	}
	if fb.bound(mp) != src {
		t.Errorf("bound at %s: %q, want %q", mp, fb.bound(mp), src)
	}
	if hasFiles(mp) {
		t.Error("the folder under the mount still has files")
	}
	if b, err := os.ReadFile(filepath.Join(m.Root(), "Apps", "Clerk", "storage", "clerk.db")); err != nil || string(b) != "db" {
		t.Errorf("state was touched: %v %q", err, b)
	}
	if len(stopped) != 1 || stopped[0] != mp || strings.Join(started, ",") != "clerk" {
		t.Errorf("stopped %v, started %v", stopped, started)
	}
	row := appFilesRow(t, m)
	if row.Location != nas || !row.Bound || row.Error != "" || len(row.Volumes) != 1 {
		t.Fatalf("row = %+v", row)
	}
	if v := row.Volumes[0]; v.App != "clerk" || v.Path != "Apps/Clerk/files" || !v.Bound || v.Location != src {
		t.Errorf("volume = %+v", v)
	}
	// The folder itself is a mount now: not renamed or trashed from Drive.
	if err := m.appFilesGuard("Apps/Clerk/files"); err == nil {
		t.Error("renaming the bound folder was allowed")
	}
	if err := m.appFilesGuard("Apps/Clerk/files/new.bin"); err != nil {
		t.Errorf("writing inside it: %v", err)
	}

	// And back with the rest of Apps.
	job, err = m.MovePlacement(AppFilesFolder, "", "move")
	if err != nil {
		t.Fatal(err)
	}
	if j := waitJob(t, m, job.ID); j.State != "done" {
		t.Fatalf("job back = %+v", j)
	}
	if fb.bound(mp) != "" || m.Location(AppFilesFolder) != "" {
		t.Errorf("after moving back: bound %q, location %q", fb.bound(mp), m.Location(AppFilesFolder))
	}
	if b, err := os.ReadFile(filepath.Join(mp, "ab", "cd.bin")); err != nil || string(b) != "photo" {
		t.Errorf("file back in Apps: %v %q", err, b)
	}
}

// A volume that becomes blobs while a location is set already has files
// on the fast disk: fog leaves it Waiting rather than hiding them under a
// bind, and "Move waiting files" carries them over.
func TestAppFilesWaiting(t *testing.T) {
	fb := useFakeBinds(t)
	m := newManager(t)
	nas := filepath.Join(t.TempDir(), "nas")
	if err := m.Store.SetSetting(SettingAppFilesLocation, nas); err != nil {
		t.Fatal(err)
	}
	write(t, m, "Apps/Clerk/files/ab/cd.bin", "photo")
	m.MountedPaths = clerkMounts(m)

	m.EnsurePlacements(context.Background())
	mp := filepath.Join(m.Root(), "Apps", "Clerk", "files")
	if fb.bound(mp) != "" {
		t.Fatal("bound over files that are still on the fast disk")
	}
	row := appFilesRow(t, m)
	if len(row.Volumes) != 1 || !row.Volumes[0].Waiting || row.Error != "" {
		t.Fatalf("row = %+v", row)
	}
	// A deploy goes ahead against the files where they are.
	if err := m.EnsurePlacementsFor(context.Background(), []string{mp}); err != nil {
		t.Errorf("deploy refused: %v", err)
	}
	// Adopting would hide them.
	if _, err := m.MovePlacement(AppFilesFolder, filepath.Join(t.TempDir(), "other"), "adopt"); err == nil {
		t.Error("adopt over waiting files was allowed")
	}

	job, err := m.MovePlacement(AppFilesFolder, nas, "move")
	if err != nil {
		t.Fatal(err)
	}
	if j := waitJob(t, m, job.ID); j.State != "done" {
		t.Fatalf("job = %+v", j)
	}
	src := filepath.Join(nas, "Clerk", "files")
	if fb.bound(mp) != src {
		t.Errorf("bound %q, want %q", fb.bound(mp), src)
	}
	if b, err := os.ReadFile(filepath.Join(src, "ab", "cd.bin")); err != nil || string(b) != "photo" {
		t.Errorf("moved file: %v %q", err, b)
	}
	if m.appFilesWaiting("Apps/Clerk/files") {
		t.Error("still waiting after the move")
	}
	// Nothing left waiting: the same location again is refused.
	if _, err := m.MovePlacement(AppFilesFolder, nas, "move"); err == nil {
		t.Error("a move with nothing to do was allowed")
	}
}

// An empty blobs volume binds at once when a location is set, and a deploy
// that depends on it fails while the location is unavailable.
func TestAppFilesBindAndOffline(t *testing.T) {
	fb := useFakeBinds(t)
	m := newManager(t)
	m.MountedPaths = clerkMounts(m)
	nas := filepath.Join(t.TempDir(), "nas")
	m.Store.SetSetting(SettingAppFilesLocation, nas)
	mp := filepath.Join(m.Root(), "Apps", "Clerk", "files")

	fb.fail = os.ErrPermission
	m.EnsurePlacements(context.Background())
	if err := m.EnsurePlacementsFor(context.Background(), []string{mp}); err == nil {
		t.Error("deploy went ahead with its large files unavailable")
	}
	if err := m.appFilesGuard("Apps/Clerk/files/x"); err == nil {
		t.Error("a write into the unavailable folder was allowed")
	}

	fb.fail = nil
	if err := m.EnsurePlacementsFor(context.Background(), []string{mp}); err != nil {
		t.Fatal(err)
	}
	if fb.bound(mp) != filepath.Join(nas, "Clerk", "files") {
		t.Errorf("bound %q", fb.bound(mp))
	}
	// The state volume is no business of the Large app files.
	if fb.bound(filepath.Join(m.Root(), "Apps", "Clerk", "storage")) != "" {
		t.Error("the state volume was bound")
	}
}

// The location may not overlap Apps' or Content's.
func TestAppFilesOverlap(t *testing.T) {
	useFakeBinds(t)
	m := newManager(t)
	m.MountedPaths = clerkMounts(m)
	big := t.TempDir()
	m.Store.SetSetting(SettingContentLocation, big)
	if _, err := m.MovePlacement(AppFilesFolder, filepath.Join(big, "app-files"), "move"); err == nil || !strings.Contains(err.Error(), "Content") {
		t.Errorf("err = %v", err)
	}
}

// Cache volumes are left out of Drive's nightly snapshot without anyone
// excluding them.
func TestCacheFoldersSkipped(t *testing.T) {
	m := newManager(t)
	m.MountedPaths = clerkMounts(m)
	cs := m.cacheFolders()
	for rel, want := range map[string]bool{
		"Apps/Stream/cache":         true,
		"Apps/Stream/cache/a/b.jpg": true,
		"Apps/Stream":               false,
		"Apps/Stream/cached":        false,
		"Apps/Clerk/files":          false,
		"":                          false,
	} {
		if got := cs.covers(rel); got != want {
			t.Errorf("covers(%q) = %v, want %v", rel, got, want)
		}
	}
}
