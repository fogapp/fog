package maintenance

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/build"
	"gitea.lan/matthew/fog/internal/downstream"
	"gitea.lan/matthew/fog/internal/store"
)

// AppDrift is how far one git app has moved from upstream, both ways:
// commits upstream has that it doesn't run yet, and patches it runs that
// upstream doesn't have.
type AppDrift struct {
	App    string `json:"app"`
	Repo   string `json:"repo"`
	Branch string `json:"branch"`
	Policy string `json:"policy"`
	// Deployed is the commit running now: an upstream commit, or the tip of
	// the stack for a patched app.
	Deployed string `json:"deployed,omitempty"`
	// Base is the upstream commit the app is on.
	Base string `json:"base,omitempty"`
	// Upstream is the branch head as the build checkout last fetched it.
	Upstream      string              `json:"upstream,omitempty"`
	Incoming      []downstream.Commit `json:"incoming"`
	IncomingCount int                 `json:"incomingCount"`
	Patches       []downstream.Patch  `json:"patches"`
	// Pending says the stack has changed since the last deploy: a deploy
	// puts it in.
	Pending bool `json:"pending,omitempty"`
	// Extensions is the app's declared extension seam, when it has one.
	Extensions *build.ExtensionsManifest `json:"extensions,omitempty"`
	// Mods are the stack's named changes, with their intent and tests.
	Mods []downstream.Mod `json:"mods"`
	// Detached says the operator took the app off upstream: incoming
	// commits are suggestions, and nothing restacks it on its own.
	Detached bool `json:"detached,omitempty"`
	// Build is fog's own last build, on fog's entry only.
	Build *BuildState `json:"build,omitempty"`
	// Conflict is the last restack that stopped on a patch that doesn't
	// apply, until one goes through.
	Conflict *downstream.RestackResult `json:"conflict,omitempty"`
	// Note is what kept the drift from being read in full, if anything.
	Note string `json:"note,omitempty"`
}

// incomingShown bounds the incoming list; IncomingCount is the full count.
const incomingShown = 50

// Drift reads one app's drift. It never fetches: what it says upstream has
// is what the last build or refresh brought.
func Drift(ctx context.Context, b *build.Builder, app store.App, spec *apps.AppSpec) AppDrift {
	d := AppDrift{App: app.Name, Repo: spec.Source.Repo, Branch: spec.Source.BranchOrDefault(),
		Policy: spec.UpdatePolicy, Deployed: app.DeployedCommit,
		Incoming: []downstream.Commit{}, Patches: []downstream.Patch{}, Mods: []downstream.Mod{}}
	checkout := b.CheckoutDir(app.Name)
	d.Upstream = downstream.Resolve(ctx, checkout, "refs/remotes/origin/"+d.Branch)
	d.Base = app.DeployedCommit
	if r := b.Downstream.Get(app.Name); r != nil {
		d.Conflict = r.LastConflict()
		d.Detached = r.Detached()
		d.Mods = r.Mods(ctx)
		if r.Patched(ctx) {
			d.Base = r.Base(ctx)
			d.Pending = r.Local(ctx) != app.DeployedCommit
			patches, err := r.Patches(ctx)
			if err != nil {
				d.Note = err.Error()
			} else {
				d.Patches = patches
			}
			if x := b.ReadRepoManifest(app.Name).Extensions; x.Declared() {
				d.Extensions = &x
				for i := range d.Patches {
					d.Patches[i].Extension = onlyUnder(r.Files(ctx, d.Patches[i].SHA), x.DirPrefix())
				}
			}
		}
	}
	if d.Upstream == "" {
		if d.Note == "" {
			d.Note = "not built yet, so there is no upstream history to compare"
		}
		return d
	}
	if d.Base != "" {
		in, err := downstream.Log(ctx, checkout, d.Base, d.Upstream, incomingShown)
		if err == nil {
			d.Incoming = in
			d.IncomingCount = downstream.Count(ctx, checkout, d.Base, d.Upstream)
		}
	}
	return d
}

// ErrNotGit is the refusal for patching an app fog doesn't build from source.
var ErrNotGit = errors.New("only apps built from a git repository take patches; an image app changes through its settings")

// OpenStack is the app's downstream repository, made on first use with an
// empty stack on the commit the app runs now. An empty stack whose app has
// since deployed a newer upstream commit moves onto it first, so a new
// patch is made against what is running. Caller holds the app's lock.
func OpenStack(ctx context.Context, b *build.Builder, app store.App, spec *apps.AppSpec) (*downstream.Repo, error) {
	if spec.Source.Type != "git" {
		return nil, ErrNotGit
	}
	if app.DeployedCommit == "" {
		return nil, fmt.Errorf("%s has not been deployed yet; patches go on top of what it runs", app.Name)
	}
	if r := b.Downstream.Get(app.Name); r != nil {
		if !r.Patched(ctx) && r.Base(ctx) != app.DeployedCommit {
			if err := r.FetchFrom(ctx, b.CheckoutDir(app.Name)); err != nil {
				return nil, err
			}
			if err := r.Rebase(ctx, app.DeployedCommit); err != nil {
				return nil, err
			}
		}
		return r, nil
	}
	return b.Downstream.Create(ctx, app.Name, b.CheckoutDir(app.Name), app.DeployedCommit)
}

// onlyUnder reports whether every path is inside dir (a "dir/" prefix).
func onlyUnder(files []string, dir string) bool {
	if len(files) == 0 || dir == "" {
		return false
	}
	for _, f := range files {
		if !strings.HasPrefix(f, dir) {
			return false
		}
	}
	return true
}
