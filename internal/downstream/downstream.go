// Package downstream keeps each git app's local changes: a bare repository
// fog holds per app, where the app's patches sit as ordinary commits on top
// of the upstream commit they were made against.
//
// A build of an app with patches builds that stack instead of the upstream
// branch head, so a local change survives every rebuild; when upstream moves,
// the stack is replayed onto the new head (Restack) instead of being thrown
// away. Each patch carries its story in its trailers — why it exists, which
// error it fixes, how far it has got upstream — so it can leave as it is, as
// a pull request or a mailed patch, without being rewritten. See
// docs/maintenance.md.
//
// Refs in a downstream repo:
//
//	refs/fog/base         the upstream commit the stack sits on
//	refs/heads/local      base plus the patches: what a build checks out
//	refs/fog/origin/*     upstream's branches, as the build checkout last fetched them
//	refs/fog/built/<sha>  every stack fog built, kept so a rollback can rebuild it
package downstream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"gitea.lan/matthew/fog/internal/execx"
)

const (
	refBase  = "refs/fog/base"
	refLocal = "refs/heads/local"
)

// Repos is every app's downstream repository, under one directory.
type Repos struct {
	Dir string // <DataDir>/downstream

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// Repo is one app's downstream repository.
type Repo struct {
	path string
}

// Path is the repository's directory: a remote a checkout can fetch from.
func (r *Repo) Path() string { return r.path }

func (rs *Repos) path(app string) string { return filepath.Join(rs.Dir, app+".git") }

// Lock serialises every change to one app's repository; the returned func
// unlocks it.
func (rs *Repos) Lock(app string) func() {
	rs.mu.Lock()
	if rs.locks == nil {
		rs.locks = map[string]*sync.Mutex{}
	}
	l, ok := rs.locks[app]
	if !ok {
		l = &sync.Mutex{}
		rs.locks[app] = l
	}
	rs.mu.Unlock()
	l.Lock()
	return l.Unlock
}

// Get is the app's repository, or nil when it has none — an app nobody
// has patched.
func (rs *Repos) Get(app string) *Repo {
	if rs == nil {
		return nil
	}
	p := rs.path(app)
	if st, err := os.Stat(filepath.Join(p, "HEAD")); err != nil || !st.Mode().IsRegular() {
		return nil
	}
	return &Repo{path: p}
}

// Create makes the app's repository with its stack empty on base, taking
// upstream's history from the app's build checkout. base must be a commit
// that checkout has. Caller holds the app's lock.
func (rs *Repos) Create(ctx context.Context, app, checkout, base string) (*Repo, error) {
	if r := rs.Get(app); r != nil {
		return r, nil
	}
	if err := validSHA(base); err != nil {
		return nil, err
	}
	p := rs.path(app)
	if err := os.MkdirAll(rs.Dir, 0o700); err != nil {
		return nil, err
	}
	os.RemoveAll(p)
	if _, err := git(ctx, "", nil, "init", "--bare", "--quiet", "--", p); err != nil {
		return nil, fmt.Errorf("creating the downstream repository: %w", err)
	}
	r := &Repo{path: p}
	if err := r.FetchFrom(ctx, checkout); err != nil {
		os.RemoveAll(p)
		return nil, err
	}
	// The deployed commit may sit behind the branch the checkout has now;
	// it is in the history the fetch brought, or the checkout never had it.
	if _, err := r.git(ctx, nil, "cat-file", "-e", base+"^{commit}"); err != nil {
		os.RemoveAll(p)
		return nil, fmt.Errorf("commit %.12s is not in the build checkout", base)
	}
	for _, ref := range []string{refBase, refLocal} {
		if _, err := r.git(ctx, nil, "update-ref", ref, base); err != nil {
			os.RemoveAll(p)
			return nil, err
		}
	}
	r.git(ctx, nil, "symbolic-ref", "HEAD", refLocal)
	return r, nil
}

// Retire moves the app's repository aside when the app is deleted: its
// patches are the operator's work, so they are kept, but an app created
// later under the same name must not inherit them. A missing repository is
// no error.
func (rs *Repos) Retire(app string) error {
	if rs == nil || rs.Get(app) == nil {
		return nil
	}
	dir := filepath.Join(rs.Dir, ".retired")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Rename(rs.path(app), filepath.Join(dir, app+"-"+time.Now().UTC().Format("20060102T150405")+".git"))
}

// FetchFrom brings the build checkout's view of upstream in: its remote
// branches, as refs/fog/origin/*.
func (r *Repo) FetchFrom(ctx context.Context, checkout string) error {
	if _, err := r.git(ctx, nil, "fetch", "--quiet", "--no-tags", "--", checkout, "+refs/remotes/origin/*:refs/fog/origin/*"); err != nil {
		return fmt.Errorf("fetching upstream from the build checkout: %w", err)
	}
	return nil
}

// Ref resolves a ref to its commit, "" when it doesn't exist.
func (r *Repo) Ref(ctx context.Context, ref string) string {
	out, err := r.git(ctx, nil, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		return ""
	}
	return out
}

// Base is the upstream commit the stack sits on.
func (r *Repo) Base(ctx context.Context) string { return r.Ref(ctx, refBase) }

// Local is the tip of the stack: what a build checks out.
func (r *Repo) Local(ctx context.Context) string { return r.Ref(ctx, refLocal) }

// Upstream is the head of an upstream branch as last fetched, "" before any
// fetch brought it.
func (r *Repo) Upstream(ctx context.Context, branch string) string {
	return r.Ref(ctx, "refs/fog/origin/"+branch)
}

// Patched reports whether the stack holds anything: an app whose stack is
// empty builds exactly what upstream has.
func (r *Repo) Patched(ctx context.Context) bool {
	base, local := r.Base(ctx), r.Local(ctx)
	return base != "" && local != "" && base != local
}

// MarkBuilt keeps a stack a build used, so rolling back to it later can
// rebuild it after the stack itself has moved on.
func (r *Repo) MarkBuilt(ctx context.Context, sha string) error {
	if err := validSHA(sha); err != nil {
		return err
	}
	_, err := r.git(ctx, nil, "update-ref", "refs/fog/built/"+sha, sha)
	return err
}

// ---- patches ----

// Upstream statuses. A patch with no Upstream-Status trailer is StatusLocal.
const (
	StatusLocal     = "local"      // made here, not yet offered upstream
	StatusProposed  = "proposed"   // offered upstream: "proposed <url>"
	StatusAccepted  = "accepted"   // upstream took it; the next restack drops it
	StatusDeclined  = "declined"   // upstream said no: "declined <reason>"
	StatusLocalOnly = "local-only" // never meant for upstream
)

// Trailers fog reads and writes on a patch.
const (
	TrailerStatus = "Upstream-Status"
	TrailerCase   = "Fog-Case"
	TrailerError  = "Fixes-Error"
	TrailerMod    = "Fog-Mod"
	// TrailerPatch names the patch on Patch (the public registry) this
	// commit was installed from, or was published as.
	TrailerPatch = "Patch-Id"
)

// Patch is one commit of the stack.
type Patch struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject"`
	Author  string `json:"author"`
	Date    string `json:"date"`
	// Status is the first word of Upstream-Status; Detail the rest (a URL
	// for proposed, a reason for declined).
	Status string `json:"status" ts:"\"local\" | \"proposed\" | \"accepted\" | \"declined\" | \"local-only\""`
	Detail string `json:"detail,omitempty"`
	Case   string `json:"case,omitempty"`
	Error  string `json:"fixesError,omitempty"`
	Mod    string `json:"mod,omitempty"`
	// PatchID is the patch on Patch this one came from or was published as.
	PatchID string `json:"patchId,omitempty"`
	// Extension says the patch only adds to the app's declared extension
	// directory, so no upstream release can conflict with it (set by the
	// Maintenance drift, which knows the app's manifest).
	Extension bool `json:"extension,omitempty"`
}

