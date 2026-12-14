package manual

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func page(fm, body string) *fstest.MapFile {
	return &fstest.MapFile{Data: []byte("---\n" + fm + "\n---\n" + body)}
}

func good() fstest.MapFS {
	return fstest.MapFS{
		"overview.md": page("title: Stream\nsummary: The player.\nroutes: [\"/\"]", "Plays things. See [a fix](troubleshooting.md#a-film-wont-start) and [how fog keeps them](fog-docs:fog/backup-contract.md#endpoints).\n"),
		"tasks/add-a-library.md": page("title: Add a library\nsummary: Point it at a folder.\naudience: admin\nroutes: [\"/settings?tab=libraries\", \"nope\"]",
			"# Add a library\n\n1. Open [Settings](/settings).\n2. Back to [the overview](../overview.md).\n"),
		"troubleshooting.md": page("title: Troubleshooting\nsummary: When things go wrong.",
			"## A film won't start\n\nThe transcoder isn't running. Restart it.\n\n## Playback stutters\n\nConverting live is slow.\n"),
		"concepts/how.md": page("title: How it plays\nsummary: The ladder.", "Direct first.\n"),
		".hidden/x.md":    page("title: x\nsummary: x", "x"),
		"notes.txt":       {Data: []byte("not a page")},
	}
}

func TestReadAnAppManual(t *testing.T) {
	m := Read(good(), true)
	if len(m.Problems) != 0 {
		t.Fatalf("problems: %v", m.Problems)
	}
	var paths []string
	for _, p := range m.Pages {
		paths = append(paths, p.Path)
	}
	if got := strings.Join(paths, ","); got != "overview,tasks/add-a-library,concepts/how,troubleshooting" {
		t.Errorf("order = %s", got)
	}
	task, _ := m.Page("tasks/add-a-library")
	if task.Audience != "admin" || len(task.Routes) != 1 || task.Routes[0] != "/settings?tab=libraries" {
		t.Errorf("task = %+v", task)
	}
	if strings.HasPrefix(task.Body, "# ") {
		t.Errorf("the title heading stays in the body: %q", task.Body)
	}
	if ov, _ := m.Page("overview"); ov.Audience != "member" {
		t.Errorf("default audience = %q", ov.Audience)
	}
}

func TestProblems(t *testing.T) {
	fsys := fstest.MapFS{
		"overview.md":   page("title: X\nsummary: "+strings.Repeat("y", 201)+"\naudience: everyone", "[gone](tasks/missing.md) [bad anchor](#nowhere)\n"),
		"tasks/a.md":    {Data: []byte("# A\n\nno front matter\n")},
		"tasks/b.md":    page("summary: s", "x"),
		"other/what.md": page("title: t\nsummary: s", "[ok](../overview.md)"),
	}
	m := Read(fsys, true)
	want := []string{
		"summary is longer than 200",
		`audience "everyone"`,
		"tasks/a.md has no front matter",
		"tasks/b.md has no title",
		"there is no troubleshooting.md",
		"links to tasks/missing.md, which isn't in the manual",
		"links to #nowhere, which has no such heading",
	}
	all := strings.Join(m.Problems, "\n")
	for _, w := range want {
		if !strings.Contains(all, w) {
			t.Errorf("missing problem %q in\n%s", w, all)
		}
	}
	if a, _ := m.Page("tasks/a"); a.Title != "A" {
		t.Errorf("a page without front matter still takes its heading as its title: %q", a.Title)
	}
}

func TestFogDocsTakeTitleAndSummaryFromTheText(t *testing.T) {
	fsys := fstest.MapFS{"issues-contract.md": {Data: []byte("# fog-issues/1\n\n```\ncode\n```\n\nAn app says what is wrong with it,\nand fog files it.\n\nMore.\n")}}
	m := Read(fsys, false)
	if len(m.Problems) != 0 || len(m.Pages) != 1 {
		t.Fatalf("%+v", m)
	}
	p := m.Pages[0]
	if p.Title != "fog-issues/1" || p.Summary != "An app says what is wrong with it, and fog files it." {
		t.Errorf("%q / %q", p.Title, p.Summary)
	}
}

func TestSymlinksAreNotFollowed(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(t.TempDir(), "secret.md")
	os.WriteFile(secret, []byte("---\ntitle: secret\nsummary: s\n---\nhost file\n"), 0o600)
	os.Symlink(secret, filepath.Join(dir, "overview.md"))
	os.Mkdir(filepath.Join(dir, "tasks"), 0o755)
	os.Symlink(filepath.Dir(secret), filepath.Join(dir, "tasks", "linked"))
	m := Read(os.DirFS(dir), true)
	if len(m.Pages) != 0 {
		t.Errorf("read through a symlink: %+v", m.Pages)
	}
}

