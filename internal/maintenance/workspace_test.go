package maintenance

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// srcRepo is a one-commit repository to check a workspace out from.
func srcRepo(t *testing.T) (dir, commit string) {
	t.Helper()
	dir = t.TempDir()
	run := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q")
	os.WriteFile(filepath.Join(dir, "app.py"), []byte("a = 1\n"), 0o644)
	run("add", "-A")
	run("commit", "-q", "-m", "init")
	return dir, run("rev-parse", "HEAD")
}

func TestWorkspaceGitDirIsOutsideTheSandbox(t *testing.T) {
	ctx := context.Background()
	src, commit := srcRepo(t)
	w, err := openWorkspace(ctx, t.TempDir(), 1, src, commit)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(w.Dir, ".git")); !os.IsNotExist(err) {
		t.Fatalf("the work tree the sandbox mounts holds a .git: %v", err)
	}
	if w.Base != commit {
		t.Fatalf("base %q, want %q", w.Base, commit)
	}
	again, err := openWorkspace(ctx, filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(w.Dir)))), 1, "", "")
	if err != nil || again.Base != commit {
		t.Fatalf("reopening: %+v, %v", again, err)
	}
}

// What the sandbox can write — the whole work tree — must not become a
// command fogd's git runs.
func TestWorkspaceGitIgnoresWhatTheSandboxWrites(t *testing.T) {
	ctx := context.Background()
	src, commit := srcRepo(t)
	w, err := openWorkspace(ctx, t.TempDir(), 1, src, commit)
	if err != nil {
		t.Fatal(err)
	}
	pwned := filepath.Join(t.TempDir(), "pwned")
	// As a sandbox command would: a .git of its own, with a filter and an
	// fsmonitor, and attributes that name the filter.
	os.MkdirAll(filepath.Join(w.Dir, ".git"), 0o755)
	os.WriteFile(filepath.Join(w.Dir, ".git", "config"), []byte("[filter \"x\"]\n\tclean = touch "+pwned+"\n[core]\n\tfsmonitor = touch "+pwned+"\n"), 0o644)
	os.WriteFile(filepath.Join(w.Dir, ".gitattributes"), []byte("* filter=x\n"), 0o644)
	os.WriteFile(filepath.Join(w.Dir, "app.py"), []byte("a = 2\n"), 0o644)

	diff, err := w.Diff(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diff, "+a = 2") {
		t.Fatalf("diff missing the change:\n%s", diff)
	}
	if _, err := w.Commit(ctx, "a is two", "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pwned); err == nil {
		t.Fatal("a filter the sandbox configured ran")
	}
}

func TestWorkspaceFilesStayInside(t *testing.T) {
	ctx := context.Background()
	src, commit := srcRepo(t)
	w, err := openWorkspace(ctx, t.TempDir(), 1, src, commit)
	if err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "secret"), []byte("s"), 0o600)
	os.Symlink(outside, filepath.Join(w.Dir, "out"))
	os.Symlink("../git", filepath.Join(w.Dir, "meta"))

	if err := w.Write("out/new", "x"); err == nil {
		t.Error("wrote through a symlink out of the workspace")
	}
	if _, err := os.Stat(filepath.Join(outside, "new")); err == nil {
		t.Error("a file landed outside the workspace")
	}
	if _, err := w.Read("out/secret", 0, 0); err == nil {
		t.Error("read through a symlink out of the workspace")
	}
	if err := w.Write("meta/config", "[core]\n"); err == nil {
		t.Error("wrote the git directory's config through a symlink")
	}
	if err := w.Write(".git/config", "x"); err == nil {
		t.Error("wrote .git/config")
	}
	if err := w.Write("lib/deep/new.py", "b = 1\n"); err != nil {
		t.Errorf("an ordinary new file: %v", err)
	}
}

// A workspace from before the git directory moved out keeps its base and
// mod, and loses whatever else its config said.
func TestWorkspaceMigratesTheOldLayout(t *testing.T) {
	ctx := context.Background()
	src, commit := srcRepo(t)
	data := t.TempDir()
	dir := workspaceDir(data, 1)
	os.MkdirAll(dir, 0o700)
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	run("fetch", "-q", "--no-tags", "--", src, "+refs/*:refs/src/*")
	run("checkout", "-q", "--detach", commit)
	run("config", "fog.base", commit)
	run("config", "fog.mod", `{"name":"m"}`)
	pwned := filepath.Join(t.TempDir(), "pwned")
	run("config", "filter.x.clean", "touch "+pwned)
	os.WriteFile(filepath.Join(dir, ".gitattributes"), []byte("* filter=x\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "app.py"), []byte("a = 3\n"), 0o644)

	w, err := openWorkspace(ctx, data, 1, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if w.Base != commit {
		t.Fatalf("base %q, want %q", w.Base, commit)
	}
	if m := workspaceMod(ctx, w.Dir); m == nil || m.Name != "m" {
		t.Fatalf("mod lost: %+v", m)
	}
	if _, err := os.Lstat(filepath.Join(dir, ".git")); !os.IsNotExist(err) {
		t.Fatal("the old .git is still in the work tree")
	}
	if diff, _ := w.Diff(ctx); !strings.Contains(diff, "+a = 3") {
		t.Fatalf("diff after migrating:\n%s", diff)
	}
	if _, err := os.Stat(pwned); err == nil {
		t.Fatal("the old config's filter ran")
	}
}
