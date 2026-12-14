package server

// In-app help (docs/docs-contract.md, "In each app"): an app's manual, read
// beside the app, in a sheet fog-ui opens over it. The sheet frames this
// page, so it is built to be framed by a sibling app and nothing else can be
// done through it:
//
//   - It is rendered here, not by fog's single-page app: the console never
//     loads in the frame, so there is nothing in it to click through to.
//   - It runs no script and sends no form: a page that does nothing on a
//     click can't be clicked into doing something (clickjacking has nothing
//     to steal).
//   - Only the app the manual belongs to may frame it (frame-ancestors),
//     and fog itself.
//
// It reads with the person's fog session, which the frame carries because
// the app and fog are the same site; a person who isn't signed in to fog is
// told so and given a link to sign in, in a tab of its own.

import (
	"bytes"
	"html/template"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"

	"gitea.lan/matthew/fog/internal/manual"
	"gitea.lan/matthew/fog/internal/store"
)

// helpLinks rewrites a help page's links as the frame needs them: another
// page of a manual stays in the frame, a screen of the app opens in the app
// (the frame's parent), and the rest of the web in a tab of its own.
type helpLinks struct {
	source, page, url, theme string
}

func (h helpLinks) helpURL(source, page, anchor string) string {
	u := "/docs-help/" + url.PathEscape(source) + "/" + escapePath(page)
	if h.theme != "" {
		u += "?theme=" + url.QueryEscape(h.theme)
	}
	if anchor != "" {
		u += "#" + anchor
	}
	return u
}

func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}

// Transform implements parser.ASTTransformer.
func (h helpLinks) Transform(doc *ast.Document, reader text.Reader, _ parser.Context) {
	src := reader.Source()
	var images []*ast.Image
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *ast.Heading:
			if n.Level == 2 || n.Level == 3 {
				n.SetAttributeString("id", []byte(manual.Anchor(string(nodeText(n, src)))))
			}
		case *ast.Link:
			dest, target := h.resolve(string(n.Destination))
			n.Destination = []byte(dest)
			if target != "" {
				n.SetAttributeString("target", []byte(target))
				n.SetAttributeString("rel", []byte("noopener noreferrer"))
			}
		case *ast.Image:
			images = append(images, n)
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	// Pictures load from nowhere here (img-src): say what each was. Swapped
	// once the walk is done, which a node replaced mid-walk would cut short.
	for _, img := range images {
		alt := string(nodeText(img, src))
		if alt == "" {
			alt = "picture"
		}
		img.Parent().ReplaceChild(img.Parent(), img, ast.NewString([]byte("["+alt+"]")))
	}
}

// nodeText is a node's text, its children's run together.
func nodeText(n ast.Node, src []byte) []byte {
	var b bytes.Buffer
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		switch t := c.(type) {
		case *ast.Text:
			b.Write(t.Segment.Value(src))
		case *ast.String:
			b.Write(t.Value)
		default:
			b.Write(nodeText(c, src))
		}
	}
	return b.Bytes()
}

// resolve is where a link leads from the frame, and the frame it opens in.
func (h helpLinks) resolve(dest string) (string, string) {
	if m := strings.TrimPrefix(dest, "fog-docs:"); m != dest {
		page, anchor, _ := strings.Cut(m, "#")
		source, p, _ := strings.Cut(page, "/")
		return h.helpURL(source, strings.TrimSuffix(p, ".md"), anchor), ""
	}
	if strings.HasPrefix(dest, "/") {
		if h.url == "" {
			return dest, "_blank"
		}
		return h.url + dest, "_top"
	}
	if strings.Contains(dest, ":") {
		return dest, "_blank"
	}
	file, anchor, _ := strings.Cut(dest, "#")
	if file == "" {
		return "#" + anchor, ""
	}
	if !strings.EqualFold(path.Ext(file), ".md") {
		return dest, "_blank"
	}
	to := path.Clean(path.Join(path.Dir(h.page), strings.TrimSuffix(file, path.Ext(file))))
	return h.helpURL(h.source, to, anchor), ""
}

