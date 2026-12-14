// Package fogcli is the fog command (cmd/fog): a fog server driven from a
// terminal or a CI job, without its web UI (docs/admin-contract.md). A
// directory of the manifests fog itself exports is compared with the server
// (diff) and applied to it (apply). It speaks only /admin/v1, with an admin
// token, and passes manifests through as it read them — it knows the shape
// of a request, not of a spec — so one build of it works with any fog that
// answers fog-admin/1.
package fogcli

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"gitea.lan/matthew/fog/internal/config"
	"gitea.lan/matthew/fog/internal/manual"
	"gopkg.in/yaml.v3"
)

const usage = `fog drives a fog server without its web UI.

usage:
  fog status                    the server, its apps, and what has drifted
  fog export [-o DIR] [APP…]    write the server's apps and settings as files
  fog diff   [-f DIR]           what apply would change; exits 2 if anything
  fog apply  [-f DIR]           make the server match the files
  fog delete [--data] APP       delete one app, with --data its data too
  fog setup                     first-run setup of a new server
  fog docker [install]          whether the server has Docker; install it
  fog docs [APP [PAGE[#PART]]]  the manuals: every one, an app's pages, a page
  fog docs -q WORDS [APP]       search the manuals
  fog explain APP/CODE          what an app's error code means, and the fix
  fog docs-check [-min L] [DIR] grade the manual in an app's repo (no server)
  fog version

The server and the credential come from the environment:
  FOG_URL     where the server answers, e.g. https://fog.home.example
  FOG_TOKEN   an admin token (Settings › Command line, or "fogd token create")

A directory holds what "export" writes:
  apps/NAME.fog.yaml   one app's manifest
  settings.yaml        the server's settings
Secrets are never in it. apply reads them from --secrets-file, one
APP.NAME=value a line, or from FOG_SECRET_<APP>_<NAME> in the environment.

Run "fog COMMAND -h" for a command's flags.
`

// The exit codes. ExitChanges is diff's: there is something to apply. A
// command line fog can't read answers it too.
const (
	ExitOK      = 0
	ExitFailed  = 1
	ExitChanges = 2
)

// Env is where a run of the command reads and writes.
type Env struct {
	Stdout, Stderr io.Writer
	Getenv         func(string) string
	// PollEvery is how often apply --wait asks after a deploy; two seconds
	// when left zero.
	PollEvery time.Duration
}

type env struct {
	stdout, stderr io.Writer
	getenv         func(string) string
	pollEvery      time.Duration
}

// Run runs the command with args (less the program's name) and answers its
// exit code.
func Run(args []string, in Env) int {
	e := env{stdout: in.Stdout, stderr: in.Stderr, getenv: in.Getenv, pollEvery: in.PollEvery}
	if e.pollEvery == 0 {
		e.pollEvery = 2 * time.Second
	}
	if len(args) == 0 {
		fmt.Fprint(e.stderr, usage)
		return ExitChanges
	}
	cmd, rest := args[0], args[1:]
	var err error
	code := ExitOK
	switch cmd {
	case "status":
		err = e.status(rest)
	case "export":
		err = e.export(rest)
	case "diff":
		code, err = e.apply(rest, true)
	case "apply":
		code, err = e.apply(rest, false)
	case "delete":
		err = e.delete(rest)
	case "setup":
		err = e.setup(rest)
	case "docker":
		err = e.docker(rest)
	case "docs":
		err = e.docs(rest)
	case "explain":
		err = e.explain(rest)
	case "docs-check":
		code, err = e.docsCheck(rest)
	case "version", "--version", "-v":
		fmt.Fprintln(e.stdout, "fog", config.Version)
	case "help", "--help", "-h":
		fmt.Fprint(e.stdout, usage)
	default:
		fmt.Fprintf(e.stderr, "fog: unknown command %q\n\n%s", cmd, usage)
		return ExitChanges
	}
	if errors.Is(err, flag.ErrHelp) {
		return ExitOK
	}
	if err != nil {
		fmt.Fprintln(e.stderr, "fog:", err)
		return ExitFailed
	}
	return code
}

func (e env) flags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet("fog "+name, flag.ContinueOnError)
	fs.SetOutput(e.stderr)
	return fs
}

// ---- the server ----

type client struct {
	base  string
	token string
	http  *http.Client
}

// apiError is a refusal the server put into words.
type apiError struct {
	Status int
	Msg    string
}

func (a *apiError) Error() string { return a.Msg }

func (e env) client() (*client, error) {
	base := strings.TrimRight(e.getenv("FOG_URL"), "/")
	if base == "" {
		return nil, errors.New("FOG_URL is not set: where the server answers, e.g. https://fog.home.example")
	}
	if u, err := url.Parse(base); err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("FOG_URL %q is not an http(s) address", base)
	}
	token := strings.TrimSpace(e.getenv("FOG_TOKEN"))
	if token == "" {
		return nil, errors.New(`FOG_TOKEN is not set: an admin token, from Settings › Tokens or "fogd token create" on the server`)
	}
	return &client{base: base, token: token, http: &http.Client{Timeout: 2 * time.Minute}}, nil
}

