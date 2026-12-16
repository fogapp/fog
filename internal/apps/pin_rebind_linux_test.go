//go:build linux

package apps

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// A pin follows its volume to a new folder, and a pin whose old folder is
// gone is replaced, not refused. Needs root (bind mounts).
func TestPinRebindAfterSourceGone(t *testing.T) {
	if os.Geteuid() != 0 || os.Getenv("FOG_TEST_BIND") == "" {
		t.Skip("set FOG_TEST_BIND=1 and run as root on Linux")
	}
	root := t.TempDir()
	binds := filepath.Join(t.TempDir(), BindsDirName)
	os.MkdirAll(filepath.Join(root, "Apps", "Documents"), 0o755)
	os.WriteFile(filepath.Join(root, "Apps", "Documents", "a.pdf"), []byte("a"), 0o644)
	os.MkdirAll(filepath.Join(root, "Content", "Documents"), 0o755)
	os.WriteFile(filepath.Join(root, "Content", "Documents", "b.pdf"), []byte("b"), 0o644)
	target := filepath.Join(binds, "office", "files")
	t.Cleanup(func() {
		unpinBind(binds, filepath.Join(binds, "office"))
		unix.Unmount(binds, unix.MNT_DETACH) // the tmpfs ensureBindsTmpfs made
	})

	if err := pinBind(binds, root, "Apps/Documents", target, ""); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(target, "a.pdf")); string(b) != "a" {
		t.Fatalf("first pin: %q", b)
	}
	// The old folder goes (merged away), then the volume is pinned anew.
	if err := os.RemoveAll(filepath.Join(root, "Apps", "Documents")); err != nil {
		t.Fatal(err)
	}
	if err := pinBind(binds, root, "Content/Documents", target, "1000:1000"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(target, "b.pdf")); string(b) != "b" {
		t.Fatalf("re-pinned: %q", b)
	}
	if err := unpinOne(target); err != nil {
		t.Fatal(err)
	}
}
