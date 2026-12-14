package server

// Manuals (docs/docs-contract.md): fog's own docs, built into fogd, and each
// app's manual: the pages it writes, read from the checkout its deployed
// commit left, and the reference fog writes for it (internal/reference),
// from the records fog acts on. One set of pages, read through every door:
// the Docs pages (/api/docs), plain markdown for whoever wants the text
// (/docs/….md), and /docs/llms.txt, the page to hand an agent.
//
// What a person may read is what they may open: an operator reads every
// app's pages, a member those of the apps fog lets them into, less what fog
// writes for the operator alone. An admin token reads as the operator does.

import (
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	fogdocs "gitea.lan/matthew/fog/docs"
	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/auth"
	"gitea.lan/matthew/fog/internal/build"
	"gitea.lan/matthew/fog/internal/config"
	"gitea.lan/matthew/fog/internal/manual"
	"gitea.lan/matthew/fog/internal/reference"
	"gitea.lan/matthew/fog/internal/store"
	"gitea.lan/matthew/fog/internal/ui"
)

// fogSource names fog's own docs among the manuals. No app can be called
// fog (apps.reservedNames), so it never names an app's.
const fogSource = "fog"

// derivedTTL is how long the pages fog writes about an app stand before
// they're written again: they say what is connected and when the last
// backup ran, which change without a deploy.
const derivedTTL = 30 * time.Second

// maxAPIDocument is the largest API document fog renders.
const maxAPIDocument = 4 << 20

// manualView is a manual as one kind of reader sees it, and its search.
type manualView struct {
	m  manual.Manual
	ix *manual.Index
}

type cachedManual struct {
	commit string
	title  string
	// authored is what the app wrote, nil when it declares no manual.
	authored *manual.Manual
	// errors are its codes (errors.yaml), and what is wrong with them;
	// read with the manual, once a commit.
	errors        []manual.ErrorCode
	errorProblems []string
	// grade is the manual's, as fog docs-check gives it; nil when the app
	// wrote none.
	grade *manual.Grade
	at    time.Time
	// all is every page, for the operator; members leaves out what fog
	// writes for the operator alone.
	all, members manualView
}

func (c *cachedManual) view(operator bool) manualView {
	if operator {
		return c.all
	}
	return c.members
}

type manualCache struct {
	mu   sync.Mutex
	fog  *cachedManual
	apps map[string]*cachedManual
}

// fogManual is fog's own docs, read once: they are part of this fogd.
// Proposals are a record of how a design was reached, not how fog works.
func (s *Server) fogManual() *cachedManual {
	s.manuals.mu.Lock()
	defer s.manuals.mu.Unlock()
	if s.manuals.fog == nil {
		m := manual.Read(fogdocs.FS, false)
		kept := m.Pages[:0]
		for _, pg := range m.Pages {
			if !strings.HasSuffix(pg.Path, "-proposal") {
				kept = append(kept, pg)
			}
		}
		m.Pages = kept
		v := viewOf(fogSource, m)
		s.manuals.fog = &cachedManual{commit: config.Version, title: "Fog", authored: &m, all: v, members: v}
	}
	return s.manuals.fog
}

func viewOf(source string, m manual.Manual) manualView {
	ix := &manual.Index{}
	ix.Add(source, m)
	return manualView{m: m, ix: ix}
}