// call sends body as JSON and decodes the answer into out. The response is
// returned for its headers; its body is already read.
func (c *client) call(method, path string, body, out any) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.base+path, rd)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("reaching %s: %w", c.base, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		var msg struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &msg) != nil || msg.Error == "" {
			msg.Error = fmt.Sprintf("%s %s answered %s", method, path, resp.Status)
			if resp.StatusCode == http.StatusNotFound {
				msg.Error += ": is this a fog that answers fog-admin/1?"
			}
		}
		return resp, &apiError{resp.StatusCode, msg.Error}
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return resp, fmt.Errorf("%s %s: an answer that isn't JSON", method, path)
		}
	}
	return resp, nil
}

// safe renders a server's string for the terminal without its control
// characters: an app's name or a deploy log is not this program's own.
func safe(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || (unicode.IsGraphic(r) && !unicode.IsControl(r)) {
			return r
		}
		return '?'
	}, s)
}

type change struct {
	Section string `json:"section"`
	Item    string `json:"item"`
	What    string `json:"what"`
}

type appView struct {
	Name        string `json:"name"`
	State       string `json:"state"`
	Healthy     *bool  `json:"healthy"`
	Rev         int64  `json:"rev"`
	DeployedRev int64  `json:"deployedRev"`
	Deploying   bool   `json:"deploying"`
	Declared    bool   `json:"declared"`
	Drifted     bool   `json:"drifted"`
}

type appDetail struct {
	appView
	Spec map[string]any `json:"spec"`
}

type applyResult struct {
	Created         bool     `json:"created"`
	Changed         bool     `json:"changed"`
	Changes         []change `json:"changes"`
	SecretsChanged  []string `json:"secretsChanged"`
	Problem         string   `json:"problem"`
	Deploying       bool     `json:"deploying"`
	Waiting         string   `json:"waiting"`
	DeployPublicKey string   `json:"deployPublicKey"`
}

type deployStatus struct {
	Current struct {
		Running bool `json:"running"`
	} `json:"current"`
	Last *struct {
		FinishedAt string `json:"finishedAt"`
		LogTail    string `json:"logTail"`
		Status     string `json:"status"`
		Diagnosis  *struct {
			Title string `json:"title"`
			Fix   string `json:"fix"`
		} `json:"diagnosis"`
	} `json:"last"`
}

type appList struct {
	Apps []appView `json:"apps"`
}

// serverInfo is GET /admin/v1.
type serverInfo struct {
	Contract string `json:"contract"`
	Version  string `json:"version"`
	Server   string `json:"server"`
	Token    struct {
		Name  string `json:"name"`
		Scope string `json:"scope"`
	} `json:"token"`
	// Docker is absent from a server older than the field, which is taken
	// as having it: the deploy says otherwise if not.
	Docker *bool `json:"docker"`
}

func (i serverInfo) hasDocker() bool { return i.Docker == nil || *i.Docker }

func (c *client) info() (serverInfo, error) {
	var info serverInfo
	_, err := c.call("GET", "/admin/v1", nil, &info)
	return info, err
}

const noDocker = `Docker isn't running on the server, so nothing can deploy: "fog docker install" installs it`

// ---- docs ----

type docsPageSummary struct {
	Path    string `json:"path"`
	Title   string `json:"title"`
	Summary string `json:"summary"`
}

type docsSource struct {
	Source   string            `json:"source"`
	Title    string            `json:"title"`
	Commit   string            `json:"commit"`
	Authored bool              `json:"authored"`
	Pages    []docsPageSummary `json:"pages"`
	Problems []string          `json:"problems"`
}

type docsHit struct {
	Source  string `json:"source"`
	Path    string `json:"path"`
	Title   string `json:"title"`
	Heading string `json:"heading"`
	Anchor  string `json:"anchor"`
	Snippet string `json:"snippet"`
}