var helpTemplate = template.Must(template.New("help").Parse(`<!doctype html>
<html lang="en"{{if .Theme}} data-theme="{{.Theme}}"{{end}}>
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}} · {{.Manual}} help</title>
<style>
:root { color-scheme: light dark; --bg: #fafafa; --ink: #18181b; --muted: #5f5f6a; --faint: #8b8b95; --hair: #e4e4e7; --accent: #2f6fb5; --code: #f1f1f3; --hover: #f0f0f2; }
@media (prefers-color-scheme: dark) { :root:not([data-theme=light]) { --bg: #141416; --ink: #ececef; --muted: #a4a4ad; --faint: #75757e; --hair: #2a2a2f; --accent: #6aa5e8; --code: #1d1d21; --hover: #1d1d21; } }
:root[data-theme=dark] { --bg: #141416; --ink: #ececef; --muted: #a4a4ad; --faint: #75757e; --hair: #2a2a2f; --accent: #6aa5e8; --code: #1d1d21; --hover: #1d1d21; }
* { box-sizing: border-box; }
body { margin: 0; background: var(--bg); color: var(--ink); font: 14px/1.6 system-ui, -apple-system, "Segoe UI", sans-serif; -webkit-font-smoothing: antialiased; }
main { padding: 20px 20px 32px; max-width: 46rem; }
.manual { color: var(--muted); font-size: 13px; margin: 0 0 4px; }
.manual a { color: inherit; }
h1 { font-size: 20px; line-height: 1.3; margin: 0 0 4px; }
.summary { color: var(--muted); margin: 0 0 16px; }
h2 { font-size: 16px; margin: 28px 0 8px; }
h3 { font-size: 14px; margin: 20px 0 6px; }
p, ul, ol, table, pre, blockquote { margin: 0 0 12px; }
ul, ol { padding-left: 22px; }
li { margin: 2px 0; }
a { color: var(--accent); }
code { font: 12px ui-monospace, SFMono-Regular, Menlo, monospace; background: var(--code); border: 1px solid var(--hair); border-radius: 4px; padding: 0 3px; }
pre { background: var(--code); border: 1px solid var(--hair); border-radius: 8px; padding: 10px; overflow-x: auto; }
pre code { border: 0; padding: 0; }
blockquote { border-left: 2px solid var(--hair); padding-left: 10px; color: var(--muted); }
table { border-collapse: collapse; width: 100%; font-size: 13px; display: block; overflow-x: auto; }
th, td { text-align: left; vertical-align: top; padding: 6px 10px 6px 0; border-bottom: 1px solid var(--hair); }
th { font-size: 12px; font-weight: 500; text-transform: uppercase; color: var(--muted); }
hr { border: 0; border-top: 1px solid var(--hair); margin: 24px 0; }
.more { margin-top: 28px; border-top: 1px solid var(--hair); padding-top: 16px; }
.more h2 { margin-top: 0; font-size: 13px; color: var(--muted); font-weight: 500; }
.more ul { list-style: none; padding: 0; }
.more a { color: var(--ink); text-decoration: none; display: block; padding: 3px 0; }
.more a:hover { text-decoration: underline; }
.more .here { color: var(--accent); }
.foot { margin-top: 20px; font-size: 13px; color: var(--faint); display: flex; flex-wrap: wrap; gap: 6px 16px; }
.foot a { color: var(--muted); }
</style>
</head>
<body>
<main>
{{if .SignIn}}
<h1>{{.Manual}} help</h1>
<p class="summary">Sign in to fog to read it.</p>
<p><a href="{{.SignIn}}" target="_blank" rel="noopener noreferrer">Sign in to fog</a>, then come back and open help again.</p>
{{else if .NotFound}}
<h1>Help</h1>
<p class="summary">{{.NotFound}}</p>
{{else}}
<p class="manual">{{.Manual}} help</p>
<h1>{{.Title}}</h1>
<p class="summary">{{.Summary}}</p>
{{.Body}}
{{if .Pages}}<nav class="more" aria-label="More in this manual"><h2>More in {{.Manual}}'s manual</h2><ul>
{{range .Pages}}<li><a href="{{.URL}}"{{if .Here}} class="here" aria-current="page"{{end}}>{{.Title}}</a></li>
{{end}}</ul></nav>{{end}}
<p class="foot"><a href="{{.Full}}" target="_blank" rel="noopener noreferrer">Open in fog</a><a href="{{.Full}}" target="_blank" rel="noopener noreferrer">Something's wrong with this page</a><span>{{.Commit}}</span></p>
{{end}}
</main>
</body>
</html>
`))