// appManual is the app's manual: what it wrote, read once per deployed
// commit, and what fog writes about it, written again when it is older
// than derivedTTL.
func (s *Server) appManual(app *store.App, url string, names map[int64]string) *cachedManual {
	s.manuals.mu.Lock()
	prev := s.manuals.apps[app.Name]
	s.manuals.mu.Unlock()
	if prev != nil && prev.commit == app.DeployedCommit && time.Since(prev.at) < derivedTTL {
		return prev
	}

	spec, err := apps.LatestSpec(s.store, app.ID)
	if err != nil {
		return nil
	}
	b := s.repoBuilder()
	var manifest build.RepoManifest
	if b != nil && spec.Source.Type == "git" {
		manifest = b.ReadRepoManifest(app.Name)
	}

	var authored *manual.Manual
	var codes []manual.ErrorCode
	var codeProblems []string
	var grade *manual.Grade
	if prev != nil && prev.commit == app.DeployedCommit {
		authored, codes, codeProblems, grade = prev.authored, prev.errors, prev.errorProblems, prev.grade
	} else if b != nil && strings.TrimSpace(manifest.Docs.Contract) == build.DocsContract {
		gi := manual.GradeInput{}
		if fsys, err := b.ManualFS(app.Name, manifest.Docs); err == nil {
			m := manual.Read(fsys, true)
			authored = &m
		}
		if manifest.Docs.Errors != "" {
			if raw, err := b.ReadRepoFile(app.Name, manifest.Docs.Errors, maxAPIDocument); err != nil {
				codeProblems = []string{"fog.yaml names " + manifest.Docs.Errors + " for its error codes, and there is no such file"}
				gi.ErrorsMissing = true
			} else {
				codes, codeProblems = manual.ReadErrors(raw, authored)
				gi.ErrorProblems = codeProblems
			}
		}
		if f := manifest.Docs.OpenAPI; f != "" {
			raw, err := b.ReadRepoFile(app.Name, f, maxAPIDocument)
			gi.OpenAPI, gi.OpenAPIMissing = raw, err != nil
		}
		gi.Manual = authored
		g := manual.Assess(gi)
		grade = &g
	}

	title := app.Name
	if authored != nil {
		if ov, ok := authored.Page("overview"); ok && ov.Title != "" {
			title = ov.Title
		}
	}
	in := reference.Input{App: *app, Spec: *spec, Title: title, Manifest: manifest, URL: url, AppNames: names, Errors: codes}
	in.Connected, _ = s.store.ListIntegrations(app.ID)
	in.Consumers, _ = s.store.IntegrationsWithProvider(app.Name)
	if raw, err := s.store.AppIntegrations(app.ID); err == nil {
		in.Declared = apps.ParseDeclared(raw)
	}
	if in.Declared == nil {
		// Recorded at each deploy; until one has finished, the repo says.
		in.Declared, _ = apps.DeclaredFrom(manifest.Integrations)
	}
	if list, err := s.store.ListBackups(app.ID, 1); err == nil && len(list) > 0 {
		in.LastBackup = &list[0]
	}
	if b != nil && manifest.Docs.OpenAPI != "" {
		in.OpenAPI, _ = b.ReadRepoFile(app.Name, manifest.Docs.OpenAPI, maxAPIDocument)
	}

	// What the app wrote, less anything under fog's reference/, which is
	// fog's to write; then fog's.
	all := manual.Manual{Pages: []manual.Page{}}
	if authored != nil {
		all.Problems = append(all.Problems, authored.Problems...)
		for _, pg := range authored.Pages {
			if !strings.HasPrefix(pg.Path, reference.Dir) {
				all.Pages = append(all.Pages, pg)
			}
		}
	}
	all.Problems = append(all.Problems, codeProblems...)
	derived := reference.Pages(in)
	all.Pages = append(all.Pages, derived...)
	members := manual.Manual{Pages: []manual.Page{}}
	for _, pg := range all.Pages {
		if !(strings.HasPrefix(pg.Path, reference.Dir) && pg.Audience == "operator") {
			members.Pages = append(members.Pages, pg)
		}
	}

	c := &cachedManual{
		commit: app.DeployedCommit, title: title, authored: authored, at: time.Now(),
		errors: codes, errorProblems: codeProblems, grade: grade,
		all: viewOf(app.Name, all), members: viewOf(app.Name, members),
	}
	s.manuals.mu.Lock()
	if s.manuals.apps == nil {
		s.manuals.apps = map[string]*cachedManual{}
	}
	s.manuals.apps[app.Name] = c
	s.manuals.mu.Unlock()
	return c
}