// Commit is one upstream commit, for the incoming list.
type Commit struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject"`
	Author  string `json:"author"`
	Date    string `json:"date"`
}

const (
	fieldSep  = "\x1f"
	recordSep = "\x1e"
)

// Patches lists the stack, oldest first.
func (r *Repo) Patches(ctx context.Context) ([]Patch, error) {
	base, local := r.Base(ctx), r.Local(ctx)
	if base == "" || local == "" {
		return []Patch{}, nil
	}
	return patchesIn(ctx, r.path, base, local)
}

func patchesIn(ctx context.Context, repo, from, to string) ([]Patch, error) {
	format := strings.Join([]string{"%H", "%s", "%an", "%aI",
		"%(trailers:key=" + TrailerStatus + ",valueonly,separator=%x20)",
		"%(trailers:key=" + TrailerCase + ",valueonly,separator=%x20)",
		"%(trailers:key=" + TrailerError + ",valueonly,separator=%x20)",
		"%(trailers:key=" + TrailerMod + ",valueonly,separator=%x20)",
		"%(trailers:key=" + TrailerPatch + ",valueonly,separator=%x20)"}, "%x1f") + "%x1e"
	out, err := gitRaw(ctx, repo, nil, "log", "--reverse", "--no-merges", "--format="+format, from+".."+to, "--")
	if err != nil {
		return nil, err
	}
	patches := []Patch{}
	for _, rec := range strings.Split(out, recordSep) {
		f := strings.Split(strings.TrimLeft(rec, "\n"), fieldSep)
		if len(f) < 9 {
			continue
		}
		p := Patch{SHA: f[0], Subject: f[1], Author: f[2], Date: f[3],
			Case: strings.TrimSpace(f[5]), Error: strings.TrimSpace(f[6]), Mod: strings.TrimSpace(f[7]), PatchID: strings.TrimSpace(f[8])}
		p.Status, p.Detail = splitStatus(strings.TrimSpace(f[4]))
		patches = append(patches, p)
	}
	return patches, nil
}

