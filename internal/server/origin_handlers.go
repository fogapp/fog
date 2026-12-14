package server

// What an app was made from, what has been changed here since, and what
// its source has changed since. Paperclip was installed from the catalog
// with a start command; a save on Config dropped the command, and nothing
// on the server could say the app had ever had one, or that the catalog
// still asked for it. The catalog entry or manifest an app is created from
// is kept (store.AppOrigin), and this compares it with the app's spec and
// with the source as it stands now.

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/build"
	"gitea.lan/matthew/fog/internal/catalog"
	"gitea.lan/matthew/fog/internal/store"
)

// recordOrigin keeps what a new app was made from. A failure is logged and
// the app stands: the record is for reading later, never for running.
func (s *Server) recordOrigin(name string, o store.AppOrigin, manifest apps.AppSpec) {
	app, err := s.store.AppByName(name)
	if err != nil {
		return
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		return
	}
	o.AppID, o.Manifest = app.ID, string(raw)
	if err := s.store.SetAppOrigin(o); err != nil {
		s.log.Warn("app origin not recorded", "app", name, "err", err)
	}
}

// catalogEntry is a catalog's entry as the store offers it today.
func (s *Server) catalogEntry(catalogName, id string) (catalog.Entry, bool) {
	for _, e := range s.catalogEntries() {
		if e.ID == id && e.Catalog == catalogName {
			return e, true
		}
	}
	return catalog.Entry{}, false
}

// entryFor is the catalog entry an app answers to: the one it was installed
// from, or for an app with no recorded origin, the entry of its own name
// that runs the same image or builds from a repository as it does. The
// second is a guess, and said to be one.
func (s *Server) entryFor(app *store.App, current *apps.AppSpec, origin *store.AppOrigin) (e catalog.Entry, guessed, ok bool) {
	if origin != nil {
		if origin.Kind != "catalog" {
			return catalog.Entry{}, false, false
		}
		e, ok = s.catalogEntry(origin.Catalog, origin.Entry)
		return e, false, ok
	}
	for _, e := range s.catalogEntries() {
		if e.ID != app.Name || e.Spec.Source.Type != current.Source.Type {
			continue
		}
		if e.Spec.Source.Type == "image" && imageRepo(e.Spec.Source.Image) != imageRepo(current.Source.Image) {
			continue
		}
		return e, true, true
	}
	return catalog.Entry{}, false, false
}

// imageRepo is an image reference without its tag or digest.
func imageRepo(ref string) string {
	ref, _, _ = strings.Cut(ref, "@")
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		ref = ref[:i]
	}
	return ref
}

// asInstalled is a catalog entry's spec the way an install makes it: a
// secret the entry only offers (an option nobody has to fill in) is
// declared only when it was given a value, since a declared secret with no
// value fails every deploy. One the app doesn't declare is left out, so it
// reads as neither removed here nor missing.
func asInstalled(spec apps.AppSpec, options []catalog.Option, current *apps.AppSpec) apps.AppSpec {
	optional := map[string]bool{}
	for _, o := range options {
		if key, ok := strings.CutPrefix(o.Target, "secret:"); ok && !o.Required {
			optional[key] = true
		}
	}
	spec.Secrets = slices.DeleteFunc(slices.Clone(spec.Secrets), func(k string) bool {
		return optional[k] && !slices.Contains(current.Secrets, k)
	})
	return spec
}

// upstream is an app's source as it stands now: the catalog's entry for an
// app from the store, <name>.fog.yaml in the last checkout for one built
// from a repository that keeps one.
type upstream struct {
	spec    apps.AppSpec
	from    string // "catalog" | "repository"
	label   string
	guessed bool
	options []catalog.Option
}

func (s *Server) upstreamOf(app *store.App, current *apps.AppSpec, origin *store.AppOrigin) (*upstream, bool) {
	if current.Source.Type == "git" && s.engine != nil && s.engine.Builder != nil {
		raw, err := build.ReadCheckoutFile(s.engine.Builder.CheckoutDir(app.Name), manifestFile(app.Name))
		if err == nil {
			if m, err := yamlManifest(string(raw)); err == nil && (m.Name == "" || m.Name == app.Name) {
				return &upstream{spec: m.Spec, from: "repository", label: manifestFile(app.Name)}, true
			}
		}
	}
	e, guessed, ok := s.entryFor(app, current, origin)
	if !ok {
		return nil, false
	}
	return &upstream{
		spec: asInstalled(e.Spec, e.Options, current), from: "catalog",
		label: e.Catalog + " · " + e.ID, guessed: guessed, options: e.Options,
	}, true
}

