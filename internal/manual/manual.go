// Package manual reads a manual (docs/docs-contract.md): the pages an app
// writes in its repo, or fog's own docs, as titled, summarised pages that
// can be listed, checked and searched.
package manual

import (
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// Page is one page of a manual.
type Page struct {
	// Path is the page's path in the manual without ".md":
	// "overview", "tasks/add-a-library".
	Path     string   `json:"path"`
	Title    string   `json:"title"`
	Summary  string   `json:"summary"`
	Audience string   `json:"audience"`
	Routes   []string `json:"routes,omitempty"`
	// Body is the page's markdown, without its front matter or a leading
	// title heading (the title is shown on its own).
	Body string `json:"body,omitempty"`
	// Truncated says the file was longer than fog reads.
	Truncated bool `json:"truncated,omitempty"`
}

// Manual is the pages of one manual, in reading order, and what is wrong
// with it as the contract grades it.
type Manual struct {
	Pages    []Page   `json:"pages"`
	Problems []string `json:"problems,omitempty"`
}

// Page finds a page by its path.
func (m *Manual) Page(p string) (Page, bool) {
	for _, pg := range m.Pages {
		if pg.Path == p {
			return pg, true
		}
	}
	return Page{}, false
}

// Audiences a page may be written for.
var Audiences = map[string]bool{"member": true, "admin": true, "operator": true}

const (
	// MaxPages is how many pages fog reads of one manual; a manual is
	// written by hand, and one with more is something else.
	MaxPages = 300
	// MaxPageBytes is how much of one page fog reads.
	MaxPageBytes = 256 * 1024
	// MaxSummary is the longest summary the contract allows.
	MaxSummary = 200
)

// Read reads the manual rooted at fsys. With frontMatter, pages are an
// app's, written to fog-docs/1: each starts with front matter, and the
// manual is checked against the contract. Without, they are fog's own
// docs: a page's title is its first heading and its summary its first
// paragraph, and nothing is graded.
//
// Symlinks are skipped, never followed: a repo may point one anywhere on
// the host, and fog must not read it on the repo's say-so. So are hidden
// files and directories.
func Read(fsys fs.FS, frontMatter bool) Manual {
	m := Manual{Pages: []Page{}}
	_ = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if p != "." && strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() || !d.Type().IsRegular() || !strings.EqualFold(path.Ext(p), ".md") {
			return nil
		}
		if len(m.Pages) >= MaxPages {
			m.Problems = appendOnce(m.Problems, "the manual has more than the 300 pages fog reads")
			return fs.SkipAll
		}
		pg, problems := readPage(fsys, p, frontMatter)
		m.Pages = append(m.Pages, pg)
		m.Problems = append(m.Problems, problems...)
		return nil
	})
	sortPages(m.Pages)
	if frontMatter {
		m.Problems = append(m.Problems, m.check()...)
	}
	return m
}

func readPage(fsys fs.FS, p string, frontMatter bool) (Page, []string) {
	pg := Page{Path: strings.TrimSuffix(p, path.Ext(p)), Audience: "member"}
	var problems []string
	f, err := fsys.Open(p)
	if err != nil {
		return pg, []string{p + " can't be read"}
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, MaxPageBytes+1))
	if err != nil {
		return pg, []string{p + " can't be read"}
	}
	if len(buf) > MaxPageBytes {
		buf = buf[:MaxPageBytes]
		pg.Truncated = true
		problems = append(problems, p+" is longer than the 256 KiB fog reads")
	}
	text := strings.ReplaceAll(string(buf), "\r\n", "\n")
	if !utf8.ValidString(text) {
		text = strings.ToValidUTF8(text, "�")
	}

	if frontMatter {
		fm, body, ok := splitFrontMatter(text)
		text = body
		if !ok {
			problems = append(problems, p+" has no front matter")
		} else {
			var meta struct {
				Title    string   `yaml:"title"`
				Summary  string   `yaml:"summary"`
				Audience string   `yaml:"audience"`
				Routes   []string `yaml:"routes"`
			}
			if err := yaml.Unmarshal([]byte(fm), &meta); err != nil {
				problems = append(problems, p+"'s front matter can't be read: "+firstLine(err.Error()))
			}
			pg.Title = strings.TrimSpace(meta.Title)
			pg.Summary = strings.TrimSpace(meta.Summary)
			pg.Routes = cleanRoutes(meta.Routes)
			if a := strings.TrimSpace(meta.Audience); a != "" {
				if Audiences[a] {
					pg.Audience = a
				} else {
					problems = append(problems, p+"'s audience "+quote(a)+" is not member, admin or operator")
				}
			}
			if pg.Title == "" {
				problems = append(problems, p+" has no title")
			}
			if pg.Summary == "" {
				problems = append(problems, p+" has no summary")
			} else if utf8.RuneCountInString(pg.Summary) > MaxSummary {
				problems = append(problems, p+"'s summary is longer than 200 characters")
			}
		}
	}

	title, body := splitTitle(text)
	if pg.Title == "" {
		pg.Title = title
	}
	if pg.Title == "" {
		pg.Title = humanize(path.Base(pg.Path))
	}
	if pg.Summary == "" {
		pg.Summary = firstParagraph(body)
	}
	pg.Body = strings.TrimSpace(body) + "\n"
	return pg, problems
}

