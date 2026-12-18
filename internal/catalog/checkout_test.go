package catalog

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

// checkout is a repository beside fog, read as its origin has it now.
// Nobody keeps every one of them pulled, and a test that read a stale one
// off the disk would report old news as a broken catalog. So its default
// branch is fetched, and files are read from there: the branch and the
// files checked out stay as they were. A file changed here (committed or
// not) since leaving origin's branch is read from the disk instead, so an
// entry can be tested before it is pushed.
//
// A directory that isn't a git checkout is read as it stands.
type checkout struct {
	dir     string
	ref     string          // "" reads the directory as it stands
	changed map[string]bool // paths to read from the disk, not from ref
	note    string          // why this may not be the latest, for a failure's log
	files   func() (fs.FS, error)
}

const fetchTimeout = 20 * time.Second

var (
	checkoutsMu sync.Mutex
	checkouts   = map[string]func() *checkout{}
)

// openCheckout fetches a repository once per test run, however many tests
// read it.
func openCheckout(dir string) *checkout {
	checkoutsMu.Lock()
	open, ok := checkouts[dir]
	if !ok {
		open = sync.OnceValue(func() *checkout { return newCheckout(dir) })
		checkouts[dir] = open
	}
	checkoutsMu.Unlock()
	return open()
}

// openCheckouts is openCheckout for many, fetched at the same time.
func openCheckouts(dirs []string) {
	var wg sync.WaitGroup
	for _, dir := range dirs {
		wg.Go(func() { openCheckout(dir) })
	}
	wg.Wait()
}

func newCheckout(dir string) *checkout {
	c := &checkout{dir: dir}
	c.files = sync.OnceValues(c.load)
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return c
	}
	if _, err := gitIn(dir, "fetch", "--quiet", "--no-tags", "origin"); err != nil {
		c.note = fmt.Sprintf("%s: couldn't fetch, so this is origin as last fetched: %v", dir, err)
	}
	const ref = "refs/remotes/origin/HEAD"
	changed, err := changedSince(dir, ref)
	if err != nil {
		c.note = fmt.Sprintf("%s: read as checked out, which may be behind its origin: %v", dir, err)
		return c
	}
	c.ref, c.changed = ref, changed
	return c
}

// changedSince lists the files that differ on the disk from where this
// checkout left ref: its own changes, and none of what ref did since.
func changedSince(dir, ref string) (map[string]bool, error) {
	base, err := gitIn(dir, "merge-base", "HEAD", ref)
	if err != nil {
		return nil, err
	}
	tracked, err := gitIn(dir, "diff", "--name-only", "--no-renames", "-z", strings.TrimSpace(string(base)))
	if err != nil {
		return nil, err
	}
	untracked, err := gitIn(dir, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	changed := map[string]bool{}
	for _, name := range strings.Split(string(tracked)+string(untracked), "\x00") {
		if name != "" {
			changed[name] = true
		}
	}
	return changed, nil
}

// read is one file, and where it was read from.
func (c *checkout) read(name string) (raw []byte, from string, err error) {
	path := filepath.Join(c.dir, name)
	if c.ref == "" || c.changed[name] {
		raw, err = os.ReadFile(path)
		return raw, path, err
	}
	raw, err = gitIn(c.dir, "show", c.ref+":"+name)
	return raw, path + " at its origin", err
}

func (c *checkout) load() (fs.FS, error) {
	if c.ref == "" {
		return os.DirFS(c.dir), nil
	}
	archive, err := gitIn(c.dir, "archive", "--format=tar", c.ref)
	if err != nil {
		return nil, err
	}
	files := fstest.MapFS{}
	for r := tar.NewReader(bytes.NewReader(archive)); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		data, err := io.ReadAll(r)
		if err != nil {
			return nil, err
		}
		files[h.Name] = &fstest.MapFile{Data: data, Mode: 0o644}
	}
	for name := range c.changed {
		data, err := os.ReadFile(filepath.Join(c.dir, name))
		if errors.Is(err, fs.ErrNotExist) {
			delete(files, name)
			continue
		}
		if err != nil {
			return nil, err
		}
		files[name] = &fstest.MapFile{Data: data, Mode: 0o644}
	}
	return files, nil
}

// gitIn runs git in dir without ever asking for a password or taking a lock it
// can do without.
func gitIn(dir string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	cmd.WaitDelay = time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// A checkout that is behind reads as its origin does, except for what was
// changed in it, and is left as it was.
func TestCheckoutReadsItsOrigin(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	tmp := t.TempDir()
	origin, clone := filepath.Join(tmp, "origin"), filepath.Join(tmp, "clone")
	run := func(dir string, args ...string) string {
		t.Helper()
		out, err := gitIn(dir, append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com",
			"-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	write := func(dir, name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commit := func(dir string) {
		t.Helper()
		run(dir, "add", "-A")
		run(dir, "commit", "-q", "-m", "x")
	}

	run(tmp, "init", "-q", "-b", "main", origin)
	for _, name := range []string{"stale", "edited", "committed", "deleted"} {
		write(origin, name, "old")
	}
	commit(origin)
	run(tmp, "clone", "-q", origin, clone)
	for _, name := range []string{"stale", "edited", "added"} {
		write(origin, name, "new")
	}
	commit(origin)
	write(clone, "committed", "mine")
	commit(clone)
	write(clone, "edited", "mine")
	write(clone, "untracked", "mine")
	if err := os.Remove(filepath.Join(clone, "deleted")); err != nil {
		t.Fatal(err)
	}
	head, status := run(clone, "rev-parse", "HEAD"), run(clone, "status", "--porcelain")

	check := func(c *checkout, want map[string]string) {
		t.Helper()
		files, err := c.files()
		if err != nil {
			t.Fatal(err)
		}
		for name, want := range want {
			raw, _, err := c.read(name)
			if err != nil {
				raw = nil
			}
			inFS, err := fs.ReadFile(files, name)
			if err != nil {
				inFS = nil
			}
			if string(raw) != want || string(inFS) != want {
				t.Errorf("%s = %q alone, %q among the files; want %q", name, raw, inFS, want)
			}
		}
	}
	c := newCheckout(clone)
	if c.note != "" {
		t.Error(c.note)
	}
	check(c, map[string]string{"stale": "new", "added": "new", "edited": "mine",
		"committed": "mine", "untracked": "mine", "deleted": ""})
	if run(clone, "rev-parse", "HEAD") != head || run(clone, "status", "--porcelain") != status {
		t.Error("reading a checkout changed it")
	}

	// With its origin out of reach it reads what was last fetched, and says so.
	if err := os.Rename(origin, origin+"-gone"); err != nil {
		t.Fatal(err)
	}
	c = newCheckout(clone)
	if !strings.Contains(c.note, "couldn't fetch") {
		t.Errorf("note = %q", c.note)
	}
	check(c, map[string]string{"stale": "new", "edited": "mine"})

	// A plain directory is read as it stands.
	plain := t.TempDir()
	write(plain, "stale", "old")
	check(newCheckout(plain), map[string]string{"stale": "old"})
}