// docsReader is whoever is reading: a signed-in person, or an admin
// token's holder, who reads as the operator.
type docsReader struct {
	operator bool
	person   *store.Person
	session  *store.PersonSession
}

func (s *Server) resolveDocsReader(w http.ResponseWriter, r *http.Request) (docsReader, bool) {
	if pc, ok := s.resolvePerson(r); ok {
		return docsReader{operator: pc.Operator, person: pc.Person, session: pc.Session}, true
	}
	header := r.Header.Get("Authorization")
	if token := strings.TrimPrefix(header, "Bearer "); token != header && strings.HasPrefix(token, AdminTokenPrefix) {
		refund, ok := s.reserveStranger(w, r, "admin", "rate limited")
		if !ok {
			return docsReader{}, false
		}
		if _, err := s.store.AdminTokenByDigest(auth.DigestToken(token)); err == nil {
			refund()
			return docsReader{operator: true}, true
		}
	}
	unauthorized(w)
	return docsReader{}, false
}

func readerOf(pc *personCtx) docsReader {
	return docsReader{operator: pc.Operator, person: pc.Person, session: pc.Session}
}

// docsApp is one manual as one reader sees it: fog's, or an app's.
type docsApp struct {
	name string
	url  string
	c    *cachedManual
	v    manualView
}

// readableManuals lists the manuals the reader may read: fog's, then the
// apps' by name. An operator reads every app's; a member, those of the
// apps fog lets them open (shellApps) that have a page for them.
func (s *Server) readableManuals(rd docsReader) ([]docsApp, error) {
	fog := s.fogManual()
	out := []docsApp{{name: fogSource, c: fog, v: fog.all}}
	all, err := s.store.ListApps()
	if err != nil {
		return nil, err
	}
	names := make(map[int64]string, len(all))
	for _, a := range all {
		names[a.ID] = a.Name
	}
	var allowed map[string]string // app → its front door, for a member
	if !rd.operator {
		allowed = map[string]string{}
		if rd.person != nil {
			entries, err := s.shellApps(rd.person, rd.session)
			if err != nil {
				return nil, err
			}
			for _, e := range entries {
				allowed[e.App] = e.URL
			}
		}
	}
	domain, _ := s.store.GetSetting(store.SettingBaseDomain)
	var appsOut []docsApp
	for i := range all {
		app := &all[i]
		url := ""
		if allowed != nil {
			u, ok := allowed[app.Name]
			if !ok {
				continue
			}
			url = u
		} else {
			url = s.frontDoor(app, domain)
		}
		c := s.appManual(app, url, names)
		if c == nil {
			continue
		}
		v := c.view(rd.operator)
		if len(v.m.Pages) == 0 {
			continue
		}
		appsOut = append(appsOut, docsApp{name: app.Name, url: url, c: c, v: v})
	}
	sort.Slice(appsOut, func(i, j int) bool { return appsOut[i].name < appsOut[j].name })
	return append(out, appsOut...), nil
}

// frontDoor is the app's address on the household's domain, "" for an app
// with none: where a manual's links to its screens lead.
func (s *Server) frontDoor(app *store.App, domain string) string {
	spec, err := apps.LatestSpec(s.store, app.ID)
	if err != nil {
		return ""
	}
	for _, rt := range spec.Routes {
		if h := apps.RouteHost(app.Name, rt, domain); h != "" {
			return "https://" + h
		}
	}
	return ""
}

// docsPageSummary is a page as a list shows it.
type docsPageSummary struct {
	Path     string `json:"path"`
	Title    string `json:"title"`
	Summary  string `json:"summary"`
	Audience string `json:"audience"`
}