// docs reads the manuals (docs/docs-contract.md): fog's own pages and every
// app's, with the reference fog writes for each, as the operator reads
// them.
func (e env) docs(args []string) error {
	fs := e.flags("docs")
	q := fs.String("q", "", "search for these words")
	fs.Usage = func() {
		fmt.Fprint(e.stderr, `usage:
  fog docs                     every manual, and its pages
  fog docs APP                 one manual's pages (fog for fog's own)
  fog docs APP PAGE            a page, as markdown (troubleshooting, reference/environment)
  fog docs APP PAGE#PART       one part of it, by its anchor
  fog docs -q WORDS [APP]      search every manual, or one
`)
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, err := e.client()
	if err != nil {
		return err
	}
	rest := fs.Args()
	if *q != "" {
		return e.docsSearch(c, *q, rest)
	}
	switch len(rest) {
	case 0:
		var idx struct {
			Sources []docsSource `json:"sources"`
		}
		if _, err := c.call("GET", "/admin/v1/docs", nil, &idx); err != nil {
			return err
		}
		for _, s := range idx.Sources {
			what := "its manual and fog's reference"
			switch {
			case s.Source == "fog":
				what = "fog's own pages"
			case !s.Authored:
				what = "fog's reference"
			}
			fmt.Fprintf(e.stdout, "%-14s %3d pages  %s\n", safe(s.Source), len(s.Pages), what)
		}
		fmt.Fprintln(e.stdout, "\nfog docs APP lists an app's pages.")
		return nil
	case 1:
		var idx struct {
			Sources []docsSource `json:"sources"`
		}
		if _, err := c.call("GET", "/admin/v1/docs", nil, &idx); err != nil {
			return err
		}
		for _, s := range idx.Sources {
			if s.Source != rest[0] {
				continue
			}
			fmt.Fprintf(e.stdout, "%s, read from %s\n\n", safe(s.Title), safe(shortSHA(s.Commit)))
			for _, p := range s.Pages {
				fmt.Fprintf(e.stdout, "  %-32s %s\n", safe(p.Path), safe(p.Summary))
			}
			for _, p := range s.Problems {
				fmt.Fprintf(e.stdout, "\n! %s", safe(p))
			}
			if len(s.Problems) > 0 {
				fmt.Fprintln(e.stdout)
			}
			return nil
		}
		return fmt.Errorf("there is no manual called %q: fog docs lists them", rest[0])
	case 2:
		page, part, _ := strings.Cut(rest[1], "#")
		var out struct {
			Source docsSource `json:"source"`
			Page   struct {
				Path    string `json:"path"`
				Title   string `json:"title"`
				Summary string `json:"summary"`
				Body    string `json:"body"`
			} `json:"page"`
		}
		escaped := make([]string, 0, 4)
		for _, seg := range strings.Split(strings.Trim(page, "/"), "/") {
			escaped = append(escaped, url.PathEscape(seg))
		}
		path := "/admin/v1/docs/" + url.PathEscape(rest[0]) + "/" + strings.Join(escaped, "/")
		if _, err := c.call("GET", path, nil, &out); err != nil {
			return err
		}
		body := out.Page.Body
		if part != "" {
			if body = docsPart(body, part); body == "" {
				return fmt.Errorf("%s has no part %q", out.Page.Path, part)
			}
		} else {
			body = fmt.Sprintf("# %s\n\n%s\n\n%s", out.Page.Title, out.Page.Summary, body)
		}
		fmt.Fprint(e.stdout, safe(body))
		fmt.Fprintf(e.stderr, "\n(%s, read from %s)\n", safe(out.Source.Title), safe(shortSHA(out.Source.Commit)))
		return nil
	}
	fs.Usage()
	return flag.ErrHelp
}

func (e env) docsSearch(c *client, q string, rest []string) error {
	v := url.Values{"q": {q}}
	if len(rest) > 0 {
		v.Set("source", rest[0])
	}
	var out struct {
		Hits []docsHit `json:"hits"`
	}
	if _, err := c.call("GET", "/admin/v1/docs/search?"+v.Encode(), nil, &out); err != nil {
		return err
	}
	if len(out.Hits) == 0 {
		fmt.Fprintln(e.stdout, "Nothing matches every word. Try fewer.")
		return nil
	}
	for _, h := range out.Hits {
		where := h.Source + " " + h.Path
		title := h.Title
		if h.Anchor != "" {
			where += "#" + h.Anchor
			title += " › " + h.Heading
		}
		fmt.Fprintf(e.stdout, "%s\n  %s\n  %s\n\n", safe(title), safe(h.Snippet), safe("fog docs "+where))
	}
	return nil
}

// docsCheck grades the manual in an app's repo as fog does (fog-docs/1,
// "How good a manual is"), for the app's own CI: it needs no server. It
// fails when the manual is under -min.
func (e env) docsCheck(args []string) (int, error) {
	fs := e.flags("docs-check")
	min := fs.String("min", manual.LevelBronze, "the least grade that passes: bronze, silver or gold")
	fs.Usage = func() {
		fmt.Fprint(e.stderr, `usage: fog docs-check [-min bronze|silver|gold] [DIR]

Grades the manual of the app whose repo is DIR (the current directory when
left out), as fog grades it beside the manual, and fails under -min.
`)
	}
	if err := fs.Parse(args); err != nil {
		return ExitFailed, err
	}
	if !slices.Contains(manual.Levels[1:], *min) {
		return ExitFailed, fmt.Errorf("-min is bronze, silver or gold, not %q", *min)
	}
	dir := "."
	if fs.NArg() > 0 {
		dir = fs.Arg(0)
	}
	var fy struct {
		Docs struct {
			Contract string `yaml:"contract"`
			Dir      string `yaml:"dir"`
			OpenAPI  string `yaml:"openapi"`
			Errors   string `yaml:"errors"`
		} `yaml:"docs"`
	}
	raw, err := os.ReadFile(filepath.Join(dir, "fog.yaml"))
	if errors.Is(err, os.ErrNotExist) {
		raw, err = os.ReadFile(filepath.Join(dir, ".fog.yaml"))
	}
	if err != nil {
		return ExitFailed, fmt.Errorf("%s has no fog.yaml to say where its manual is", dir)
	}
	if err := yaml.Unmarshal(raw, &fy); err != nil {
		return ExitFailed, fmt.Errorf("fog.yaml can't be read: %v", err)
	}
	if strings.TrimSpace(fy.Docs.Contract) != "fog-docs/1" {
		return ExitFailed, errors.New("fog.yaml declares no manual: a docs block with contract: fog-docs/1")
	}
	mdir := strings.TrimSpace(fy.Docs.Dir)
	if mdir == "" {
		mdir = "manual"
	}
	in := manual.GradeInput{}
	if info, err := os.Stat(filepath.Join(dir, mdir)); err == nil && info.IsDir() {
		m := manual.Read(os.DirFS(filepath.Join(dir, mdir)), true)
		in.Manual = &m
	}
	if f := fy.Docs.Errors; f != "" {
		if raw, err := os.ReadFile(filepath.Join(dir, f)); err != nil {
			in.ErrorsMissing = true
		} else {
			_, in.ErrorProblems = manual.ReadErrors(raw, in.Manual)
		}
	}
	if f := fy.Docs.OpenAPI; f != "" {
		if raw, err := os.ReadFile(filepath.Join(dir, f)); err != nil {
			in.OpenAPIMissing = true
		} else {
			in.OpenAPI = raw
		}
	}
	g := manual.Assess(in)
	pages := 0
	if in.Manual != nil {
		pages = len(in.Manual.Pages)
	}
	fmt.Fprintf(e.stdout, "%s: %s, %d pages\n", mdir, g.Level, pages)
	for _, f := range g.Findings {
		fmt.Fprintf(e.stdout, "  %-6s %s\n", f.Level, safe(f.Text))
	}
	if !manual.AtLeast(g.Level, *min) {
		fmt.Fprintf(e.stderr, "fog: the manual is %s, under %s\n", g.Level, *min)
		return ExitFailed, nil
	}
	return ExitOK, nil
}

// explain says what an app's error code means (docs/docs-contract.md,
// "Error codes"): its section of the app's reference/errors, as an Inbox
// issue or a log names it (app/code, or an issue's id, which starts with
// the code).
func (e env) explain(args []string) error {
	fs := e.flags("explain")
	fs.Usage = func() {
		fmt.Fprint(e.stderr, "usage: fog explain APP/CODE\n\nWhat an app's error code means, and where the fix is.\n")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 || !strings.Contains(fs.Arg(0), "/") {
		fs.Usage()
		return flag.ErrHelp
	}
	app, code, _ := strings.Cut(fs.Arg(0), "/")
	c, err := e.client()
	if err != nil {
		return err
	}
	var out struct {
		Page struct {
			Body string `json:"body"`
		} `json:"page"`
	}
	if _, err := c.call("GET", "/admin/v1/docs/"+url.PathEscape(app)+"/reference/errors", nil, &out); err != nil {
		var ae *apiError
		if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
			return fmt.Errorf("%s has no error codes in its manual", app)
		}
		return err
	}
	// The code itself, or the longest code an issue's id starts with.
	best := ""
	for _, line := range strings.Split(out.Page.Body, "\n") {
		if h, ok := strings.CutPrefix(line, "## "); ok {
			h = strings.TrimSpace(h)
			if (code == h || strings.HasPrefix(code, h+"-") || strings.HasPrefix(code, h+".")) && len(h) > len(best) {
				best = h
			}
		}
	}
	if best == "" {
		return fmt.Errorf("%s has no code %q: fog docs %s reference/errors lists them", app, code, app)
	}
	part := docsPart(out.Page.Body, docsAnchor(best))
	// A link to the fix reads as the command that shows it.
	part = strings.NewReplacer("](../", "](fog docs "+app+" ", ".md#", "#", ".md)", ")").Replace(part)
	fmt.Fprint(e.stdout, safe(part))
	return nil
}

// docsPart is the part of a page under the "##" heading with that anchor.
func docsPart(body, anchor string) string {
	var b strings.Builder
	in := false
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "## ") {
			if in {
				break
			}
			in = docsAnchor(line[3:]) == anchor
		}
		if in {
			b.WriteString(line + "\n")
		}
	}
	return b.String()
}

