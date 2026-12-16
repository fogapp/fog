package files

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"gitea.lan/matthew/fog/internal/jobs"
)

func read(t *testing.T, m *Manager, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(m.Root(), filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("%s: %v", rel, err)
	}
	return string(b)
}

// Office's documents join a library that already has files: everything
// arrives, a folder both sides have is merged, what was there stays, and
// the app's old folder is gone.
func TestMergeVolume(t *testing.T) {
	t.Parallel()
	m := newManager(t)
	write(t, m, "Apps/Documents/2026/tax.pdf", "tax")
	write(t, m, "Apps/Documents/Inbox/scan.pdf", "scan")
	write(t, m, "Apps/Documents/.fog/trash/x", "staged")
	write(t, m, "Content/Documents/Inbox/old.pdf", "old")
	write(t, m, "Content/Documents/paperless/a.pdf", "a")
	m.List("", ListOpts{})

	from := filepath.Join(m.Root(), "Apps", "Documents")
	if err := m.MergeVolume(context.Background(), from, "Content/Documents", jobs.NewProgress()); err != nil {
		t.Fatal(err)
	}
	for rel, want := range map[string]string{
		"Content/Documents/2026/tax.pdf":    "tax",
		"Content/Documents/Inbox/scan.pdf":  "scan",
		"Content/Documents/Inbox/old.pdf":   "old",
		"Content/Documents/paperless/a.pdf": "a",
	} {
		if got := read(t, m, rel); got != want {
			t.Errorf("%s = %q, want %q", rel, got, want)
		}
	}
	if _, err := os.Stat(from); !os.IsNotExist(err) {
		t.Error("the app's old folder survived the merge")
	}
	if _, err := os.Stat(filepath.Join(m.Root(), "Content", "Documents", ".fog")); !os.IsNotExist(err) {
		t.Error("the source's reserved folder was merged in")
	}
	// The staging folder is cleaned up.
	ents, _ := os.ReadDir(filepath.Join(m.Root(), ReservedDir))
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".fog-merge-") {
			t.Errorf("staging folder left behind: %s", e.Name())
		}
	}
}

// A name on both sides that isn't a folder on both stops the merge before
// anything moves, and every clash is named.
func TestMergeVolumeClash(t *testing.T) {
	t.Parallel()
	m := newManager(t)
	write(t, m, "Apps/Documents/Inbox/scan.pdf", "mine")
	write(t, m, "Apps/Documents/notes.txt", "mine")
	write(t, m, "Apps/Documents/paperless", "a file, not a folder")
	write(t, m, "Content/Documents/Inbox/scan.pdf", "theirs")
	write(t, m, "Content/Documents/paperless/a.pdf", "a")
	write(t, m, "Content/Documents/other.txt", "x")

	from := filepath.Join(m.Root(), "Apps", "Documents")
	err := m.MergeVolume(context.Background(), from, "Content/Documents", jobs.NewProgress())
	var clash *MergeClashError
	if !errors.As(err, &clash) {
		t.Fatalf("err = %v", err)
	}
	if strings.Join(clash.Paths, ",") != "Inbox/scan.pdf,paperless" {
		t.Errorf("clashes = %v", clash.Paths)
	}
	if read(t, m, "Apps/Documents/notes.txt") != "mine" || read(t, m, "Content/Documents/Inbox/scan.pdf") != "theirs" {
		t.Error("a refused merge moved something")
	}
	if _, err := os.Stat(filepath.Join(m.Root(), "Content", "Documents", "notes.txt")); !os.IsNotExist(err) {
		t.Error("a refused merge moved notes.txt")
	}
}

// Across disks, the source is copied and verified into the destination's
// staging folder first; the merge itself is the same.
func TestMergeVolumeAcrossDisks(t *testing.T) {
	m := newManager(t)
	old := renameat
	renameat = func(int, string, int, string) error { return unix.EXDEV }
	t.Cleanup(func() { renameat = old })
	write(t, m, "Apps/Documents/Inbox/scan.pdf", "scan")
	write(t, m, "Content/Documents/Inbox/old.pdf", "old")

	from := filepath.Join(m.Root(), "Apps", "Documents")
	if err := m.MergeVolume(context.Background(), from, "Content/Documents", jobs.NewProgress()); err != nil {
		t.Fatal(err)
	}
	if read(t, m, "Content/Documents/Inbox/scan.pdf") != "scan" || read(t, m, "Content/Documents/Inbox/old.pdf") != "old" {
		t.Error("merged tree is wrong")
	}
	if _, err := os.Stat(from); !os.IsNotExist(err) {
		t.Error("the source survived")
	}
}

