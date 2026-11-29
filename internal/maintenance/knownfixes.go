package maintenance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gitea.lan/matthew/fog/internal/downstream"
	"gitea.lan/matthew/fog/internal/store"
)

// KnownFix is a local patch that fixes an error, as one household tells
// another: paired Fogs that run the same app tend to meet the same failure,
// and the first to fix it can save the next one the investigation.
type KnownFix struct {
	// Peer is the household it came from ("" for one of this box's own).
	Peer        string `json:"peer,omitempty"`
	App         string `json:"app"`
	Fingerprint string `json:"fingerprint"`
	Subject     string `json:"subject"`
	Status      string `json:"status"`
	Detail      string `json:"detail,omitempty"`
	// Patch is the commit as git format-patch writes it.
	Patch string `json:"patch"`
}

// maxFixPatch bounds one shared patch: a fix is small, and anything this
// large isn't one.
const maxFixPatch = 256 << 10

// LocalFixes are this box's patches that fix any of the fingerprints, for
// a paired household that asks (fixes.share).
func LocalFixes(ctx context.Context, repos *downstream.Repos, fingerprints []string) []KnownFix {
	want := map[string]bool{}
	for _, f := range fingerprints {
		f = strings.TrimPrefix(strings.TrimSpace(f), "flare:")
		if f != "" && len(want) < 50 {
			want[f] = true
		}
	}
	out := []KnownFix{}
	for _, name := range repos.Names() {
		r := repos.Get(name)
		if r == nil {
			continue
		}
		patches, err := r.Patches(ctx)
		if err != nil {
			continue
		}
		for _, p := range patches {
			fp := strings.TrimPrefix(p.Error, "flare:")
			if !want[fp] || p.Status == downstream.StatusLocalOnly {
				continue
			}
			mail, err := r.FormatPatch(ctx, p.SHA)
			if err != nil || len(mail) > maxFixPatch {
				continue
			}
			app := name
			if name == fogComponent {
				app = FogApp
			}
			out = append(out, KnownFix{App: app, Fingerprint: fp, Subject: p.Subject, Status: p.Status, Detail: p.Detail, Patch: mail})
		}
	}
	return out
}

// knownFixTools let the mechanic ask the paired households for a fix
// before writing its own, and lay one in the workspace. A fix from a peer is
// another household's code: it arrives fenced as untrusted, and like any
// change reaches nothing until the operator approves the plan.
func (m *Mechanic) knownFixTools(c *store.Case, ws func(context.Context) (*Workspace, error)) []tool {
	var found []KnownFix
	lookup := func(ctx context.Context) ([]KnownFix, error) {
		if found != nil {
			return found, nil
		}
		fp, err := m.caseFingerprint(c)
		if err != nil {
			return nil, err
		}
		found = m.AskPeers(ctx, []string{fp})
		if found == nil {
			found = []KnownFix{}
		}
		return found, nil
	}
	return []tool{
		{name: "known_fixes", untrusted: true,
			description: "Ask the paired households whether they have already patched this case's error (matched by its flare fingerprint). Call it first on a case from an error: a fix they already run is evidence worth reading before writing one.",
			properties:  map[string]any{},
			run: func(ctx context.Context, _ json.RawMessage) (string, error) {
				fixes, err := lookup(ctx)
				if err != nil {
					return "", err
				}
				if len(fixes) == 0 {
					return "no paired household has a fix for this error", nil
				}
				var b strings.Builder
				for i, f := range fixes {
					fmt.Fprintf(&b, "[%d] from %s, %s: %q (upstream status: %s %s)\n%s\n", i, f.Peer, f.App, f.Subject, f.Status, f.Detail, f.Patch)
				}
				return b.String(), nil
			}},
		{name: "apply_known_fix",
			description: "Lay one of the known fixes (by its index from known_fixes) into the workspace, as a starting point to read, test and adjust.",
			properties:  map[string]any{"index": num("which fix")}, required: []string{"index"},
			run: func(ctx context.Context, in json.RawMessage) (string, error) {
				var p struct{ Index int }
				if err := json.Unmarshal(in, &p); err != nil {
					return "", err
				}
				fixes, err := lookup(ctx)
				if err != nil {
					return "", err
				}
				if p.Index < 0 || p.Index >= len(fixes) {
					return "", errors.New("no fix with that index; call known_fixes")
				}
				w, err := ws(ctx)
				if err != nil {
					return "", err
				}
				if _, err := wsGitIn(ctx, w.Dir, fixes[p.Index].Patch, "apply", "--3way", "-"); err != nil {
					return "", fmt.Errorf("the fix doesn't apply to this app's code as it is: %w", err)
				}
				return "applied to the workspace; check it with ws_diff and test it before proposing", nil
			}},
	}
}

// caseFingerprint is the flare fingerprint of the error a case came from.
func (m *Mechanic) caseFingerprint(c *store.Case) (string, error) {
	id, ok := strings.CutPrefix(c.Source, "error:")
	if !ok {
		return "", errors.New("this case didn't come from an error, so there is no fingerprint to look up")
	}
	var gid int64
	fmt.Sscan(id, &gid)
	g, err := m.Store.ErrorGroupByID(gid)
	if err != nil {
		return "", err
	}
	return g.Fingerprint, nil
}