func splitStatus(v string) (string, string) {
	if v == "" {
		return StatusLocal, ""
	}
	word, rest, _ := strings.Cut(v, " ")
	switch word {
	case StatusLocal, StatusProposed, StatusAccepted, StatusDeclined, StatusLocalOnly:
		return word, strings.TrimSpace(rest)
	}
	return StatusLocal, v
}

// Log lists the commits in from..to of a repository (newest first, at
// most limit) — the incoming list, read from a downstream repo or a build
// checkout alike.
func Log(ctx context.Context, repo, from, to string, limit int) ([]Commit, error) {
	if to == "" {
		return []Commit{}, nil
	}
	rng := to
	if from != "" {
		rng = from + ".." + to
	}
	out, err := gitRaw(ctx, repo, nil, "log", fmt.Sprintf("--max-count=%d", limit), "--format=%H%x1f%s%x1f%an%x1f%aI%x1e", rng, "--")
	if err != nil {
		return nil, err
	}
	commits := []Commit{}
	for _, rec := range strings.Split(out, recordSep) {
		f := strings.Split(strings.TrimLeft(rec, "\n"), fieldSep)
		if len(f) < 4 {
			continue
		}
		commits = append(commits, Commit{SHA: f[0], Subject: f[1], Author: f[2], Date: f[3]})
	}
	return commits, nil
}

// Count is how many commits from..to holds.
func Count(ctx context.Context, repo, from, to string) int {
	if from == "" || to == "" {
		return 0
	}
	out, err := git(ctx, repo, nil, "rev-list", "--count", from+".."+to, "--")
	if err != nil {
		return 0
	}
	n := 0
	fmt.Sscanf(out, "%d", &n)
	return n
}

// maxShow bounds a diff shown in the UI or handed to the mechanic.
const maxShow = 512 << 10

// Show is one commit as a patch: message, stat and diff.
func Show(ctx context.Context, repo, sha string) (string, error) {
	if err := validSHA(sha); err != nil {
		return "", err
	}
	out, err := gitRaw(ctx, repo, nil, "show", "--stat", "--patch", "--format=fuller", sha, "--")
	if err != nil {
		return "", fmt.Errorf("no commit %.12s", sha)
	}
	if len(out) > maxShow {
		out = out[:maxShow] + "\n… (cut: the diff is longer than this view shows)\n"
	}
	return out, nil
}

// Show is one commit of this repository as a patch.
func (r *Repo) Show(ctx context.Context, sha string) (string, error) { return Show(ctx, r.path, sha) }

// FormatPatch is one patch as git format-patch writes it: the mailable,
// applicable form a patch leaves fog in.
func (r *Repo) FormatPatch(ctx context.Context, sha string) (string, error) {
	if err := validSHA(sha); err != nil {
		return "", err
	}
	if !r.inStack(ctx, sha) {
		return "", fmt.Errorf("%.12s is not one of this app's patches", sha)
	}
	return gitRaw(ctx, r.path, nil, "format-patch", "--stdout", "-1", sha, "--")
}

// Apply adds patches to the top of the stack: an mbox of format-patch
// output, or a bare diff with the subject to commit it under. It returns
// the patches it added. Caller holds the app's lock.
func (r *Repo) Apply(ctx context.Context, patch, subject, author string) ([]Patch, error) {
	before := r.Local(ctx)
	if before == "" {
		return nil, errors.New("the downstream repository has no stack")
	}
	if strings.TrimSpace(patch) == "" {
		return nil, errors.New("the patch is empty")
	}
	mbox := strings.HasPrefix(patch, "From ")
	if !mbox && strings.TrimSpace(subject) == "" {
		return nil, errors.New("a bare diff needs a subject to commit it under")
	}
	tip, err := r.inWorktree(ctx, before, func(w *worktree) error {
		if mbox {
			if _, err := w.git(ctx, strings.NewReader(patch), "am", "--3way", "--keep-cr"); err != nil {
				w.git(ctx, nil, "am", "--abort")
				return fmt.Errorf("the patch does not apply to this app's code: %w", err)
			}
			return nil
		}
		if _, err := w.git(ctx, strings.NewReader(patch), "apply", "--index", "--3way", "-"); err != nil {
			return fmt.Errorf("the diff does not apply to this app's code: %w", err)
		}
		env := []string{}
		if name, email, ok := parseAuthor(author); ok {
			env = append(env, "GIT_AUTHOR_NAME="+name, "GIT_AUTHOR_EMAIL="+email)
		}
		_, err := w.gitEnv(ctx, env, strings.NewReader(strings.TrimSpace(subject)+"\n"), "commit", "--quiet", "-F", "-")
		return err
	})
	if err != nil {
		return nil, err
	}
	if _, err := r.git(ctx, nil, "update-ref", refLocal, tip, before); err != nil {
		return nil, err
	}
	return patchesIn(ctx, r.path, before, tip)
}