// appOriginView is what Config's Manifest section opens with.
type appOriginView struct {
	// Kind: "catalog", "manifest", or "" for an app made by hand or before
	// origins were kept.
	Kind        string `json:"kind" ts:"\"catalog\" | \"manifest\" | \"\""`
	Catalog     string `json:"catalog,omitempty"`
	Entry       string `json:"entry,omitempty"`
	InstalledAt string `json:"installedAt,omitempty"`
	// Edits is how the app's spec differs from what it was made from: what
	// was added, changed and removed here. Absent with no recorded origin.
	Edits []apps.SpecChange `json:"edits,omitempty"`
	// Upstream is the source as it stands now, when there is one to read.
	Upstream *originUpstream `json:"upstream,omitempty"`
}

type originUpstream struct {
	From  string `json:"from" ts:"\"catalog\" | \"repository\""`
	Label string `json:"label"`
	// Guessed: no origin was recorded, and the catalog entry was matched
	// by the app's name and what it runs.
	Guessed bool `json:"guessed,omitempty"`
	// Since is what the source has changed since the app was made from it.
	// Absent with no recorded origin.
	Since []apps.SpecChange `json:"since,omitempty"`
	// Behind is what bringing the app up to date would add or change.
	Behind []apps.ManifestChange `json:"behind"`
}

func (s *Server) handleAppOrigin(w http.ResponseWriter, r *http.Request) {
	app, ok := s.appFromPath(w, r)
	if !ok {
		return
	}
	current, err := apps.LatestSpec(s.store, app.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	origin, err := s.store.AppOrigin(app.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		writeError(w, err)
		return
	}
	res := appOriginView{}
	up, hasUp := s.upstreamOf(app, current, origin)
	var original *apps.AppSpec
	if origin != nil {
		res.Kind, res.Catalog, res.Entry, res.InstalledAt = origin.Kind, origin.Catalog, origin.Entry, origin.CreatedAt
		if spec, err := apps.ParseSpec(origin.Manifest); err == nil {
			if hasUp && up.from == "catalog" {
				*spec = asInstalled(*spec, up.options, current)
			}
			original = spec
			if res.Edits, err = apps.ChangesSince(*original, *current); err != nil {
				res.Edits = nil
			}
		}
	}
	if hasUp {
		u := &originUpstream{From: up.from, Label: up.label, Guessed: up.guessed, Behind: []apps.ManifestChange{}}
		if original != nil {
			u.Since, _ = apps.ChangesSince(*original, up.spec)
		}
		if _, changes, err := apps.MergeManifest(*current, up.spec); err == nil {
			for _, c := range changes {
				if c.What != "kept" {
					u.Behind = append(u.Behind, c)
				}
			}
		}
		res.Upstream = u
	}
	writeJSON(w, http.StatusOK, res)
}

// AskedEnv names the environment the app's catalog entry asks for at
// install, for the issue scanner (issues.Scanner.Asked).
func (s *Server) AskedEnv(app *store.App, current *apps.AppSpec) []string {
	origin, err := s.store.AppOrigin(app.ID)
	if err != nil {
		origin = nil
	}
	e, _, ok := s.entryFor(app, current, origin)
	if !ok {
		return nil
	}
	var out []string
	for _, o := range e.Options {
		if key, ok := strings.CutPrefix(o.Target, "env:"); ok {
			out = append(out, key)
		}
	}
	return out
}

// CatalogManifest is the catalog entry an app was installed from, as the
// catalog has it today, for the issue scanner (issues.Scanner.CatalogManifest).
// Only a recorded origin answers: a guess by name is shown on Config, and
// is not grounds for an issue.
func (s *Server) CatalogManifest(app store.App, current *apps.AppSpec) (*apps.AppSpec, string, bool) {
	origin, err := s.store.AppOrigin(app.ID)
	if err != nil || origin.Kind != "catalog" {
		return nil, "", false
	}
	up, ok := s.upstreamOf(&app, current, origin)
	if !ok || up.from != "catalog" {
		return nil, "", false
	}
	return &up.spec, up.label, true
}