// docsAnchor is a heading's anchor, as docs/docs-contract.md defines it.
func docsAnchor(h string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(h) {
		switch {
		case r == '\'' || r == '’' || r == '*' || r == '`':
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

func shortSHA(c string) string {
	if len(c) > 12 {
		return c[:12]
	}
	return c
}

// ---- docker ----

type dockerStatus struct {
	Available bool `json:"available"`
	Install   struct {
		Supported bool     `json:"supported"`
		Running   bool     `json:"running"`
		Done      bool     `json:"done"`
		Error     string   `json:"error"`
		Lines     []string `json:"lines"`
	} `json:"install"`
}

// docker says whether the server has Docker, and with "install" has fog
// install it as the wizard would, following the install to its end.
func (e env) docker(args []string) error {
	fs := e.flags("docker")
	timeout := fs.Duration("timeout", 30*time.Minute, "how long install waits")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 1 || (fs.NArg() == 1 && fs.Arg(0) != "install") {
		return errors.New(`usage: fog docker [install]`)
	}
	c, err := e.client()
	if err != nil {
		return err
	}
	var st dockerStatus
	if _, err := c.call("GET", "/admin/v1/docker", nil, &st); err != nil {
		return err
	}
	if st.Available {
		fmt.Fprintln(e.stdout, "Docker is running.")
		return nil
	}
	if fs.NArg() == 0 {
		if st.Install.Running {
			fmt.Fprintln(e.stdout, "Docker is being installed.")
			return nil
		}
		return errors.New(noDocker)
	}
	shown := 0
	if !st.Install.Running {
		if _, err := c.call("POST", "/admin/v1/docker/install", nil, nil); err != nil {
			return err
		}
	} else {
		// Someone else's install: follow it from where it is.
		shown = len(st.Install.Lines)
	}
	deadline := time.Now().Add(*timeout)
	for {
		if _, err := c.call("GET", "/admin/v1/docker", nil, &st); err != nil {
			return err
		}
		for ; shown < len(st.Install.Lines); shown++ {
			fmt.Fprintln(e.stdout, " ", safe(st.Install.Lines[shown]))
		}
		switch {
		case st.Install.Done && st.Install.Error != "":
			return errors.New("installing Docker failed: " + st.Install.Error)
		case st.Install.Done && st.Available:
			fmt.Fprintln(e.stdout, "Docker is running.")
			return nil
		case st.Install.Done:
			return errors.New("the install finished, but Docker isn't answering")
		case time.Now().After(deadline):
			return errors.New("still installing when --timeout ran out")
		}
		time.Sleep(e.pollEvery)
	}
}

// ---- status ----

func (e env) status(args []string) error {
	fs := e.flags("status")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, err := e.client()
	if err != nil {
		return err
	}
	info, err := c.info()
	if err != nil {
		return err
	}
	var list appList
	if _, err := c.call("GET", "/admin/v1/apps", nil, &list); err != nil {
		return err
	}
	name := info.Server
	if name == "" {
		name = c.base
	}
	fmt.Fprintf(e.stdout, "%s: fog %s (%s), as %s (%s)\n", safe(name), safe(info.Version), safe(info.Contract), safe(info.Token.Name), safe(info.Token.Scope))
	if !info.hasDocker() {
		fmt.Fprintf(e.stdout, "  %s\n", noDocker)
	}
	for _, a := range list.Apps {
		notes := []string{safe(a.State)}
		if a.Healthy != nil && !*a.Healthy {
			notes = append(notes, "unhealthy")
		}
		switch {
		case a.Deploying:
			notes = append(notes, "deploying")
		case a.DeployedRev == 0:
			notes = append(notes, "never deployed")
		case a.DeployedRev != a.Rev:
			notes = append(notes, "newest revision not deployed")
		}
		switch {
		case !a.Declared:
			notes = append(notes, "not declared")
		case a.Drifted:
			notes = append(notes, "drifted")
		}
		fmt.Fprintf(e.stdout, "  %-24s %s\n", safe(a.Name), strings.Join(notes, ", "))
	}
	return nil
}

// ---- the directory ----

const manifestSuffix = ".fog.yaml"

type appFile struct {
	Name string
	Spec map[string]any
}

// appsDir is where a directory keeps its manifests: its apps/ when it has
// one, itself when it doesn't.
func appsDir(dir string) string {
	if st, err := os.Stat(filepath.Join(dir, "apps")); err == nil && st.IsDir() {
		return filepath.Join(dir, "apps")
	}
	return dir
}

// readApps reads every manifest in dir, by app name. A manifest is named
// for its app, as fog exports it; one that says another name is refused,
// since applying it would be a guess at which was meant.
func readApps(dir string) ([]appFile, error) {
	paths, err := filepath.Glob(filepath.Join(appsDir(dir), "*"+manifestSuffix))
	if err != nil {
		return nil, err
	}
	sort.Strings(paths)
	var out []appFile
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		var doc struct {
			Name string         `yaml:"name"`
			Spec map[string]any `yaml:"spec"`
		}
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		name := strings.TrimSuffix(filepath.Base(p), manifestSuffix)
		if doc.Name != "" && doc.Name != name {
			return nil, fmt.Errorf("%s is the manifest of %q: name the file %s%s", p, doc.Name, doc.Name, manifestSuffix)
		}
		if len(doc.Spec) == 0 {
			return nil, fmt.Errorf("%s has no spec", p)
		}
		out = append(out, appFile{Name: name, Spec: doc.Spec})
	}
	return out, nil
}

// readSettings reads dir's settings.yaml: nil when there is none.
func readSettings(dir string) (map[string]string, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "settings.yaml"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	if err := yaml.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("settings.yaml: %w", err)
	}
	return out, nil
}

// secretSource finds the values of an app's secrets outside the directory.
type secretSource struct {
	file   map[string]string
	getenv func(string) string
}

func readSecrets(path string, getenv func(string) string) (secretSource, error) {
	s := secretSource{file: map[string]string{}, getenv: getenv}
	if path == "" {
		return s, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return s, err
	}
	for i, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || !strings.Contains(k, ".") {
			return s, fmt.Errorf("%s:%d: want APP.NAME=value", path, i+1)
		}
		s.file[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return s, nil
}

// envName is the variable a secret is read from: FOG_SECRET_<APP>_<NAME>,
// the app's name in capitals with its dashes as underscores.
func envName(app, name string) string {
	return "FOG_SECRET_" + strings.ToUpper(strings.ReplaceAll(app, "-", "_")) + "_" + name
}

// forApp are the values found for the secrets the app's spec names. One
// with no value anywhere is left out, and keeps the value the server has.
func (s secretSource) forApp(a appFile) map[string]string {
	out := map[string]string{}
	names, _ := a.Spec["secrets"].([]any)
	for _, n := range names {
		name, _ := n.(string)
		if v, ok := s.file[a.Name+"."+name]; ok {
			out[name] = v
		} else if v := s.getenv(envName(a.Name, name)); v != "" {
			out[name] = v
		}
	}
	return out
}

// acknowledgeOf lifts what a manifest acknowledges out of its spec, into
// the form an apply states it in. Fog never takes these from a manifest: it
// takes them from the request, which is the operator saying so
// (--acknowledge).
func acknowledgeOf(spec map[string]any) map[string]any {
	out := map[string]any{}
	for from, to := range map[string]string{
		"acknowledgeHostAccess": "hostAccess",
		"acknowledgeRawSockets": "rawSockets",
		"acknowledgeLanAccess":  "lanAccess",
		"acknowledgeDevices":    "devices",
	} {
		if v, ok := spec[from]; ok {
			out[to] = v
		}
	}
	return out
}

// ---- diff and apply ----

func (e env) apply(args []string, dryRun bool) (int, error) {
	name := "apply"
	if dryRun {
		name = "diff"
	}
	fs := e.flags(name)
	dir := fs.String("f", ".", "the directory of manifests and settings")
	secretsFile := fs.String("secrets-file", "", "a file of APP.NAME=value lines")
	acknowledge := fs.Bool("acknowledge", false, "grant what the manifests acknowledge: host paths, raw sockets, LAN addresses, devices")
	prune := fs.Bool("prune", false, "delete apps that were applied before and have no manifest now (never their data)")
	wait, noDeploy, timeout := new(bool), new(bool), new(time.Duration)
	if !dryRun {
		fs.BoolVar(wait, "wait", false, "wait for every deploy, and fail if one fails")
		fs.BoolVar(noDeploy, "no-deploy", false, "save the changes without deploying them")
		fs.DurationVar(timeout, "timeout", 30*time.Minute, "how long --wait waits for all deploys")
	}
	if err := fs.Parse(args); err != nil {
		return ExitFailed, err
	}
	files, err := readApps(*dir)
	if err != nil {
		return ExitFailed, err
	}
	settings, err := readSettings(*dir)
	if err != nil {
		return ExitFailed, err
	}
	if len(files) == 0 && settings == nil {
		return ExitFailed, fmt.Errorf("nothing to apply in %s: no apps/*%s and no settings.yaml", *dir, manifestSuffix)
	}
	secrets, err := readSecrets(*secretsFile, e.getenv)
	if err != nil {
		return ExitFailed, err
	}
	c, err := e.client()
	if err != nil {
		return ExitFailed, err
	}
	// Said before anything changes, not by each app's deploy failing.
	if !dryRun && !*noDeploy && len(files) > 0 {
		info, err := c.info()
		if err != nil {
			return ExitFailed, err
		}
		if !info.hasDocker() {
			return ExitFailed, errors.New(noDocker + `, or apply with --no-deploy`)
		}
	}

	changed, failed := false, false
	if settings != nil {
		did, err := e.applySettings(c, settings, dryRun)
		if err != nil {
			return ExitFailed, err
		}
		changed = changed || did
	}

	type started struct {
		name string
		at   time.Time
	}
	var deploys []started
	for _, a := range files {
		body := map[string]any{
			"manifest": map[string]any{"name": a.Name, "spec": a.Spec},
			"secrets":  secrets.forApp(a),
			"deploy":   !dryRun && !*noDeploy,
		}
		if *acknowledge {
			body["acknowledge"] = acknowledgeOf(a.Spec)
		}
		path := "/admin/v1/apps/" + url.PathEscape(a.Name)
		if dryRun {
			path += "?dryRun=1"
		}
		var res applyResult
		resp, err := c.call("PUT", path, body, &res)
		if err != nil {
			failed = true
			fmt.Fprintf(e.stdout, "%s: %s\n", a.Name, safe(err.Error()))
			e.hintAcknowledge(a, err.Error(), *acknowledge)
			continue
		}
		e.printResult(a, res, *acknowledge)
		changed = changed || res.Changed
		if res.Problem != "" {
			failed = true
		}
		if res.Waiting == "deployKey" {
			fmt.Fprintf(e.stdout, "  it deploys once its git host has this deploy key (read-only):\n    %s\n", safe(res.DeployPublicKey))
		} else if res.Deploying {
			// The server's clock, not this machine's: the deploy's own
			// finishing time is compared with it.
			at, perr := http.ParseTime(resp.Header.Get("Date"))
			if perr != nil {
				at = time.Now().Add(-time.Minute)
			}
			deploys = append(deploys, started{a.Name, at})
		}
	}

	if *prune {
		did, err := e.prune(c, files, dryRun)
		if err != nil {
			return ExitFailed, err
		}
		changed = changed || did
	}

	if *wait {
		deadline := time.Now().Add(*timeout)
		for _, d := range deploys {
			if err := e.waitFor(c, d.name, d.at, deadline); err != nil {
				failed = true
				fmt.Fprintf(e.stdout, "%s: %s\n", d.name, safe(err.Error()))
			} else {
				fmt.Fprintf(e.stdout, "%s: deployed\n", d.name)
			}
		}
	}
	switch {
	case failed:
		return ExitFailed, nil
	case dryRun && changed:
		return ExitChanges, nil
	}
	return ExitOK, nil
}

var marks = map[string]string{"added": "+", "changed": "~", "removed": "-"}

func (e env) printResult(a appFile, res applyResult, acknowledging bool) {
	verb := "unchanged"
	switch {
	case res.Created:
		verb = "new"
	case res.Changed:
		verb = "changed"
	}
	fmt.Fprintf(e.stdout, "%s: %s\n", a.Name, verb)
	if res.Created {
		// Every line of a new app is an addition: the name says it.
		res.Changes, res.SecretsChanged = nil, nil
	}
	for _, c := range res.Changes {
		mark, ok := marks[c.What]
		if !ok {
			continue // "kept": what the server has that the manifest leaves alone
		}
		line := c.Section
		if c.Item != "" {
			line += " " + c.Item
		}
		fmt.Fprintf(e.stdout, "  %s %s\n", mark, safe(line))
	}
	for _, s := range res.SecretsChanged {
		fmt.Fprintf(e.stdout, "  ~ secret %s\n", safe(s))
	}
	if res.Problem != "" {
		fmt.Fprintf(e.stdout, "  refused: %s\n", safe(res.Problem))
		e.hintAcknowledge(a, res.Problem, acknowledging)
	}
}

// hintAcknowledge says what to do about a refusal for want of an
// acknowledgement the manifest itself carries.
func (e env) hintAcknowledge(a appFile, refusal string, acknowledging bool) {
	if !acknowledging && len(acknowledgeOf(a.Spec)) > 0 && strings.Contains(strings.ToLower(refusal), "acknowledge") {
		fmt.Fprintln(e.stdout, "  its manifest acknowledges this: read it, then run again with --acknowledge")
	}
}

// applySettings sets the settings the file names whose value differs. A
// setting whose value the server won't show (it answers NAME_set instead)
// is set every time: there is nothing to compare it with.
func (e env) applySettings(c *client, want map[string]string, dryRun bool) (bool, error) {
	have := map[string]string{}
	if _, err := c.call("GET", "/admin/v1/settings", nil, &have); err != nil {
		return false, err
	}
	set := map[string]string{}
	var names []string
	for k, v := range want {
		_, hidden := have[k+"_set"]
		if cur, known := have[k]; !known {
			return false, fmt.Errorf("settings.yaml: %s is not a setting of this fog", k)
		} else if hidden || cur != v {
			set[k] = v
			names = append(names, k)
		}
	}
	if len(set) == 0 {
		fmt.Fprintln(e.stdout, "settings: unchanged")
		return false, nil
	}
	sort.Strings(names)
	fmt.Fprintln(e.stdout, "settings: changed")
	for _, k := range names {
		fmt.Fprintf(e.stdout, "  ~ %s\n", k)
	}
	if dryRun {
		return true, nil
	}
	_, err := c.call("PUT", "/admin/v1/settings", set, nil)
	return true, err
}

// prune deletes the apps that were applied from outside and have no
// manifest any more. An app made in the UI was never declared, and is never
// pruned; nor is any app's data deleted.
func (e env) prune(c *client, files []appFile, dryRun bool) (bool, error) {
	var list appList
	if _, err := c.call("GET", "/admin/v1/apps", nil, &list); err != nil {
		return false, err
	}
	kept := map[string]bool{}
	for _, f := range files {
		kept[f.Name] = true
	}
	did := false
	for _, a := range list.Apps {
		if !a.Declared || kept[a.Name] {
			continue
		}
		did = true
		fmt.Fprintf(e.stdout, "%s: deleted (its data is kept)\n", safe(a.Name))
		if dryRun {
			continue
		}
		if _, err := c.call("DELETE", "/admin/v1/apps/"+url.PathEscape(a.Name), nil, nil); err != nil {
			return did, fmt.Errorf("deleting %s: %w", a.Name, err)
		}
	}
	return did, nil
}

// waitFor waits for the deploy of an app started at since to finish, and
// answers how it went.
func (e env) waitFor(c *client, name string, since time.Time, deadline time.Time) error {
	for {
		var st deployStatus
		if _, err := c.call("GET", "/admin/v1/apps/"+url.PathEscape(name)+"/deploy", nil, &st); err != nil {
			return err
		}
		if !st.Current.Running && st.Last != nil && st.Last.FinishedAt != "" {
			// One that finished before this apply is an earlier deploy's.
			if at, err := time.Parse(time.RFC3339, st.Last.FinishedAt); err == nil && !at.Before(since.Truncate(time.Second)) {
				if st.Last.Status == "succeeded" {
					return nil
				}
				msg := "the deploy " + st.Last.Status
				if d := st.Last.Diagnosis; d != nil {
					msg += ": " + d.Title + ". " + d.Fix
				}
				if tail := lastLines(st.Last.LogTail, 12); tail != "" {
					msg += "\n" + tail
				}
				return errors.New(msg)
			}
		}
		if time.Now().After(deadline) {
			return errors.New("still deploying when --timeout ran out")
		}
		time.Sleep(e.pollEvery)
	}
}

func lastLines(s string, n int) string {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return ""
	}
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	for i := range lines {
		lines[i] = "    " + lines[i]
	}
	return strings.Join(lines, "\n")
}

// ---- export ----

func (e env) export(args []string) error {
	fs := e.flags("export")
	dir := fs.String("o", ".", "the directory to write")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, err := e.client()
	if err != nil {
		return err
	}
	names := fs.Args()
	if len(names) == 0 {
		var list appList
		if _, err := c.call("GET", "/admin/v1/apps", nil, &list); err != nil {
			return err
		}
		for _, a := range list.Apps {
			names = append(names, a.Name)
		}
		if err := e.exportSettings(c, *dir); err != nil {
			return err
		}
	}
	out := filepath.Join(*dir, "apps")
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	for _, name := range names {
		// A name is a file's here: only an app's own name ever is one.
		if name != filepath.Base(name) || strings.HasPrefix(name, ".") {
			return fmt.Errorf("%q is not an app's name", name)
		}
		var app appDetail
		if _, err := c.call("GET", "/admin/v1/apps/"+url.PathEscape(name), nil, &app); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		raw, err := yaml.Marshal(map[string]any{"name": name, "spec": app.Spec})
		if err != nil {
			return err
		}
		path := filepath.Join(out, name+manifestSuffix)
		if err := os.WriteFile(path, append([]byte("# Fog app manifest. Secrets are named here, never kept here.\n"), raw...), 0o644); err != nil {
			return err
		}
		fmt.Fprintln(e.stdout, path)
	}
	return nil
}

// exportSettings writes the settings that have a value. One the server
// won't show is left out: there is nothing to write.
func (e env) exportSettings(c *client, dir string) error {
	have := map[string]string{}
	if _, err := c.call("GET", "/admin/v1/settings", nil, &have); err != nil {
		return err
	}
	out := map[string]string{}
	for k, v := range have {
		_, hidden := have[k+"_set"]
		if v != "" && !hidden && !strings.HasSuffix(k, "_set") {
			out[k] = v
		}
	}
	raw, err := yaml.Marshal(out)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	path := filepath.Join(dir, "settings.yaml")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		return err
	}
	fmt.Fprintln(e.stdout, path)
	return nil
}

