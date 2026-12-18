package catalog

import (
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strings"
)

// Pack is one answer to "how will you use fog": a thing a
// person wants to do, and the apps that do it. Setup offers them, and a
// choice of several installs each app once, whichever packs name it.
//
// A pack says only which apps. What an app can't do without comes from the
// app's own entry (its default companions), and how the apps connect from
// what each declares it wants (docs/integrations-contract.md), so neither is
// written twice.
type Pack struct {
	ID    string `json:"id"`
	Title string `json:"title"` // an answer to the question: "Watch videos"
	Blurb string `json:"blurb"`
	// Apps are entry ids, from any catalog the fog reads. In a catalog's
	// file they are the apps the pack is about; once merged, each default
	// companion they bring stands before the app that needs it, so the list
	// is also the order to install in.
	Apps []string `json:"apps"`
	// Extra marks one that is not a use of its own but adds to the others
	// (AI, developer tools): offered apart from them, on a step of their own.
	Extra bool `json:"extra,omitempty"`
	// KeyApps are the apps that can ask an outside provider's models through
	// this pack's app, once it is given the provider's key and allows them.
	// Setup shows which of them were chosen beside the key, and has them
	// allowed.
	KeyApps []string `json:"keyApps,omitempty"`
	// Catalog and Blocker are fog's to fill in, as on an Entry: where the
	// pack came from, and why this machine can't run one of its apps.
	Catalog string `json:"catalog,omitempty"`
	Blocker string `json:"blocker,omitempty"`
}

// packsFile is a catalog's packs. It is a file of its own, and not a key in
// catalog.yaml, because a fog that doesn't know a key there refuses the
// whole catalog, while one that doesn't know this file ignores it.
const packsFile = "packs.yaml"

var packID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// packsIn is what packs.yaml says: the packs, and what setup and the store
// need to know of single apps that an older fog would refuse in their own
// entries.
type packsIn struct {
	Packs []Pack `json:"packs"`
	// FirstSteps is what is left for a person to do once each app is running.
	FirstSteps map[string]string `json:"firstSteps"`
	// NeedsDomain are the apps nobody can sign in to on a fog without a
	// domain: those with no sign-in but fog's, and those whose passkeys need
	// an https address.
	NeedsDomain []string `json:"needsDomain"`
}

// loadPacks reads a catalog's packs.yaml, if it has one. A pack that
// can't be used is left out and reported, and the rest still load.
func loadPacks(fsys fs.FS, catalog string) (packsIn, []Problem) {
	raw, err := readLimited(fsys, packsFile, maxManifestBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return packsIn{}, nil
	}
	var file packsIn
	if err == nil {
		err = decodeStrict(raw, &file)
	}
	if err != nil {
		return packsIn{}, []Problem{{Error: packsFile + ": " + err.Error()}}
	}
	var packs []Pack
	var problems []Problem
	seen := map[string]bool{}
	for _, p := range file.Packs {
		if err := validatePack(p, seen[p.ID]); err != nil {
			problems = append(problems, Problem{Error: fmt.Sprintf("%s: pack %q: %v", packsFile, p.ID, err)})
			continue
		}
		seen[p.ID] = true
		p.Catalog = catalog
		packs = append(packs, p)
	}
	file.Packs = packs
	return file, problems
}

func validatePack(p Pack, taken bool) error {
	switch {
	case !packID.MatchString(p.ID):
		return errors.New("id must be lowercase letters, digits and dashes")
	case taken:
		return errors.New("another pack has this id")
	case strings.TrimSpace(p.Title) == "":
		return errors.New("title is required")
	case strings.TrimSpace(p.Blurb) == "":
		return errors.New("blurb is required")
	case len(p.Apps) == 0:
		return errors.New("name at least one app")
	case p.Catalog != "" || p.Blocker != "":
		return errors.New("catalog and blocker are fog's to say, not the catalog's")
	}
	return nil
}

// MergePacks is every catalog's packs, in priority order, resolved against
// the merged store: an app may come from any catalog. A pack is offered
// whole or not at all, so one that names an app fog can't install without
// asking something is left out and reported to its catalog.
func MergePacks(cats []*Catalog, entries []Entry) []Pack {
	byID := map[string]Entry{}
	for _, e := range entries {
		byID[e.ID] = e
	}
	var out []Pack
	owner := map[string]string{}
	for _, c := range cats {
		for _, p := range c.Packs {
			why := ""
			if first, ok := owner[p.ID]; ok {
				why = "the " + first + " catalog already has a pack with this id, and it comes first"
			}
			for _, id := range p.Apps {
				if why == "" {
					why = oneClickProblem(byID, id)
				}
			}
			if why != "" {
				c.Problems = append(c.Problems, Problem{Error: fmt.Sprintf("%s: pack %q: %s", packsFile, p.ID, why)})
				continue
			}
			owner[p.ID] = c.Name
			p.Apps = withCompanions(byID, p.Apps)
			out = append(out, p)
		}
	}
	return out
}

// withCompanions is ids with every default companion and every companion
// the app requires, and theirs, each once and ahead of the app that needs it.
func withCompanions(byID map[string]Entry, ids []string) []string {
	var out []string
	seen := map[string]bool{}
	var add func(id string)
	add = func(id string) {
		if seen[id] {
			return
		}
		seen[id] = true
		for _, c := range byID[id].Companions {
			if c.Default || slices.Contains(byID[id].Spec.Requires, c.ID) {
				add(c.ID)
			}
		}
		out = append(out, id)
	}
	for _, id := range ids {
		add(id)
	}
	return out
}

// PacksFor is the packs a fog can offer, given the entries its store does:
// one with an app the store leaves out (a first-party app with no source)
// is left out too, and one with an app this machine can't run says why.
func PacksFor(packs []Pack, offered []Entry) []Pack {
	byID := map[string]Entry{}
	for _, e := range offered {
		byID[e.ID] = e
	}
	out := []Pack{}
	for _, p := range packs {
		missing := false
		for _, id := range p.Apps {
			e, ok := byID[id]
			missing = missing || !ok
			if p.Blocker == "" {
				p.Blocker = e.Blocker
			}
		}
		if !missing {
			out = append(out, p)
		}
	}
	return out
}

// PackApps is what choosing the named packs installs: every app any of them
// has, each once, in the order to install them. An id no pack has is an
// error, not a smaller install than was asked for.
func PackApps(packs []Pack, chosen []string) ([]string, error) {
	var out []string
	for _, id := range chosen {
		i := slices.IndexFunc(packs, func(p Pack) bool { return p.ID == id })
		if i < 0 {
			return nil, fmt.Errorf("no pack is called %q", id)
		}
		if packs[i].Blocker != "" {
			return nil, errors.New(packs[i].Blocker)
		}
		for _, app := range packs[i].Apps {
			if !slices.Contains(out, app) {
				out = append(out, app)
			}
		}
	}
	return out, nil
}
