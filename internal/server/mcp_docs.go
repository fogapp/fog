package server

// Manuals over MCP (docs/docs-contract.md): the doors an agent fixing
// something on this server reads through. Search, read, and say when a
// page is wrong. An MCP token reads as the operator does.
//
// A wrong page is reported as an issue of the app's, in the Inbox, the
// same way whether a person said so on the Docs page or an agent did over
// MCP: whoever keeps the app sees it, and Maintenance can take it from
// there.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"gitea.lan/matthew/fog/internal/issues"
	"gitea.lan/matthew/fog/internal/manual"
	"gitea.lan/matthew/fog/internal/store"
)

const (
	// maxReportText bounds what one report may say.
	maxReportText = 2000
	// maxOpenReports is how many reports one app's manual may have open at
	// once: past it, a new one is refused until some are dealt with, so
	// nothing can fill the Inbox with them.
	maxOpenReports = 20
)

type docsSearchIn struct {
	Query string `json:"query" jsonschema:"what to look for: a symptom, a screen, a setting, a variable's name, a path of an API"`
	App   string `json:"app,omitempty" jsonschema:"only this app's manual, or fog for fog's own pages; every manual when left out"`
}

type docsReadIn struct {
	App  string `json:"app" jsonschema:"the app's name, or fog for fog's own pages"`
	Page string `json:"page,omitempty" jsonschema:"the page's path, as search or the list gives it (troubleshooting, tasks/add-a-library, reference/environment); left out, the list of the manual's pages"`
	// Section narrows a long page to one of its parts.
	Section string `json:"section,omitempty" jsonschema:"one section of the page, by its anchor (as search gives it), to read only that part"`
}

type docsReportIn struct {
	App     string `json:"app" jsonschema:"the app whose manual is wrong, or fog"`
	Page    string `json:"page" jsonschema:"the page's path"`
	Problem string `json:"problem" jsonschema:"what is wrong or missing, and what is true instead if you know it: what you were told, what you found"`
}

func (s *Server) addDocsTools(srv *mcp.Server) {
	tool(srv, "fog_docs_search",
		"Search the manuals: every app's (how to use it, fix it, and the reference fog writes for it: how it runs, its environment, its integrations, its API) and fog's own pages. "+
			"Answers the sections that match every word, best first, each with its app, page, anchor and a line of it. Read one with fog_docs_read. "+
			"Search before changing an app: its troubleshooting page says what has gone wrong before and how it was fixed.",
		s.mcpDocsSearch)
	tool(srv, "fog_docs_read",
		"Read a page of a manual, as markdown, with the commit it was read from: what the app says is for the version running. "+
			"Give section (an anchor from search) to read one part of a long page. Without page, the manual's pages and what each says. "+
			"Every app has reference/running, reference/environment and reference/fog, written by fog from what it runs; reference/api when it has an API. "+
			"A link fog-docs:<app>/<page>#<anchor> is another page, read with this tool.",
		s.mcpDocsRead)
	tool(srv, "fog_docs_report",
		"Say that a page of a manual is wrong or missing something: it is filed in the Inbox as an issue of the app's, for whoever keeps the app to correct. "+
			"Use it when what a page says didn't match what you found. Say what is true instead, if you know.",
		s.mcpDocsReport)
}

func (s *Server) mcpDocsSearch(_ context.Context, in docsSearchIn) (any, error) {
	if strings.TrimSpace(in.Query) == "" {
		return nil, errors.New("query is empty")
	}
	hits, err := s.searchManuals(docsReader{operator: true}, in.Query, in.App)
	if err != nil {
		return nil, err
	}
	if len(hits) == 0 {
		return map[string]any{"hits": hits, "hint": "Nothing matches every word: try fewer words, or none of the app's own names for things."}, nil
	}
	return map[string]any{"hits": hits}, nil
}

func (s *Server) mcpDocsRead(_ context.Context, in docsReadIn) (any, error) {
	a, ok, err := s.lookupManual(docsReader{operator: true}, in.App)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("there is no manual called %q: it is an app's name, or fog", in.App)
	}
	if in.Page == "" {
		return a.source(true), nil
	}
	pg, ok := a.v.m.Page(strings.TrimSuffix(strings.Trim(in.Page, "/"), ".md"))
	if !ok {
		return nil, fmt.Errorf("%s's manual has no page %q: fog_docs_read with only app lists them", in.App, in.Page)
	}
	body := pg.Body
	if in.Section != "" {
		part, ok := section(body, in.Section)
		if !ok {
			return nil, fmt.Errorf("%s has no section %q", pg.Path, in.Section)
		}
		body = part
	}
	return map[string]any{
		"app": a.name, "manual": a.c.title, "commit": a.c.commit,
		"page": pg.Path, "title": pg.Title, "summary": pg.Summary, "audience": pg.Audience,
		"markdown": body,
	}, nil
}