// ---- delete ----

func (e env) delete(args []string) error {
	fs := e.flags("delete")
	data := fs.Bool("data", false, "delete the app's data too")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: fog delete [--data] APP")
	}
	c, err := e.client()
	if err != nil {
		return err
	}
	path := "/admin/v1/apps/" + url.PathEscape(fs.Arg(0))
	if *data {
		path += "?data=1"
	}
	if _, err := c.call("DELETE", path, nil, nil); err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "%s: deleted\n", fs.Arg(0))
	return nil
}

// ---- setup ----

// setup is a new server's first-run setup, done from here: it creates the
// operator's account, as the wizard does, and with --token mints an admin
// token as that operator and signs out again. The token is printed alone on
// stdout. This is the one command that speaks to fog's own API: there is no
// token yet to speak to /admin/v1 with.
func (e env) setup(args []string) error {
	fs := e.flags("setup")
	username := fs.String("username", "", "the operator's username")
	passwordFile := fs.String("password-file", "", "a file holding the operator's password (or FOG_ADMIN_PASSWORD)")
	serverName := fs.String("server-name", "", "the server's name")
	baseDomain := fs.String("base-domain", "", "the domain its apps are served under, e.g. home.example.com")
	tokenName := fs.String("token", "", "also mint a write admin token of this name, and print it")
	if err := fs.Parse(args); err != nil {
		return err
	}
	base := strings.TrimRight(e.getenv("FOG_URL"), "/")
	if base == "" {
		return errors.New("FOG_URL is not set: where the new server answers, e.g. http://fog.local:8080")
	}
	password := e.getenv("FOG_ADMIN_PASSWORD")
	if *passwordFile != "" {
		raw, err := os.ReadFile(*passwordFile)
		if err != nil {
			return err
		}
		password = strings.TrimRight(string(raw), "\r\n")
	}
	if *username == "" || password == "" {
		return errors.New("setup needs --username, and a password in --password-file or FOG_ADMIN_PASSWORD")
	}
	jar, _ := cookiejar.New(nil)
	c := &client{base: base, http: &http.Client{Timeout: time.Minute, Jar: jar}}
	if _, err := c.call("POST", "/api/setup", map[string]string{
		"username": *username, "password": password, "serverName": *serverName, "baseDomain": *baseDomain,
	}, nil); err != nil {
		return err
	}
	fmt.Fprintf(e.stderr, "%s is set up; %s is its operator.\n", base, *username)
	if *tokenName == "" {
		return nil
	}
	var minted struct {
		Token string `json:"token"`
	}
	_, err := c.call("POST", "/api/settings/admin-tokens", map[string]string{"name": *tokenName, "scope": "write"}, &minted)
	c.call("POST", "/api/people/logout", nil, nil)
	if err != nil {
		return fmt.Errorf("the server is set up, but minting the token failed: %w", err)
	}
	fmt.Fprintln(e.stdout, minted.Token)
	fmt.Fprintf(e.stderr, "Admin token %q (write). It is not shown again.\n", *tokenName)
	return nil
}