// Drop takes one patch out of the stack, replaying the ones above it.
// Caller holds the app's lock.
func (r *Repo) Drop(ctx context.Context, sha string) error {
	return r.rewrite(ctx, sha, func(p *step) { p.drop = true })
}

// SetStatus records how far a patch has got upstream, rewriting its
// Upstream-Status trailer. Caller holds the app's lock.
func (r *Repo) SetStatus(ctx context.Context, sha, status string) error {
	status = strings.TrimSpace(status)
	word, _ := splitStatus(status)
	if status == "" || !strings.HasPrefix(status, word) || strings.ContainsAny(status, "\r\n") {
		return fmt.Errorf("%q is not an upstream status", status)
	}
	return r.rewrite(ctx, sha, func(p *step) { p.trailers = map[string]string{TrailerStatus: status} })
}

// rewrite replays the stack onto its own base with one patch changed.
func (r *Repo) rewrite(ctx context.Context, sha string, change func(*step)) error {
	if err := validSHA(sha); err != nil {
		return err
	}
	base, local := r.Base(ctx), r.Local(ctx)
	patches, err := r.Patches(ctx)
	if err != nil {
		return err
	}
	steps := make([]step, 0, len(patches))
	found := false
	for _, p := range patches {
		s := step{sha: p.SHA}
		if strings.HasPrefix(p.SHA, sha) {
			change(&s)
			found = true
		}
		steps = append(steps, s)
	}
	if !found {
		return fmt.Errorf("%.12s is not one of this app's patches", sha)
	}
	res, err := r.replay(ctx, base, steps, false)
	if err != nil {
		return err
	}
	if res.Conflict != nil {
		return fmt.Errorf("the patches above %.12s no longer apply without it: %s conflicts in %s",
			sha, res.Conflict.SHA[:12], strings.Join(res.Conflict.Files, ", "))
	}
	_, err = r.git(ctx, nil, "update-ref", refLocal, res.Tip, local)
	return err
}

func (r *Repo) inStack(ctx context.Context, sha string) bool {
	patches, err := r.Patches(ctx)
	if err != nil {
		return false
	}
	for _, p := range patches {
		if strings.HasPrefix(p.SHA, sha) {
			return true
		}
	}
	return false
}

// ---- replaying ----

// step is one patch of a replay: cherry-picked as it is, dropped, or with
// trailers changed.
type step struct {
	sha      string
	drop     bool
	trailers map[string]string
	// strip removes these trailers from the message: fog's own, from a
	// patch on its way upstream.
	strip []string
}

// Conflict is a patch that does not apply where a replay put it.
type Conflict struct {
	SHA     string   `json:"sha"`
	Subject string   `json:"subject"`
	Files   []string `json:"files"`
}

type replayResult struct {
	Tip string
	// Absorbed are the patches that came out empty: what they change, the
	// commit they were replayed onto already has.
	Absorbed []string
	Conflict *Conflict
}