func TestLongPagesAreTruncated(t *testing.T) {
	big := strings.Repeat("word ", MaxPageBytes/5+10)
	m := Read(fstest.MapFS{"overview.md": page("title: t\nsummary: s", big)}, true)
	if !m.Pages[0].Truncated || len(m.Pages[0].Body) > MaxPageBytes {
		t.Errorf("truncated %v, %d bytes", m.Pages[0].Truncated, len(m.Pages[0].Body))
	}
}

func TestAnchor(t *testing.T) {
	for in, want := range map[string]string{
		"A film won't start":                 "a-film-wont-start",
		"A TV’s code doesn't work":           "a-tvs-code-doesnt-work",
		"  Plays: **fast**, or slow?  ":      "plays-fast-or-slow",
		"Settings › Libraries":               "settings-libraries",
		"`GET /fog/issues`":                  "get-fog-issues",
		"There's no telescope beside search": "theres-no-telescope-beside-search",
	} {
		if got := Anchor(in); got != want {
			t.Errorf("Anchor(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSearchFindsTheSection(t *testing.T) {
	var ix Index
	ix.Add("stream", Read(good(), true))
	ix.Add("fog", Read(fstest.MapFS{"backup-contract.md": {Data: []byte("# fog-backup/2\n\nDelegated backups.\n")}}, false))

	hits := ix.Search("stutter", nil, 10)
	if len(hits) == 0 || hits[0].Path != "troubleshooting" || hits[0].Anchor != "playback-stutters" {
		t.Fatalf("hits = %+v", hits)
	}
	if hits[0].Snippet != "Converting live is slow." {
		t.Errorf("snippet = %q", hits[0].Snippet)
	}
	if got := ix.Search("film transcoder", nil, 10); len(got) != 1 || got[0].Anchor != "a-film-wont-start" {
		t.Errorf("every word has to match: %+v", got)
	}
	if got := ix.Search("library", func(s string) bool { return s == "fog" }, 10); len(got) != 0 {
		t.Errorf("a source left out is never searched: %+v", got)
	}
	if got := ix.Search("backups", nil, 10); len(got) != 1 || got[0].Source != "fog" {
		t.Errorf("fog's own pages are searched: %+v", got)
	}
	if got := ix.Search("the", nil, 10); len(got) != 0 {
		t.Errorf("a query of nothing but common words finds nothing: %+v", got)
	}
}

func TestTableRowsReadAsSentences(t *testing.T) {
	var ix Index
	ix.Add("x", Read(fstest.MapFS{"env.md": {Data: []byte("# Environment\n\n| Variable | From |\n|---|---|\n| `DATABASE_PASSWORD` | Fog, for its database |\n")}}, false))
	hits := ix.Search("database_password", nil, 1)
	if len(hits) != 1 || hits[0].Snippet != "DATABASE_PASSWORD: Fog, for its database" {
		t.Fatalf("%+v", hits)
	}
}

func TestForRoute(t *testing.T) {
	m := Manual{Pages: []Page{
		{Path: "overview", Routes: []string{"/"}},
		{Path: "tasks/add-a-library", Routes: []string{"/settings?tab=libraries"}},
		{Path: "concepts/how", Routes: []string{"/playback", "/settings?tab=transcoders"}},
		{Path: "tasks/youtube", Routes: []string{"/channel/*", "/settings?tab=youtube"}},
		{Path: "troubleshooting", Routes: []string{"/playback/sessions"}},
	}}
	for route, want := range map[string]string{
		"/settings?tab=libraries":     "tasks/add-a-library",
		"/settings?x=1&tab=libraries": "tasks/add-a-library",
		"/settings":                   "overview",
		"/settings?tab=jobs":          "overview",
		"/channel/abc/videos":         "tasks/youtube",
		"/channel":                    "overview",
		"/playback":                   "concepts/how",
		"/playback/":                  "concepts/how",
		"/playback/sessions":          "troubleshooting",
		"/":                           "overview",
		"/somewhere/else":             "overview",
	} {
		if got, _ := m.ForRoute(route); got.Path != want {
			t.Errorf("ForRoute(%q) = %q, want %q", route, got.Path, want)
		}
	}
	if _, ok := (&Manual{}).ForRoute("/"); ok {
		t.Error("a manual without an overview has nothing for an unknown screen")
	}
}

func TestReadErrors(t *testing.T) {
	m := Read(good(), true)
	raw := []byte(`errors:
  - code: transcoder-down
    title: The transcoder isn't running
    explanation: Nothing that converts can start.
    doc: troubleshooting#a-film-wont-start
  - code: library-unreadable
    title: A library's folder can't be read
    doc: troubleshooting#nowhere
  - code: Bad Code
    title: x
  - code: transcoder-down
    title: again
  - code: no-doc
    title: Nothing to read
  - code: lost
    title: Lost
    doc: missing.md#x
`)
	codes, problems := ReadErrors(raw, &m)
	if len(codes) != 4 || codes[0].Code != "transcoder-down" || codes[0].Explanation == "" {
		t.Fatalf("codes: %+v", codes)
	}
	all := strings.Join(problems, "\n")
	for _, want := range []string{
		"library-unreadable's doc troubleshooting#nowhere has no such heading",
		`"Bad Code" isn't a code`,
		"transcoder-down is there twice",
		"no-doc names no troubleshooting entry",
		"lost's doc missing.md#x isn't a page",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("missing problem %q in\n%s", want, all)
		}
	}
	if strings.Contains(all, "transcoder-down's doc") {
		t.Errorf("a good doc was flagged:\n%s", all)
	}
	if _, problems := ReadErrors([]byte("errors: [unclosed"), &m); len(problems) != 1 {
		t.Errorf("unreadable: %v", problems)
	}
}

func TestCodeFor(t *testing.T) {
	codes := []ErrorCode{{Code: "library"}, {Code: "library-unreadable"}, {Code: "scan.failed"}}
	for id, want := range map[string]string{
		"library-unreadable":        "library-unreadable",
		"library-unreadable-movies": "library-unreadable",
		"library-missing":           "library",
		"scan.failed.tv":            "scan.failed",
		"libraryx":                  "",
		"scan":                      "",
	} {
		got, ok := CodeFor(codes, id)
		if (want == "") == ok || got.Code != want {
			t.Errorf("CodeFor(%q) = %q %v, want %q", id, got.Code, ok, want)
		}
	}
}

func TestASectionNamedForTheQueryLeads(t *testing.T) {
	var ix Index
	ix.Add("docs", Read(fstest.MapFS{"contract.md": {Data: []byte("# Contract\n\n## Error codes\n\nlibrary-unreadable library-unreadable library-unreadable library-unreadable\n")}}, false))
	ix.Add("stream", Read(fstest.MapFS{"errors.md": {Data: []byte("# Errors\n\n## library-unreadable\n\nA folder can't be read.\n")}}, false))
	if hits := ix.Search("library-unreadable", nil, 5); len(hits) < 2 || hits[0].Source != "stream" {
		t.Errorf("%+v", hits)
	}
}

func TestGrade(t *testing.T) {
	m := Read(good(), true)
	if g := Assess(GradeInput{Manual: &m}); g.Level != LevelGold || len(g.Findings) != 0 {
		t.Errorf("a good manual: %+v", g)
	}
	if g := Assess(GradeInput{}); g.Level != LevelNone {
		t.Errorf("no manual: %+v", g)
	}

	// A task without routes, an API document that isn't one: silver's.
	fsys := good()
	fsys["tasks/no-routes.md"] = page("title: T\nsummary: S", "x\n")
	m = Read(fsys, true)
	g := Assess(GradeInput{Manual: &m, OpenAPI: []byte("info: {}\n")})
	if g.Level != LevelBronze || len(g.Findings) != 2 {
		t.Errorf("silver's findings: %+v", g)
	}

	// The writing rules: gold's. Code is left alone.
	fsys = good()
	fsys["concepts/how.md"] = page("title: How\nsummary: S", "Please wait! It finished successfully.\n\n**Note:** this.\n\n`please!` and\n\n```\nsuccessfully!\n```\n")
	m = Read(fsys, true)
	g = Assess(GradeInput{Manual: &m})
	if g.Level != LevelSilver || len(g.Findings) != 4 {
		t.Errorf("gold's findings: %+v", g)
	}

	// A bronze problem holds it at none, whatever else.
	fsys = good()
	delete(fsys, "troubleshooting.md")
	m = Read(fsys, true)
	if g := Assess(GradeInput{Manual: &m, ErrorsMissing: true}); g.Level != LevelNone {
		t.Errorf("bronze's: %+v", g)
	}

	// Troubleshooting grouped in a folder is as good as one page; a page of
	// it with no entry is silver's.
	fsys = good()
	delete(fsys, "troubleshooting.md")
	fsys["troubleshooting/mail.md"] = page("title: Mail\nsummary: S", "## Mail is late\n\nWait.\n\n## A film won't start\n\nRestart.\n")
	fsys["overview.md"] = page("title: O\nsummary: S", "[the fix](troubleshooting/mail.md#a-film-wont-start)\n")
	fsys["troubleshooting/empty.md"] = page("title: Empty\nsummary: S", "Nothing.\n")
	m = Read(fsys, true)
	g = Assess(GradeInput{Manual: &m})
	if g.Level != LevelBronze || len(g.Findings) != 1 || !strings.Contains(g.Findings[0].Text, "troubleshooting/empty.md has no entries") {
		t.Errorf("troubleshooting/: %+v", g)
	}
	if !AtLeast(LevelGold, LevelSilver) || AtLeast(LevelBronze, LevelSilver) {
		t.Error("AtLeast")
	}
}