// An empty or missing destination is an ordinary move.
func TestMergeVolumeIntoEmpty(t *testing.T) {
	t.Parallel()
	m := newManager(t)
	write(t, m, "Apps/Documents/a.pdf", "a")
	os.MkdirAll(filepath.Join(m.Root(), "Content", "Empty"), 0o755)
	from := filepath.Join(m.Root(), "Apps", "Documents")
	if err := m.MergeVolume(context.Background(), from, "Content/Empty", jobs.NewProgress()); err != nil {
		t.Fatal(err)
	}
	if read(t, m, "Content/Empty/a.pdf") != "a" {
		t.Error("not moved")
	}
}

// A folder can't be merged with one inside it.
func TestMergeVolumeIntoItself(t *testing.T) {
	t.Parallel()
	m := newManager(t)
	write(t, m, "Content/Documents/a.pdf", "a")
	write(t, m, "Content/Documents/sub/b.pdf", "b")
	from := filepath.Join(m.Root(), "Content", "Documents", "sub")
	if err := m.MergeVolume(context.Background(), from, "Content/Documents", jobs.NewProgress()); !errors.Is(err, ErrBadName) {
		t.Errorf("err = %v", err)
	}
}

// The comparison alone answers before anything stops.
func TestMergeClashes(t *testing.T) {
	t.Parallel()
	m := newManager(t)
	write(t, m, "Apps/Documents/Inbox/scan.pdf", "mine")
	write(t, m, "Content/Documents/Inbox/scan.pdf", "theirs")
	from := filepath.Join(m.Root(), "Apps", "Documents")
	ce, err := m.MergeClashes(from, "Content/Documents")
	if err != nil || ce == nil || ce.Paths[0] != "Inbox/scan.pdf" {
		t.Fatalf("clashes = %+v, %v", ce, err)
	}
	if ce, err := m.MergeClashes(from, "Content/Nowhere"); ce != nil || err != nil {
		t.Errorf("missing destination: %+v, %v", ce, err)
	}
}

// A Mac's and a Synology's bookkeeping on both sides is no clash: the
// destination's copy stays, and the real files still merge.
func TestMergeVolumeSystemFiles(t *testing.T) {
	t.Parallel()
	m := newManager(t)
	write(t, m, "Apps/Documents/Inbox/.DS_Store", "mine")
	write(t, m, "Apps/Documents/Inbox/@eaDir/.DS_Store@SynoResource", "mine")
	write(t, m, "Apps/Documents/Inbox/scan.pdf", "scan")
	write(t, m, "Content/Documents/Inbox/.DS_Store", "theirs")
	write(t, m, "Content/Documents/Inbox/@eaDir/.DS_Store@SynoResource", "theirs")
	write(t, m, "Content/Documents/Inbox/old.pdf", "old")

	from := filepath.Join(m.Root(), "Apps", "Documents")
	if ce, err := m.MergeClashes(from, "Content/Documents"); ce != nil || err != nil {
		t.Fatalf("clashes = %+v, %v", ce, err)
	}
	if err := m.MergeVolume(context.Background(), from, "Content/Documents", jobs.NewProgress()); err != nil {
		t.Fatal(err)
	}
	for rel, want := range map[string]string{
		"Content/Documents/Inbox/.DS_Store":                     "theirs",
		"Content/Documents/Inbox/@eaDir/.DS_Store@SynoResource": "theirs",
		"Content/Documents/Inbox/scan.pdf":                      "scan",
		"Content/Documents/Inbox/old.pdf":                       "old",
	} {
		if got := read(t, m, rel); got != want {
			t.Errorf("%s = %q, want %q", rel, got, want)
		}
	}
	if _, err := os.Stat(from); !os.IsNotExist(err) {
		t.Error("the source survived")
	}
}