// docsSource is one manual: fog's or an app's.
type docsSource struct {
	Source string `json:"source"`
	Title  string `json:"title"`
	// URL is the app's address, which its pages' links to screens lead to.
	URL string `json:"url,omitempty"`
	// Commit is what the pages were read from: the app's deployed commit,
	// or fog's version.
	Commit string `json:"commit"`
	// Authored says the app wrote a manual; without one, its pages are
	// only fog's.
	Authored bool              `json:"authored"`
	Pages    []docsPageSummary `json:"pages"`
	// Problems are the manual's, graded against fog-docs/1; shown to the
	// operator, who can do something about them.
	Problems []string `json:"problems,omitempty"`
	// Grade is the manual's level, and what keeps it from the next, for
	// the operator; absent for an app that wrote none, and for fog's own.
	Grade *manual.Grade `json:"grade,omitempty"`
}

func (a docsApp) source(operator bool) docsSource {
	src := docsSource{Source: a.name, Title: a.c.title, URL: a.url, Commit: a.c.commit,
		Authored: a.c.authored != nil, Pages: []docsPageSummary{}}
	for _, pg := range a.v.m.Pages {
		src.Pages = append(src.Pages, docsPageSummary{Path: pg.Path, Title: pg.Title, Summary: pg.Summary, Audience: pg.Audience})
	}
	if operator && a.name != fogSource {
		src.Problems = a.v.m.Problems
		src.Grade = a.c.grade
	}
	return src
}

// GET /api/docs — every manual the person may read: fog's first, then the
// apps' by name.
func (s *Server) handleDocsIndex(w http.ResponseWriter, r *http.Request) {
	s.serveDocsIndex(w, readerOf(s.currentPerson(r)))
}

// GET /admin/v1/docs — the same, for an admin token, as the operator reads.
func (s *Server) handleAdminDocsIndex(w http.ResponseWriter, _ *http.Request) {
	s.serveDocsIndex(w, docsReader{operator: true})
}

func (s *Server) serveDocsIndex(w http.ResponseWriter, rd docsReader) {
	list, err := s.readableManuals(rd)
	if err != nil {
		writeError(w, err)
		return
	}
	out := make([]docsSource, len(list))
	for i, a := range list {
		out[i] = a.source(rd.operator)
	}
	writeJSON(w, http.StatusOK, map[string]any{"sources": out})
}

// lookupManual finds a manual the reader may read by its source name.
func (s *Server) lookupManual(rd docsReader, source string) (docsApp, bool, error) {
	if source == fogSource {
		fog := s.fogManual()
		return docsApp{name: fogSource, c: fog, v: fog.all}, true, nil
	}
	list, err := s.readableManuals(rd)
	if err != nil {
		return docsApp{}, false, err
	}
	for _, a := range list {
		if a.name == source {
			return a, true, nil
		}
	}
	return docsApp{}, false, nil
}

// GET /api/docs/{source}/{path...} — one page, in full, with the manual it
// belongs to.
func (s *Server) handleDocsPage(w http.ResponseWriter, r *http.Request) {
	s.serveDocsPage(w, r, readerOf(s.currentPerson(r)))
}

// GET /admin/v1/docs/{source}/{path...} — the same, for an admin token.
func (s *Server) handleAdminDocsPage(w http.ResponseWriter, r *http.Request) {
	s.serveDocsPage(w, r, docsReader{operator: true})
}

func (s *Server) serveDocsPage(w http.ResponseWriter, r *http.Request, rd docsReader) {
	a, ok, err := s.lookupManual(rd, r.PathValue("source"))
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		notFound(w, "no such manual")
		return
	}
	pg, ok := a.v.m.Page(strings.TrimSuffix(r.PathValue("path"), ".md"))
	if !ok {
		notFound(w, "no such page")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"source": a.source(rd.operator), "page": pg})
}

// maxDocsHits is the most a search answers with.
const maxDocsHits = 20

// GET /api/docs/search?q=…[&source=…] — the sections that match, best
// first, across every manual the person may read, or one.
func (s *Server) handleDocsSearch(w http.ResponseWriter, r *http.Request) {
	s.serveDocsSearch(w, r, readerOf(s.currentPerson(r)))
}

// GET /admin/v1/docs/search?q=…[&source=…] — the same, for an admin token.
func (s *Server) handleAdminDocsSearch(w http.ResponseWriter, r *http.Request) {
	s.serveDocsSearch(w, r, docsReader{operator: true})
}