// splitFrontMatter separates a leading "---" block from the page.
func splitFrontMatter(text string) (fm, body string, ok bool) {
	if !strings.HasPrefix(text, "---\n") {
		return "", text, false
	}
	rest := text[4:]
	end := strings.Index(rest, "\n---\n")
	if end < 0 {
		if strings.HasSuffix(rest, "\n---") {
			return rest[:len(rest)-4], "", true
		}
		return "", text, false
	}
	return rest[:end], rest[end+5:], true
}

// splitTitle takes a leading "# " heading off the page, as its title.
func splitTitle(text string) (string, string) {
	t := strings.TrimLeft(text, "\n")
	if !strings.HasPrefix(t, "# ") {
		return "", text
	}
	line, rest, _ := strings.Cut(t, "\n")
	return strings.TrimSpace(strings.TrimPrefix(line, "# ")), rest
}

// firstParagraph is a page's first paragraph of prose, as a summary: one
// line, cut at a word to fit.
func firstParagraph(body string) string {
	inFence := false
	var para []string
	for _, line := range strings.Split(body, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if t == "" {
			if len(para) > 0 {
				break
			}
			continue
		}
		if len(para) == 0 && (strings.HasPrefix(t, "#") || strings.HasPrefix(t, "|") || strings.HasPrefix(t, "<") ||
			strings.HasPrefix(t, "- ") || strings.HasPrefix(t, "* ") || strings.HasPrefix(t, ">") || strings.HasPrefix(t, "![")) {
			continue
		}
		para = append(para, t)
	}
	return clip(plain(strings.Join(para, " ")), MaxSummary)
}

var (
	linkRe = regexp.MustCompile(`!?\[([^\]]*)\]\(([^)\s]+)(?:\s+"[^"]*")?\)`)
	// Underscores stay: they are more often in a name (GLASS_API_KEY)
	// than around one.
	emphRe   = regexp.MustCompile("[*`]+")
	spacesRe = regexp.MustCompile(`\s+`)
)

// plain is markdown as text: links as their words, no emphasis.
func plain(s string) string {
	s = linkRe.ReplaceAllString(s, "$1")
	s = emphRe.ReplaceAllString(s, "")
	return strings.TrimSpace(spacesRe.ReplaceAllString(s, " "))
}

// clip cuts s to at most n characters, at a word, with an ellipsis.
func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)[:n-1]
	cut := string(r)
	if i := strings.LastIndex(cut, " "); i > n/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,;:—-") + "…"
}

func cleanRoutes(in []string) []string {
	var out []string
	for _, r := range in {
		if r = strings.TrimSpace(r); strings.HasPrefix(r, "/") {
			out = append(out, r)
		}
	}
	return out
}

// sortPages puts a manual in reading order: the overview, then tasks,
// concepts, troubleshooting, and anything else, each by title.
func sortPages(pages []Page) {
	rank := func(p string) int {
		switch {
		case p == "overview":
			return 0
		case strings.HasPrefix(p, "tasks/"):
			return 1
		case strings.HasPrefix(p, "concepts/"):
			return 2
		case IsTroubleshooting(p):
			return 3
		}
		return 4
	}
	sort.SliceStable(pages, func(i, j int) bool {
		ri, rj := rank(pages[i].Path), rank(pages[j].Path)
		if ri != rj {
			return ri < rj
		}
		return strings.ToLower(pages[i].Title) < strings.ToLower(pages[j].Title)
	})
}