// section is the part of a page under the "##" heading with that anchor.
func section(body, anchor string) (string, bool) {
	var b strings.Builder
	in, inFence := false, false
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
		}
		if !inFence && strings.HasPrefix(line, "## ") {
			if in {
				break
			}
			in = manual.Anchor(line[3:]) == anchor
		}
		if in {
			b.WriteString(line + "\n")
		}
	}
	return b.String(), in
}

func (s *Server) mcpDocsReport(_ context.Context, in docsReportIn) (any, error) {
	id, err := s.reportDocs(docsReader{operator: true}, in.App, in.Page, in.Problem, "an agent, over MCP")
	if err != nil {
		return nil, err
	}
	return map[string]any{"issue": id, "filed": "in the Inbox, as an issue of " + in.App + "'s"}, nil
}

// reportDocs files what is wrong with a page as an issue of the app's.
// The same problem about the same page is the same issue.
func (s *Server) reportDocs(rd docsReader, app, page, problem, by string) (int64, error) {
	problem = strings.TrimSpace(problem)
	if problem == "" {
		return 0, errors.New("say what is wrong with the page")
	}
	if utf8.RuneCountInString(problem) > maxReportText {
		problem = string([]rune(problem)[:maxReportText]) + "…"
	}
	a, ok, err := s.lookupManual(rd, app)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, fmt.Errorf("there is no manual called %q", app)
	}
	pg, ok := a.v.m.Page(strings.TrimSuffix(strings.Trim(page, "/"), ".md"))
	if !ok {
		return 0, fmt.Errorf("%s's manual has no page %q", app, page)
	}

	var appID int64
	appName := ""
	if app != fogSource {
		st, err := s.store.AppByName(app)
		if err != nil {
			return 0, err
		}
		appID, appName = st.ID, st.Name
	}
	open, err := s.store.ListIssues([]string{"open"}, 10000)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, is := range open {
		if is.Kind == issues.KindDocsReport && is.AppID == appID {
			n++
		}
	}
	if n >= maxOpenReports {
		return 0, fmt.Errorf("%s's manual already has %d reports open in the Inbox; one has to be dealt with before another is filed", a.c.title, n)
	}

	sum := sha256.Sum256([]byte(pg.Path + "\x00" + problem))
	where := "Correct it in the app's repository"
	if strings.HasPrefix(pg.Path, "reference/") {
		where = "Fog writes this page from what the app runs: if it is wrong, so is what fog knows, or fog itself"
	} else if app == fogSource {
		where = "Correct it in fog's docs/"
	}
	f := store.IssueFinding{
		Kind:     issues.KindDocsReport,
		AppID:    appID,
		AppName:  appName,
		Subject:  "page:" + pg.Path + ":" + hex.EncodeToString(sum[:])[:12],
		Severity: "info",
		Title:    fmt.Sprintf("%s's manual: %q is wrong", a.c.title, pg.Title),
		Detail:   fmt.Sprintf("Reported by %s, about the version read from %s:\n\n%s", by, shortCommit(a.c.commit), problem),
		Fix:      where + ", then acknowledge this.",
		FixURL:   "/docs/" + a.name + "/" + pg.Path,
	}
	if _, err := s.store.SyncIssues(issues.KindDocsReport, nil, []store.IssueFinding{f}); err != nil {
		return 0, err
	}
	filed, err := s.store.ListIssues([]string{"open", "acked"}, 10000)
	if err != nil {
		return 0, err
	}
	for _, is := range filed {
		if is.Kind == issues.KindDocsReport && is.AppID == appID && is.Subject == f.Subject {
			return is.ID, nil
		}
	}
	return 0, nil
}

// POST /api/docs/report {source, page, problem} — a person says a page is
// wrong, from the Docs page.
func (s *Server) handleDocsReport(w http.ResponseWriter, r *http.Request) {
	pc := s.currentPerson(r)
	var in struct {
		Source  string `json:"source"`
		Page    string `json:"page"`
		Problem string `json:"problem"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	by := "someone on the Docs page"
	if pc.Person != nil && pc.Person.Handle != "" {
		by = "@" + pc.Person.Handle + ", on the Docs page"
	}
	id, err := s.reportDocs(readerOf(pc), in.Source, in.Page, in.Problem, by)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"issue": id})
}