// replay cherry-picks steps onto onto in a scratch worktree. A step that
// conflicts stops the replay and is reported, with nothing changed. With
// dropEmpty, a step that comes out empty is left out (and reported as
// absorbed) instead of kept as an empty commit.
func (r *Repo) replay(ctx context.Context, onto string, steps []step, dropEmpty bool) (replayResult, error) {
	var res replayResult
	tip, err := r.inWorktree(ctx, onto, func(w *worktree) error {
		for _, s := range steps {
			if s.drop {
				continue
			}
			args := []string{"cherry-pick", "--allow-empty"}
			if !dropEmpty {
				args = append(args, "--keep-redundant-commits")
			}
			if _, err := w.git(ctx, nil, append(args, s.sha)...); err != nil {
				files, _ := w.git(ctx, nil, "diff", "--name-only", "--diff-filter=U")
				if strings.TrimSpace(files) == "" {
					// Nothing conflicts: the pick stopped because it came out
					// empty — upstream already does what this patch did.
					if _, serr := w.git(ctx, nil, "cherry-pick", "--skip"); serr == nil {
						res.Absorbed = append(res.Absorbed, s.sha)
						continue
					}
				}
				w.git(ctx, nil, "cherry-pick", "--abort")
				subject, _ := w.git(ctx, nil, "log", "-1", "--format=%s", s.sha)
				res.Conflict = &Conflict{SHA: s.sha, Subject: subject, Files: nonEmpty(strings.Split(files, "\n"))}
				return nil
			}
			if len(s.strip) > 0 {
				msg, err := w.git(ctx, nil, "log", "-1", "--format=%B", "HEAD")
				if err != nil {
					return err
				}
				var kept []string
				for _, line := range strings.Split(msg, "\n") {
					drop := false
					for _, k := range s.strip {
						if strings.HasPrefix(line, k+":") {
							drop = true
						}
					}
					if !drop {
						kept = append(kept, line)
					}
				}
				clean := strings.TrimRight(strings.Join(kept, "\n"), "\n") + "\n"
				if _, err := w.git(ctx, strings.NewReader(clean), "commit", "--quiet", "--amend", "--allow-empty", "-F", "-"); err != nil {
					return err
				}
			}
			if len(s.trailers) > 0 {
				msg, err := w.git(ctx, nil, "log", "-1", "--format=%B", "HEAD")
				if err != nil {
					return err
				}
				args := []string{"interpret-trailers", "--if-exists", "replace", "--if-missing", "add"}
				for k, v := range s.trailers {
					args = append(args, "--trailer", k+": "+v)
				}
				msg, err = w.git(ctx, strings.NewReader(msg+"\n"), args...)
				if err != nil {
					return err
				}
				if _, err := w.git(ctx, strings.NewReader(msg+"\n"), "commit", "--quiet", "--amend", "--allow-empty", "-F", "-"); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	if res.Conflict == nil {
		res.Tip = tip
	}
	return res, nil
}

// worktree is a scratch checkout of a downstream repository.
type worktree struct{ dir string }

func (w *worktree) git(ctx context.Context, stdin *strings.Reader, args ...string) (string, error) {
	return git(ctx, w.dir, stdin, args...)
}

func (w *worktree) gitEnv(ctx context.Context, env []string, stdin *strings.Reader, args ...string) (string, error) {
	return gitWith(ctx, w.dir, env, stdin, args...)
}

// inWorktree runs fn in a scratch worktree checked out (detached) at start
// and returns the commit HEAD ended on. The worktree is removed afterwards
// whatever fn did.
func (r *Repo) inWorktree(ctx context.Context, start string, fn func(*worktree) error) (string, error) {
	dir, err := os.MkdirTemp(filepath.Dir(r.path), ".work-")
	if err != nil {
		return "", err
	}
	os.Remove(dir) // worktree add wants to create it
	defer func() {
		r.git(context.WithoutCancel(ctx), nil, "worktree", "remove", "--force", dir)
		os.RemoveAll(dir)
		r.git(context.WithoutCancel(ctx), nil, "worktree", "prune")
	}()
	if _, err := r.git(ctx, nil, "worktree", "add", "--quiet", "--detach", dir, start); err != nil {
		return "", fmt.Errorf("checking out the stack: %w", err)
	}
	w := &worktree{dir: dir}
	if err := fn(w); err != nil {
		return "", err
	}
	return w.git(ctx, nil, "rev-parse", "HEAD")
}

// ---- git ----

func (r *Repo) git(ctx context.Context, stdin *strings.Reader, args ...string) (string, error) {
	return git(ctx, r.path, stdin, args...)
}

// identity is who fog commits as when it rewrites a stack. A patch keeps
// its author; only the committer is fog.
var identity = []string{"GIT_COMMITTER_NAME=Fog", "GIT_COMMITTER_EMAIL=fog@localhost"}

func git(ctx context.Context, dir string, stdin *strings.Reader, args ...string) (string, error) {
	return gitWith(ctx, dir, nil, stdin, args...)
}

func gitWith(ctx context.Context, dir string, env []string, stdin *strings.Reader, args ...string) (string, error) {
	out, err := run(ctx, dir, env, stdin, args...)
	return strings.TrimSpace(out), err
}

// gitRaw is git with its output as written: a diff's trailing whitespace is
// part of it.
func gitRaw(ctx context.Context, dir string, stdin *strings.Reader, args ...string) (string, error) {
	return run(ctx, dir, nil, stdin, args...)
}

func run(ctx context.Context, dir string, env []string, stdin *strings.Reader, args ...string) (string, error) {
	// No hooks, no user or system config: a patch is data, and nothing in
	// one, or in the host's git config, gets to run or change how git acts.
	// user.* is only the fallback author, for a bare diff nobody signed.
	full := append([]string{"-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false", "-c", "core.autocrlf=false",
		"-c", "user.name=Fog", "-c", "user.email=fog@localhost"}, args...)
	if dir != "" {
		full = append([]string{"-C", dir}, full...)
	}
	cmd := execx.Command(ctx, "git", full...)
	cmd.Env = append(append(append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"), identity...), env...)
	if stdin != nil {
		cmd.Stdin = stdin
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = stdout.String()
		}
		return stdout.String(), fmt.Errorf("git %s: %s", args[0], strings.TrimSpace(lastLines(msg, 6)))
	}
	return stdout.String(), nil
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

func nonEmpty(in []string) []string {
	out := []string{}
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

var shaRE = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

func validSHA(s string) error {
	if !shaRE.MatchString(s) {
		return fmt.Errorf("%q is not a commit id", s)
	}
	return nil
}

var authorRE = regexp.MustCompile(`^([^<>\r\n]+?)\s*<([^<>\s]+@[^<>\s]+)>$`)

func parseAuthor(s string) (string, string, bool) {
	m := authorRE.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

// Resolve is a ref of any repository as a commit, "" when it doesn't exist.
func Resolve(ctx context.Context, repo, ref string) string {
	out, err := git(ctx, repo, nil, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		return ""
	}
	return out
}

// Rebase moves an empty stack onto another upstream commit — an app whose
// patches were all dropped, deployed since at a newer upstream, starts its
// next patch from there. A stack with patches is moved by Restack instead.
// Caller holds the app's lock.
func (r *Repo) Rebase(ctx context.Context, base string) error {
	if err := validSHA(base); err != nil {
		return err
	}
	if r.Patched(ctx) {
		return errors.New("the stack has patches; restack it instead")
	}
	if _, err := r.git(ctx, nil, "cat-file", "-e", base+"^{commit}"); err != nil {
		return fmt.Errorf("commit %.12s is not in the downstream repository", base)
	}
	for _, ref := range []string{refBase, refLocal} {
		if _, err := r.git(ctx, nil, "update-ref", ref, base); err != nil {
			return err
		}
	}
	return nil
}

// ---- restacking ----

// RestackResult is what replaying the stack onto a new upstream commit did,
// or — on a dry run, or when a patch conflicts — would do.
type RestackResult struct {
	From string `json:"from"`
	Onto string `json:"onto"`
	// Tip is the new stack's tip; empty when a patch conflicts.
	Tip string `json:"tip,omitempty"`
	// Kept are the patches that apply on the new commit as they are.
	Kept []Patch `json:"kept"`
	// Upstreamed are the patches the new commit already has: the same change
	// (by patch id), or one that comes out empty. They leave the stack.
	Upstreamed []Patch `json:"upstreamed"`
	// Conflict is the first patch that doesn't apply; nothing changed.
	Conflict *Conflict `json:"conflict,omitempty"`
	At       string    `json:"at"`
}

// Restack replays the stack onto onto, an upstream commit the repository
// has (FetchFrom brings them). Patches upstream already has leave the stack;
// the first that conflicts stops the restack and is reported, with nothing
// changed, and recorded so the Maintenance page can say what is in the way
// (LastConflict). With apply false it only says what would happen. Caller
// holds the app's lock.
func (r *Repo) Restack(ctx context.Context, onto string, apply bool) (RestackResult, error) {
	return r.RestackWithout(ctx, onto, nil, apply)
}

// RestackWithout is Restack leaving out the patches named in drop — the
// port of a patch that conflicted: everything else moves onto the new
// commit, and the patch's replacement goes on top (Append). Caller holds
// the app's lock.
func (r *Repo) RestackWithout(ctx context.Context, onto string, drop []string, apply bool) (RestackResult, error) {
	res := RestackResult{From: r.Base(ctx), Onto: onto, Kept: []Patch{}, Upstreamed: []Patch{}, At: time.Now().UTC().Format(time.RFC3339)}
	if err := validSHA(onto); err != nil {
		return res, err
	}
	if _, err := r.git(ctx, nil, "cat-file", "-e", onto+"^{commit}"); err != nil {
		return res, fmt.Errorf("commit %.12s is not in the downstream repository", onto)
	}
	local := r.Local(ctx)
	patches, err := r.Patches(ctx)
	if err != nil {
		return res, err
	}
	// git cherry marks with "-" each patch whose change onto already has.
	same := map[string]bool{}
	if out, err := r.git(ctx, nil, "cherry", onto, local, res.From); err == nil {
		for _, line := range strings.Split(out, "\n") {
			if sha, ok := strings.CutPrefix(line, "- "); ok {
				same[strings.TrimSpace(sha)] = true
			}
		}
	}
	steps := []step{}
	bySHA := map[string]Patch{}
	dropped := map[string]bool{}
	for _, d := range drop {
		for _, p := range patches {
			if strings.HasPrefix(p.SHA, d) {
				dropped[p.SHA] = true
			}
		}
	}
	for _, p := range patches {
		bySHA[p.SHA] = p
		if dropped[p.SHA] {
			continue
		}
		if same[p.SHA] {
			res.Upstreamed = append(res.Upstreamed, p)
			continue
		}
		steps = append(steps, step{sha: p.SHA})
	}
	rep, err := r.replay(ctx, onto, steps, true)
	if err != nil {
		return res, err
	}
	if rep.Conflict != nil {
		res.Conflict = rep.Conflict
		if apply {
			r.recordConflict(res)
		}
		return res, nil
	}
	absorbed := map[string]bool{}
	for _, sha := range rep.Absorbed {
		absorbed[sha] = true
		res.Upstreamed = append(res.Upstreamed, bySHA[sha])
	}
	for _, s := range steps {
		if !absorbed[s.sha] {
			res.Kept = append(res.Kept, bySHA[s.sha])
		}
	}
	res.Tip = rep.Tip
	if !apply {
		return res, nil
	}
	// Local first, compare-and-swapped against the tip read above: a stack
	// that moved under the restack is not overwritten.
	if _, err := r.git(ctx, nil, "update-ref", refLocal, rep.Tip, local); err != nil {
		return res, fmt.Errorf("the stack changed during the restack: %w", err)
	}
	if _, err := r.git(ctx, nil, "update-ref", refBase, onto); err != nil {
		return res, err
	}
	os.Remove(r.conflictPath())
	return res, nil
}

func (r *Repo) conflictPath() string { return filepath.Join(r.path, "fog-restack-conflict.json") }

func (r *Repo) recordConflict(res RestackResult) {
	if b, err := json.Marshal(res); err == nil {
		os.WriteFile(r.conflictPath(), b, 0o600)
	}
}

// LastConflict is the restack that last stopped on a conflict, nil once a
// restack has gone through since (or none ever stopped).
func (r *Repo) LastConflict() *RestackResult {
	b, err := os.ReadFile(r.conflictPath())
	if err != nil {
		return nil
	}
	var res RestackResult
	if json.Unmarshal(b, &res) != nil {
		return nil
	}
	return &res
}

// Append puts one commit of another repository (a case's proposal) on top
// of the stack, cherry-picked onto its tip, and returns the patch it
// became. Caller holds the app's lock.
func (r *Repo) Append(ctx context.Context, src, ref string) (*Patch, error) {
	before := r.Local(ctx)
	if before == "" {
		return nil, errors.New("the downstream repository has no stack")
	}
	if _, err := r.git(ctx, nil, "fetch", "--quiet", "--no-tags", "--", src, "+"+ref+":refs/fog/incoming"); err != nil {
		return nil, fmt.Errorf("fetching the proposal: %w", err)
	}
	incoming := r.Ref(ctx, "refs/fog/incoming")
	res, err := r.replay(ctx, before, []step{{sha: incoming}}, false)
	if err != nil {
		return nil, err
	}
	if res.Conflict != nil {
		return nil, fmt.Errorf("the patch doesn't apply to the stack as it is now (conflicts in %s)", strings.Join(res.Conflict.Files, ", "))
	}
	if _, err := r.git(ctx, nil, "update-ref", refLocal, res.Tip, before); err != nil {
		return nil, err
	}
	added, err := patchesIn(ctx, r.path, before, res.Tip)
	if err != nil || len(added) == 0 {
		return nil, fmt.Errorf("the patch came out empty")
	}
	return &added[len(added)-1], nil
}

// ---- mods and detaching ----

// Mod is a named group of patches that changes how an app works, rather
// than fixing it. It carries what it is for and the tests that prove it, so
// when upstream moves under it the change can be made again from its
// intent instead of replayed line by line (docs/maintenance.md). Its patches
// carry "Fog-Mod: <name>".
type Mod struct {
	Name   string `json:"name"`
	Intent string `json:"intent"`
	// Tests are paths in the app's code, the mod's own tests.
	Tests     []string `json:"tests,omitempty"`
	CreatedAt string   `json:"createdAt"`
	// Patches counts the stack's patches that belong to it (filled by Mods).
	Patches int `json:"patches"`
}

var modNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)

// ValidModName says whether a mod name is one: lowercase words and dashes.
func ValidModName(name string) error {
	if !modNameRE.MatchString(name) {
		return fmt.Errorf("%q is not a mod name: lowercase letters, digits and dashes", name)
	}
	return nil
}

func (r *Repo) modsPath() string { return filepath.Join(r.path, "fog-mods.json") }

func (r *Repo) readMods() map[string]Mod {
	mods := map[string]Mod{}
	if b, err := os.ReadFile(r.modsPath()); err == nil {
		json.Unmarshal(b, &mods)
	}
	return mods
}

// SaveMod records (or updates) a mod's intent and tests. Caller holds the
// app's lock.
func (r *Repo) SaveMod(m Mod) error {
	if err := ValidModName(m.Name); err != nil {
		return err
	}
	if strings.TrimSpace(m.Intent) == "" {
		return errors.New("a mod says what it is for")
	}
	mods := r.readMods()
	if old, ok := mods[m.Name]; ok && m.CreatedAt == "" {
		m.CreatedAt = old.CreatedAt
	}
	if m.CreatedAt == "" {
		m.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	m.Patches = 0
	mods[m.Name] = m
	b, _ := json.MarshalIndent(mods, "", "  ")
	return os.WriteFile(r.modsPath(), b, 0o600)
}

// Mods lists the mods that still have patches in the stack, with their
// counts. A mod whose patches have all gone (dropped, or taken upstream)
// is left out.
func (r *Repo) Mods(ctx context.Context) []Mod {
	mods := r.readMods()
	patches, err := r.Patches(ctx)
	if err != nil {
		return []Mod{}
	}
	for _, p := range patches {
		if m, ok := mods[p.Mod]; ok {
			m.Patches++
			mods[p.Mod] = m
		}
	}
	out := []Mod{}
	for _, m := range mods {
		if m.Patches > 0 {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// ModOf is a mod's record, if the repository has one.
func (r *Repo) ModOf(name string) (Mod, bool) {
	m, ok := r.readMods()[name]
	return m, ok
}

func (r *Repo) detachedPath() string { return filepath.Join(r.path, "fog-detached") }

// Detached says the operator took the app off upstream: its updates are
// suggestions to pull, not obligations, and nothing restacks it on its own.
func (r *Repo) Detached() bool {
	_, err := os.Stat(r.detachedPath())
	return err == nil
}

// SetDetached takes the app off upstream, or puts it back on.
func (r *Repo) SetDetached(on bool) error {
	if !on {
		err := os.Remove(r.detachedPath())
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return os.WriteFile(r.detachedPath(), []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o600)
}

// Files lists the paths a commit touches.
func (r *Repo) Files(ctx context.Context, sha string) []string {
	if validSHA(sha) != nil {
		return nil
	}
	out, err := r.git(ctx, nil, "diff-tree", "--no-commit-id", "--name-only", "-r", "--root", sha, "--")
	if err != nil {
		return nil
	}
	return nonEmpty(strings.Split(out, "\n"))
}

// FogTrailers are the trailers that mean something only on this box.
var FogTrailers = []string{TrailerStatus, TrailerCase, TrailerError, TrailerMod, TrailerPatch}

// patchIDRE is what a Patch id looks like, so nothing else lands in a trailer.
var patchIDRE = regexp.MustCompile(`^[A-Za-z0-9_-]{4,64}$`)

// SetPatchID records the patch on Patch a local patch came from or was
// published as. Caller holds the app's lock.
func (r *Repo) SetPatchID(ctx context.Context, sha, id string) error {
	if !patchIDRE.MatchString(id) {
		return fmt.Errorf("%q is not a Patch id", id)
	}
	return r.rewrite(ctx, sha, func(p *step) { p.trailers = map[string]string{TrailerPatch: id} })
}

// Diff is the change between two commits as a plain unified diff (no
// commit message), the form Patch takes a reference diff in.
func (r *Repo) Diff(ctx context.Context, from, to string) (string, error) {
	for _, sha := range []string{from, to} {
		if err := validSHA(sha); err != nil {
			return "", err
		}
	}
	return gitRaw(ctx, r.path, nil, "diff", "--no-color", "--no-ext-diff", "--full-index", from, to, "--")
}

// Isolate replays one patch alone onto onto (upstream's head), without
// fog's own trailers: the commit as upstream would take it. It changes no
// ref of the stack; the result sits at refs/fog/outgoing. A patch that
// leans on another local patch conflicts here, and says so.
func (r *Repo) Isolate(ctx context.Context, sha, onto string) (string, error) {
	if err := validSHA(sha); err != nil {
		return "", err
	}
	if !r.inStack(ctx, sha) {
		return "", fmt.Errorf("%.12s is not one of this app's patches", sha)
	}
	res, err := r.replay(ctx, onto, []step{{sha: sha, strip: FogTrailers}}, false)
	if err != nil {
		return "", err
	}
	if res.Conflict != nil {
		return "", fmt.Errorf("on its own the patch conflicts with upstream's head in %s; it leans on another local patch, or upstream has moved: send that one first, or restack", strings.Join(res.Conflict.Files, ", "))
	}
	if _, err := r.git(ctx, nil, "update-ref", "refs/fog/outgoing", res.Tip); err != nil {
		return "", err
	}
	return res.Tip, nil
}

// Push sends a commit of the repository to a remote branch, with extra git
// options (credentials) that never reach the repository's config.
func (r *Repo) Push(ctx context.Context, url, sha, branch string, gitOpts ...string) error {
	if err := validSHA(sha); err != nil {
		return err
	}
	args := append(append([]string{}, gitOpts...), "push", "--quiet", "--force", "--", url, sha+":refs/heads/"+branch)
	if _, err := r.git(ctx, nil, args...); err != nil {
		return fmt.Errorf("pushing to the fork failed: %w", err)
	}
	return nil
}

// LatestTag is the newest release tag (vX.Y.Z, by version order) of a
// repository and its commit; "" when it has none.
func LatestTag(ctx context.Context, repo string) (string, string) {
	out, err := git(ctx, repo, nil, "tag", "--list", "v*", "--sort=-v:refname")
	if err != nil {
		return "", ""
	}
	for _, t := range strings.Split(out, "\n") {
		t = strings.TrimSpace(t)
		if t == "" || strings.ContainsAny(t, "-+") {
			continue // releases only, not release candidates
		}
		if c := Resolve(ctx, repo, "refs/tags/"+t); c != "" {
			return t, c
		}
	}
	return "", ""
}

// Names lists the components that have a downstream repository.
func (rs *Repos) Names() []string {
	if rs == nil {
		return nil
	}
	entries, err := os.ReadDir(rs.Dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if name, ok := strings.CutSuffix(e.Name(), ".git"); ok && e.IsDir() {
			out = append(out, name)
		}
	}
	return out
}