// IsTroubleshooting says whether the page at p is troubleshooting: the
// one troubleshooting.md, or a page of troubleshooting/, which a manual
// with many entries uses to group them.
func IsTroubleshooting(p string) bool {
	return p == "troubleshooting" || strings.HasPrefix(p, "troubleshooting/")
}

// Troubleshooting is the manual's troubleshooting pages, in order.
func (m *Manual) Troubleshooting() []Page {
	var out []Page
	for _, pg := range m.Pages {
		if IsTroubleshooting(pg.Path) {
			out = append(out, pg)
		}
	}
	return out
}

// Anchor is a heading's anchor, as the contract defines it: lowercase,
// apostrophes dropped, every other run of characters that aren't letters
// or digits one "-", none at either end.
func Anchor(heading string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(plain(heading)) {
		switch {
		case r == '\'' || r == '’':
			continue
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
		default:
			dash = true
		}
	}
	return b.String()
}

// Headings are a page's "##" headings, outside code blocks.
func Headings(body string) []string {
	var out []string
	inFence := false
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			continue
		}
		if !inFence && strings.HasPrefix(line, "## ") {
			out = append(out, strings.TrimSpace(line[3:]))
		}
	}
	return out
}

// check grades the manual against fog-docs/1's bronze: the pages it must
// have, and links between its pages that lead somewhere.
func (m *Manual) check() []string {
	var problems []string
	hasTask := false
	for _, pg := range m.Pages {
		if strings.HasPrefix(pg.Path, "tasks/") {
			hasTask = true
		}
	}
	if _, ok := m.Page("overview"); !ok {
		problems = append(problems, "there is no overview.md")
	}
	if !hasTask {
		problems = append(problems, "there is no task in tasks/")
	}
	if len(m.Troubleshooting()) == 0 {
		problems = append(problems, "there is no troubleshooting.md (or troubleshooting/)")
	}
	anchors := map[string]map[string]bool{}
	for _, pg := range m.Pages {
		set := map[string]bool{}
		for _, h := range Headings(pg.Body) {
			set[Anchor(h)] = true
		}
		anchors[pg.Path] = set
	}
	for _, pg := range m.Pages {
		for _, match := range linkRe.FindAllStringSubmatch(pg.Body, -1) {
			target := match[2]
			if isOutside(target) {
				continue
			}
			file, frag, _ := strings.Cut(target, "#")
			dest := pg.Path
			if file != "" {
				if !strings.EqualFold(path.Ext(file), ".md") {
					continue
				}
				dest = path.Clean(path.Join(path.Dir(pg.Path), strings.TrimSuffix(file, path.Ext(file))))
			}
			set, ok := anchors[dest]
			switch {
			case !ok:
				problems = append(problems, pg.Path+".md links to "+target+", which isn't in the manual")
			case frag != "" && !set[frag]:
				problems = append(problems, pg.Path+".md links to "+target+", which has no such heading")
			}
		}
	}
	return problems
}

// isOutside says a link leads out of the manual: to the web, to an address,
// to a screen of the app, which is a path from its root, or to another
// manual (fog-docs:fog/backup-contract); or isn't a link at all, but a key
// or a value drawn as a chip ([⌘K](key:), [Needs action](value:)).
func isOutside(target string) bool {
	return strings.HasPrefix(target, "/") || strings.Contains(target, "://") ||
		strings.HasPrefix(target, "mailto:") || strings.HasPrefix(target, "fog-docs:") ||
		target == "key:" || target == "value:"
}

func humanize(base string) string {
	s := strings.TrimSpace(strings.NewReplacer("-", " ", "_", " ").Replace(base))
	if s == "" {
		return base
	}
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:]
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

func quote(s string) string { return "\"" + s + "\"" }

func appendOnce(list []string, s string) []string {
	for _, x := range list {
		if x == s {
			return list
		}
	}
	return append(list, s)
}

// ForRoute is the page that explains the app's screen at route (a path
// with its query), as fog-docs/1 matches routes: a pattern's path is the
// route's path, or, ending in "*", the start of it; a query in a pattern
// must be in the route with that value. The longest pattern wins, the
// overview when nothing matches.
func (m *Manual) ForRoute(route string) (Page, bool) {
	path, rawQuery, _ := strings.Cut(route, "?")
	query, _ := url.ParseQuery(rawQuery)
	best, bestLen := Page{}, -1
	for _, pg := range m.Pages {
		for _, pattern := range pg.Routes {
			if routeMatches(pattern, path, query) && len(pattern) > bestLen {
				best, bestLen = pg, len(pattern)
			}
		}
	}
	if bestLen >= 0 {
		return best, true
	}
	return m.Page("overview")
}