func (s *Server) serveDocsSearch(w http.ResponseWriter, r *http.Request, rd docsReader) {
	hits, err := s.searchManuals(rd, r.URL.Query().Get("q"), r.URL.Query().Get("source"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"hits": hits})
}

func (s *Server) searchManuals(rd docsReader, q, only string) ([]manual.Hit, error) {
	list, err := s.readableManuals(rd)
	if err != nil {
		return nil, err
	}
	hits := []manual.Hit{}
	for _, a := range list {
		if only == "" || only == a.name {
			hits = append(hits, a.v.ix.Search(q, nil, maxDocsHits)...)
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].Score > hits[j].Score })
	if len(hits) > maxDocsHits {
		hits = hits[:maxDocsHits]
	}
	return hits, nil
}

// fogDocsLink is a link to another manual's page (docs/docs-contract.md,
// "Linking to fog's pages"): fog-docs:<source>/<page>[.md][#anchor].
var fogDocsLink = regexp.MustCompile(`\]\(fog-docs:([a-z0-9][a-z0-9-]*)/([^)#\s]+?)(?:\.md)?(#[^)\s]*)?\)`)

// GET /docs/{source}/{path...}.md — a page as plain markdown, for an agent
// or a terminal. Anything else under /docs is a page of the web UI.
func (s *Server) handleDocsMarkdown(w http.ResponseWriter, r *http.Request) {
	p := r.PathValue("path")
	if !strings.HasSuffix(p, ".md") {
		ui.Handler().ServeHTTP(w, r)
		return
	}
	rd, ok := s.resolveDocsReader(w, r)
	if !ok {
		return
	}
	a, ok, err := s.lookupManual(rd, r.PathValue("source"))
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		notFound(w, "no such manual")
		return
	}
	pg, ok := a.v.m.Page(strings.TrimSuffix(p, ".md"))
	if !ok {
		notFound(w, "no such page")
		return
	}
	// Links to fog's pages become addresses an agent can fetch.
	body := fogDocsLink.ReplaceAllString(pg.Body, "]("+requestOrigin(r)+"/docs/$1/$2.md$3)")
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	fmt.Fprintf(w, "# %s\n\n> %s\n\n<!-- %s manual, %s, read from %s -->\n\n%s",
		pg.Title, pg.Summary, a.c.title, pg.Path, a.c.commit, body)
}

// GET /docs/llms.txt — every manual the reader may read, as an index of
// links (llmstxt.org): the page to hand an agent before it touches
// anything on this server.
func (s *Server) handleDocsLLMs(w http.ResponseWriter, r *http.Request) {
	rd, ok := s.resolveDocsReader(w, r)
	if !ok {
		return
	}
	list, err := s.readableManuals(rd)
	if err != nil {
		writeError(w, err)
		return
	}
	base := requestOrigin(r)
	var b strings.Builder
	b.WriteString("# Fog\n\n")
	b.WriteString("> This household's server, and the apps it runs. Each app's manual says how to use it and how to fix it, and fog's reference pages say how fog runs it, as it is now; fog's own pages say how fog works. Every page below is plain markdown, written for the version that is running.\n\n")
	for _, a := range list[1:] {
		fmt.Fprintf(&b, "## %s (%s, %s)\n\n", a.c.title, a.name, shortCommit(a.c.commit))
		for _, pg := range a.v.m.Pages {
			fmt.Fprintf(&b, "- [%s](%s/docs/%s/%s.md): %s\n", pg.Title, base, a.name, pg.Path, pg.Summary)
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "## Fog %s\n\n", config.Version)
	for _, pg := range list[0].v.m.Pages {
		fmt.Fprintf(&b, "- [%s](%s/docs/fog/%s.md): %s\n", pg.Title, base, pg.Path, pg.Summary)
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte(b.String()))
}

func shortCommit(c string) string {
	if len(c) > 12 {
		return c[:12]
	}
	if c == "" {
		return "not deployed"
	}
	return c
}
