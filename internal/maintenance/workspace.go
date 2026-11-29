package maintenance

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"gitea.lan/matthew/fog/internal/downstream"
	"gitea.lan/matthew/fog/internal/execx"
)

// Workspace is one case's copy of an app's code: a git work tree of what
// the app runs, which the mechanic reads, edits and tests, and whose changes
// it proposes as a patch. Nothing in it reaches a running app until the
// operator approves the plan that carries it (plan.go).
//
// The work tree is what the sandbox mounts (Run), so whatever runs there —
// the app's tests, a peer's fix, a command the model chose — can change any
// file in it. Its git directory therefore lives beside it, not in it
// (workspaceGitDir): fogd runs git as root on this tree afterwards, and a
// repository config the sandbox could write would be a command fogd runs
// (a filter, an fsmonitor). And every file fogd itself reads or writes here
// goes through an os.Root, so a symlink the sandbox leaves can't lead it out.
type Workspace struct {
	Dir  string // the work tree
	Base string // the commit it was checked out at
}

// workspaceDir is where a case's work tree lives.
func workspaceDir(dataDir string, caseID int64) string {
	return filepath.Join(dataDir, "maintenance", "cases", fmt.Sprint(caseID), "work")
}

// workspaceGitDir is the git directory of the work tree at dir: its
// sibling, outside what the sandbox mounts.
func workspaceGitDir(dir string) string {
	return filepath.Join(filepath.Dir(dir), "git")
}

// openWorkspace is the case's checkout, made on first use from src (the
// app's downstream repository, or its build checkout) at commit.
func openWorkspace(ctx context.Context, dataDir string, caseID int64, src, commit string) (*Workspace, error) {
	dir := workspaceDir(dataDir, caseID)
	if err := migrateWorkspace(dir); err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(workspaceGitDir(dir), "HEAD")); err == nil {
		base, _ := wsGit(ctx, dir, "config", "--get", "fog.base")
		return &Workspace{Dir: dir, Base: base}, nil
	}
	if src == "" || commit == "" {
		return nil, errors.New("this case has no app code to work on")
	}
	os.RemoveAll(dir)
	os.RemoveAll(workspaceGitDir(dir))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	steps := [][]string{
		{"init", "--quiet"},
		{"config", "core.bare", "false"},
		{"fetch", "--quiet", "--no-tags", "--", src, "+refs/*:refs/src/*"},
		{"checkout", "--quiet", "--detach", commit},
		{"config", "fog.base", commit},
	}
	for _, args := range steps {
		if _, err := wsGit(ctx, dir, args...); err != nil {
			os.RemoveAll(dir)
			return nil, fmt.Errorf("preparing the workspace: %w", err)
		}
	}
	return &Workspace{Dir: dir, Base: commit}, nil
}

// migrateWorkspace moves a work tree made before the git directory lived
// beside it (dir/.git) to the current layout. That .git was in the
// sandbox's reach, so of its config only fog's own keys are carried over:
// the rest is written fresh, and attributes it kept are dropped.
func migrateWorkspace(dir string) error {
	old := filepath.Join(dir, ".git")
	gitDir := workspaceGitDir(dir)
	if fi, err := os.Lstat(old); err != nil || !fi.IsDir() {
		return nil
	}
	if _, err := os.Lstat(gitDir); err == nil {
		return nil
	}
	cfg := filepath.Join(old, "config")
	keep := map[string]string{}
	for _, k := range []string{"fog.base", "fog.mod"} {
		// --file only parses the file; nothing in it is run.
		out, err := execx.Command(context.Background(), "git", "config", "--file", cfg, "--get", k).Output()
		if err == nil {
			keep[k] = strings.TrimSpace(string(out))
		}
	}
	if err := os.Rename(old, gitDir); err != nil {
		return fmt.Errorf("moving the workspace's git directory: %w", err)
	}
	os.Remove(filepath.Join(gitDir, "info", "attributes"))
	fresh := "[core]\n\trepositoryformatversion = 0\n\tfilemode = true\n\tbare = false\n"
	if err := os.WriteFile(filepath.Join(gitDir, "config"), []byte(fresh), 0o600); err != nil {
		return err
	}
	for _, k := range []string{"fog.base", "fog.mod"} {
		if v, ok := keep[k]; ok {
			if err := execx.Command(context.Background(), "git", "config", "--file", filepath.Join(gitDir, "config"), k, v).Run(); err != nil {
				return err
			}
		}
	}
	return nil
}

// rel cleans a workspace-relative path, refusing the repository's own
// metadata. Where it may lead is os.Root's to confine (root).
func (w *Workspace) rel(rel string) (string, error) {
	rel = filepath.Clean("/" + rel)[1:]
	if rel == "" {
		rel = "."
	}
	if rel == ".git" || strings.HasPrefix(rel, ".git/") {
		return "", errors.New("the workspace's .git is not part of the code")
	}
	return rel, nil
}

// root opens the work tree as an os.Root: no path through it, symlinks
// included, resolves outside it.
func (w *Workspace) root() (*os.Root, error) {
	return os.OpenRoot(w.Dir)
}