func routeMatches(pattern, path string, query url.Values) bool {
	pPath, pQuery, _ := strings.Cut(pattern, "?")
	if prefix, ok := strings.CutSuffix(pPath, "*"); ok {
		if !strings.HasPrefix(path, prefix) {
			return false
		}
	} else if strings.TrimSuffix(pPath, "/") != strings.TrimSuffix(path, "/") && !(pPath == "/" && path == "") {
		return false
	}
	want, _ := url.ParseQuery(pQuery)
	for k, vs := range want {
		for _, v := range vs {
			if query.Get(k) != v {
				return false
			}
		}
	}
	return true
}

// ErrorCode is one entry of an app's errors.yaml (docs/docs-contract.md,
// "Error codes"): what a code it raises or reports means.
type ErrorCode struct {
	Code        string `yaml:"code" json:"code"`
	Title       string `yaml:"title" json:"title"`
	Explanation string `yaml:"explanation" json:"explanation,omitempty"`
	// Doc is the troubleshooting entry with the fix: page#anchor.
	Doc string `yaml:"doc" json:"doc,omitempty"`
}

var codeRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,79}$`)

// MaxErrorCodes is how many codes fog reads of one errors.yaml.
const MaxErrorCodes = 500

// ReadErrors reads an errors.yaml against the manual its doc links lead
// into, and says what is wrong with it. A code that can't be read is left
// out; one whose doc leads nowhere is kept, and said.
func ReadErrors(raw []byte, m *Manual) ([]ErrorCode, []string) {
	var doc struct {
		Errors []ErrorCode `yaml:"errors"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, []string{"errors.yaml can't be read: " + firstLine(err.Error())}
	}
	var out []ErrorCode
	var problems []string
	seen := map[string]bool{}
	for i, e := range doc.Errors {
		if i == MaxErrorCodes {
			problems = append(problems, "errors.yaml has more than the 500 codes fog reads")
			break
		}
		e.Code, e.Title, e.Doc = strings.TrimSpace(e.Code), strings.TrimSpace(e.Title), strings.TrimSpace(e.Doc)
		switch {
		case !codeRe.MatchString(e.Code):
			problems = append(problems, fmt.Sprintf("errors.yaml: %q isn't a code (lowercase letters, digits, '.', '_' and '-')", e.Code))
			continue
		case seen[e.Code]:
			problems = append(problems, "errors.yaml: "+e.Code+" is there twice")
			continue
		case e.Title == "":
			problems = append(problems, "errors.yaml: "+e.Code+" has no title")
		}
		seen[e.Code] = true
		if e.Doc == "" {
			problems = append(problems, "errors.yaml: "+e.Code+" names no troubleshooting entry (doc)")
		} else if m != nil {
			page, anchor, _ := strings.Cut(strings.TrimSuffix(e.Doc, ".md"), "#")
			page = strings.TrimSuffix(page, ".md")
			pg, ok := m.Page(page)
			switch {
			case !ok:
				problems = append(problems, "errors.yaml: "+e.Code+"'s doc "+e.Doc+" isn't a page of the manual")
			case anchor != "" && !hasHeading(pg.Body, anchor):
				problems = append(problems, "errors.yaml: "+e.Code+"'s doc "+e.Doc+" has no such heading")
			}
		}
		out = append(out, e)
	}
	return out, problems
}

func hasHeading(body, anchor string) bool {
	for _, h := range Headings(body) {
		if Anchor(h) == anchor {
			return true
		}
	}
	return false
}

// CodeFor is the code an issue's id carries: the longest code that is the
// id, or the start of it before a "-" or ".". An app keeps its issue ids
// stable by putting the code first (library-unreadable-movies).
func CodeFor(codes []ErrorCode, id string) (ErrorCode, bool) {
	best, found := ErrorCode{}, false
	for _, c := range codes {
		if id == c.Code || strings.HasPrefix(id, c.Code+"-") || strings.HasPrefix(id, c.Code+".") {
			if !found || len(c.Code) > len(best.Code) {
				best, found = c, true
			}
		}
	}
	return best, found
}