type helpPageLink struct {
	Title, URL string
	Here       bool
}

type helpView struct {
	Theme, Manual, Title, Summary, SignIn, NotFound, Full, Commit string
	Body                                                          template.HTML
	Pages                                                         []helpPageLink
}

// GET /docs-help/{source}[/{path...}][?route=…][&theme=…] — a page of a
// manual for the help sheet: the one path names, else the one that
// explains the screen route names, else the overview.
func (s *Server) handleDocsHelp(w http.ResponseWriter, r *http.Request) {
	source := r.PathValue("source")
	theme := r.URL.Query().Get("theme")
	if theme != "dark" && theme != "light" {
		theme = ""
	}
	view := helpView{Theme: theme, Manual: source}

	// Who may frame it is settled before anything else is said: the app
	// itself, at its own address, and fog.
	ancestors := "'self'"
	pc, signedIn := s.resolvePerson(r)
	var a docsApp
	found := false
	if signedIn {
		var err error
		if a, found, err = s.lookupManual(readerOf(pc), source); err != nil {
			writeError(w, err)
			return
		}
	}
	if found && a.url != "" {
		ancestors += " " + a.url
	} else if !found {
		// Before sign-in, or for an app this person can't open, the app's
		// own address still frames the answer that says so.
		domain, _ := s.store.GetSetting(store.SettingBaseDomain)
		if app, err := s.store.AppByName(source); err == nil {
			if u := s.frontDoor(app, domain); u != "" {
				ancestors += " " + u
			}
		}
	}
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' data:; base-uri 'none'; form-action 'none'; frame-ancestors "+ancestors)
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")

	switch {
	case !signedIn:
		view.SignIn = "/login?" + url.Values{"next": {"/docs/" + source}}.Encode()
	case !found:
		view.NotFound = "There's no help for " + source + " here, or it isn't yours to read."
	default:
		view.Manual = a.c.title
		var pg manual.Page
		ok := false
		if p := strings.Trim(r.PathValue("path"), "/"); p != "" {
			pg, ok = a.v.m.Page(strings.TrimSuffix(p, ".md"))
		} else {
			pg, ok = a.v.m.ForRoute(r.URL.Query().Get("route"))
		}
		if !ok && len(a.v.m.Pages) > 0 {
			pg, ok = a.v.m.Pages[0], true
		}
		if !ok {
			view.NotFound = "That page isn't in " + a.c.title + "'s manual."
			break
		}
		links := helpLinks{source: a.name, page: pg.Path, url: a.url, theme: theme}
		md := goldmark.New(
			goldmark.WithExtensions(extension.GFM),
			goldmark.WithParserOptions(parser.WithASTTransformers(util.Prioritized(links, 100))),
		)
		var body bytes.Buffer
		if err := md.Convert([]byte(pg.Body), &body); err != nil {
			writeError(w, err)
			return
		}
		view.Title, view.Summary, view.Body = pg.Title, pg.Summary, template.HTML(body.String()) // #nosec G203 -- goldmark leaves raw HTML out
		view.Full = "/docs/" + url.PathEscape(a.name) + "/" + escapePath(pg.Path)
		view.Commit = shortCommit(a.c.commit)
		for _, p := range a.v.m.Pages {
			view.Pages = append(view.Pages, helpPageLink{Title: p.Title, URL: links.helpURL(a.name, p.Path, ""), Here: p.Path == pg.Path})
		}
	}
	_ = helpTemplate.Execute(w, view)
}
