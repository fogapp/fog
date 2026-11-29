package selfupdate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A fogd built on the box goes in through the same swap as a release: the
// previous binary kept, the trial marker written, fog restarted.
func TestApplyLocalSwapsInABuiltBinary(t *testing.T) {
	t.Parallel()
	u, exe := applyFixture(t, "old", "unused", nil)
	built := filepath.Join(t.TempDir(), "fogd-local")
	os.WriteFile(built, []byte("patched"), 0o755)
	exited := make(chan int, 1)
	if err := u.ApplyLocal(t.Context(), built, "v9.0.0+fog.abc123", func(code int) { exited <- code }); err != nil {
		t.Fatal(err)
	}
	<-exited
	if b, _ := os.ReadFile(exe); string(b) != "patched" {
		t.Fatalf("exe = %q", b)
	}
	if b, _ := os.ReadFile(exe + ".prev"); string(b) != "old" {
		t.Fatalf("prev = %q", b)
	}
	if p, err := readPending(exe + pendingSuffix); err != nil || p.ToVersion != "v9.0.0+fog.abc123" {
		t.Fatalf("pending = %+v, %v", p, err)
	}
}

// A release can't replace a fogd that runs local patches: it would drop
// them without a word.
func TestApplyRefusesToDropLocalPatches(t *testing.T) {
	t.Parallel()
	u, _ := applyFixture(t, "old", "new", nil)
	u.LocalChanges = func() string { return "fog runs 2 local patches" }
	if err := u.Apply(t.Context(), func(int) {}); err == nil || !strings.Contains(err.Error(), "local patches") {
		t.Fatalf("err = %v", err)
	}
}
