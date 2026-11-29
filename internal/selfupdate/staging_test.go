package selfupdate

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Staged downloads an update abandoned go at start; one still being
// written (fresh), fogd itself, its .prev, and anything not named like a
// staged binary stay.
func TestSweepStaging(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	write := func(name string, age time.Duration) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		at := now.Add(-age)
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
		return p
	}
	gone := []string{
		write(".fogd-new-123456789", 2*time.Hour),
		write(".fogd-new-123456789.zst", 2*time.Hour),
		write(".fogd.Ab12Cd", 2*time.Hour),
		write(".fogd-rollback.xYz789", 2*time.Hour),
	}
	kept := []string{
		write(".fogd-new-987654321", time.Minute), // still coming down
		write(".fogd-new-987654321.zst", time.Minute),
		write(".fogd-new-1.gz", 2*time.Hour),
		write("fogd", 48*time.Hour),
		write("fogd.prev", 48*time.Hour),
		write("fogd-rollback", 48*time.Hour),
		write(".fogd.toolong1", 2*time.Hour),
		write(".fogd-new-x", 2*time.Hour),
	}
	sweepStaging(dir, now)
	for _, p := range gone {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s survived", filepath.Base(p))
		}
	}
	for _, p := range kept {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s was removed", filepath.Base(p))
		}
	}
}