// readFile reads a workspace file through the root.
func (w *Workspace) readFile(rel string) ([]byte, error) {
	rel, err := w.rel(rel)
	if err != nil {
		return nil, err
	}
	r, err := w.root()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return r.ReadFile(rel)
}

// writeFile writes a workspace file, and the directories it needs, through
// the root.
func (w *Workspace) writeFile(rel string, b []byte) error {
	rel, err := w.rel(rel)
	if err != nil {
		return err
	}
	r, err := w.root()
	if err != nil {
		return err
	}
	defer r.Close()
	if d := filepath.Dir(rel); d != "." {
		if err := r.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	return r.WriteFile(rel, b, 0o644)
}

const (
	maxReadBytes  = 200 << 10
	maxToolOutput = 30 << 10
)

// List is the tracked and new files under a directory.
func (w *Workspace) List(ctx context.Context, dir string) (string, error) {
	dir, err := w.rel(dir)
	if err != nil {
		return "", err
	}
	out, err := wsGit(ctx, w.Dir, "ls-files", "--cached", "--others", "--exclude-standard", "--", dir)
	return clip(out, maxToolOutput), err
}

// Read is a file with line numbers, optionally a range of its lines.
func (w *Workspace) Read(rel string, from, to int) (string, error) {
	b, err := w.readFile(rel)
	if err != nil {
		return "", fmt.Errorf("no file %s", rel)
	}
	if len(b) > maxReadBytes && from == 0 {
		return "", fmt.Errorf("%s is %d bytes; read it in ranges of lines", rel, len(b))
	}
	lines := strings.Split(string(b), "\n")
	if from < 1 {
		from = 1
	}
	if to < 1 || to > len(lines) {
		to = len(lines)
	}
	var sb strings.Builder
	for i := from; i <= to; i++ {
		fmt.Fprintf(&sb, "%5d  %s\n", i, lines[i-1])
	}
	return clip(sb.String(), maxReadBytes), nil
}

// Search is git grep over the workspace.
func (w *Workspace) Search(ctx context.Context, pattern, dir string) (string, error) {
	if dir == "" {
		dir = "."
	}
	dir, err := w.rel(dir)
	if err != nil {
		return "", err
	}
	out, err := wsGit(ctx, w.Dir, "grep", "-n", "-I", "--untracked", "-E", "-e", pattern, "--", dir)
	if err != nil && out == "" {
		return "no matches", nil
	}
	return clip(out, maxToolOutput), nil
}

// Write replaces (or creates) a file.
func (w *Workspace) Write(rel, content string) error {
	return w.writeFile(rel, []byte(content))
}

// Edit replaces the one occurrence of old with new.
func (w *Workspace) Edit(rel, old, new string) error {
	b, err := w.readFile(rel)
	if err != nil {
		return fmt.Errorf("no file %s", rel)
	}
	switch n := strings.Count(string(b), old); {
	case old == "":
		return errors.New("old text is empty; use write to create a file")
	case n == 0:
		return fmt.Errorf("the old text isn't in %s", rel)
	case n > 1:
		return fmt.Errorf("the old text appears %d times in %s; give more of it", n, rel)
	}
	return w.writeFile(rel, []byte(strings.Replace(string(b), old, new, 1)))
}

// Diff is every change in the workspace against its base.
func (w *Workspace) Diff(ctx context.Context) (string, error) {
	wsGit(ctx, w.Dir, "add", "--all", "--intent-to-add")
	out, err := wsGit(ctx, w.Dir, "diff", w.Base, "--")
	if err == nil && strings.TrimSpace(out) == "" {
		return "no changes", nil
	}
	return clip(out, maxReadBytes), err
}

// Commit records the workspace's changes as one patch on its base, with
// fog's trailers, and returns the commit. A second proposal replaces the
// first: the patch is always base plus everything changed.
func (w *Workspace) Commit(ctx context.Context, subject, body string, trailers [][2]string) (string, error) {
	subject = strings.TrimSpace(subject)
	if subject == "" || strings.ContainsAny(subject, "\r\n") {
		return "", errors.New("a patch needs a one-line subject")
	}
	if _, err := wsGit(ctx, w.Dir, "add", "--all"); err != nil {
		return "", err
	}
	if out, _ := wsGit(ctx, w.Dir, "diff", "--cached", "--stat", w.Base, "--"); strings.TrimSpace(out) == "" {
		return "", errors.New("there are no changes to propose")
	}
	tree, err := wsGit(ctx, w.Dir, "write-tree")
	if err != nil {
		return "", err
	}
	msg := subject + "\n"
	if b := strings.TrimSpace(body); b != "" {
		msg += "\n" + b + "\n"
	}
	msg += "\n"
	for _, t := range trailers {
		if t[1] != "" {
			msg += t[0] + ": " + t[1] + "\n"
		}
	}
	return wsGitIn(ctx, w.Dir, msg, "commit-tree", tree, "-p", w.Base, "-F", "-")
}

// Manifest is the maintenance block of the app's fog.yaml, as the
// workspace has it: how to test the app in a sandbox.
type Manifest struct {
	// Image runs the sandbox: a toolchain image (golang:1.25, ruby:3.4).
	Image string `yaml:"image"`
	// Test is the command that tests the app, run in /work.
	Test string `yaml:"test"`
}

// ReadManifest reads fog.yaml's maintenance block from the workspace.
func (w *Workspace) ReadManifest() Manifest {
	var m struct {
		Maintenance Manifest `yaml:"maintenance"`
	}
	for _, name := range []string{"fog.yaml", "fog.yml", ".fog.yaml"} {
		if b, err := w.readFile(name); err == nil && len(b) < 1<<20 && yaml.Unmarshal(b, &m) == nil {
			return m.Maintenance
		}
	}
	return Manifest{}
}

var imageRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._/:@-]{0,200}$`)

// runTimeout bounds one sandbox command.
const runTimeout = 10 * time.Minute

// Run executes a command in a throwaway container with the workspace at
// /work: no network, no capabilities, bounded memory and processes. The
// image is the app's own declaration (fog.yaml maintenance.image); without
// one there is nowhere to run.
func (w *Workspace) Run(ctx context.Context, command string) (string, error) {
	img := w.ReadManifest().Image
	if img == "" {
		return "", errors.New("the app's fog.yaml declares no maintenance.image, so there is no sandbox to run commands in; reason from the code instead, or say what the operator should declare")
	}
	if !imageRE.MatchString(img) {
		return "", fmt.Errorf("maintenance.image %q is not an image reference", img)
	}
	ctx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()
	cmd := execx.Command(ctx, "docker", "run", "--rm", "--network", "none", "--cap-drop", "ALL",
		"--security-opt", "no-new-privileges", "--memory", "2g", "--cpus", "2", "--pids-limit", "512",
		"-v", w.Dir+":/work", "-w", "/work", "--entrypoint", "sh", img, "-c", command)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	text := clip(out.String(), maxToolOutput)
	if ctx.Err() != nil {
		return text, fmt.Errorf("the command ran past %s and was stopped", runTimeout)
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return fmt.Sprintf("%s\n(exit status %d)", text, exit.ExitCode()), nil
	}
	if err != nil {
		return text, fmt.Errorf("the sandbox didn't start: %w", err)
	}
	return text + "\n(exit status 0)", nil
}

// Remove deletes the case's workspace, its git directory with it.
func removeWorkspace(dataDir string, caseID int64) error {
	return os.RemoveAll(filepath.Dir(workspaceDir(dataDir, caseID)))
}

// clip keeps the end of s within max bytes: the end of a log or a test run
// is where the answer usually is.
func clip(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return "… (cut)\n" + s[len(s)-max:]
}

func wsGit(ctx context.Context, dir string, args ...string) (string, error) {
	return wsGitIn(ctx, dir, "", args...)
}

// wsGitIn runs git on the work tree at dir with its git directory beside
// it (workspaceGitDir). Config comes only from that directory, which the
// sandbox can't reach; hooks and fsmonitor are off regardless.
func wsGitIn(ctx context.Context, dir, stdin string, args ...string) (string, error) {
	if err := migrateWorkspace(dir); err != nil {
		return "", err
	}
	full := append([]string{"-C", dir, "--git-dir", workspaceGitDir(dir), "--work-tree", dir,
		"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "commit.gpgsign=false",
		"-c", "user.name=Fog mechanic", "-c", "user.email=mechanic@fog"}, args...)
	cmd := execx.Command(ctx, "git", full...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_ATTR_NOSYSTEM=1", "GIT_COMMITTER_NAME=Fog", "GIT_COMMITTER_EMAIL=fog@localhost")
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		return strings.TrimSpace(out.String()), fmt.Errorf("git %s: %s", args[0], msg)
	}
	return strings.TrimSpace(out.String()), nil
}

// setMod remembers the mod a proposal belongs to, for the plan that
// applies it to save beside the stack.
func (w *Workspace) setMod(ctx context.Context, m downstream.Mod) error {
	b, _ := json.Marshal(m)
	_, err := wsGit(ctx, w.Dir, "config", "fog.mod", string(b))
	return err
}

// clearMod forgets a mod an earlier proposal belonged to, when the one
// replacing it is a plain patch.
func (w *Workspace) clearMod(ctx context.Context) error {
	if workspaceMod(ctx, w.Dir) == nil {
		return nil
	}
	_, err := wsGit(ctx, w.Dir, "config", "--unset", "fog.mod")
	return err
}

// mod is the mod the workspace's proposal belongs to, if any.
func workspaceMod(ctx context.Context, dir string) *downstream.Mod {
	raw, err := wsGit(ctx, dir, "config", "--get", "fog.mod")
	if err != nil || raw == "" {
		return nil
	}
	var m downstream.Mod
	if json.Unmarshal([]byte(raw), &m) != nil {
		return nil
	}
	return &m
}
