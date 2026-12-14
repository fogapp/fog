package server

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/build"
	"gitea.lan/matthew/fog/internal/issues"
	"gitea.lan/matthew/fog/internal/store"
)

func writeManual(t *testing.T, b *build.Builder, app string, files map[string]string) {
	t.Helper()
	repo := b.CheckoutDir(app)
	for name, body := range files {
		p := filepath.Join(repo, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

const docsYAML = "docs:\n  contract: fog-docs/1\n"

func fm(title, summary string) string {
	return "---\ntitle: " + title + "\nsummary: " + summary + "\n---\n"
}

// A person reads fog's own docs and the manuals of the apps they may open;
// the operator reads every manual, and sees what is wrong with each.
func TestManualsAreReadByWhoMayOpenTheApp(t *testing.T) {
	t.Parallel()

	s, h := newTestServer(t)
	admin := setup(t, h)
	dave := inviteAndJoin(t, h, admin, "dave", "correct horse battery")
	s.store.SetSetting(store.SettingBaseDomain, idpDomain)
	httpsSetup(t, s)
	b := &build.Builder{DataDir: t.TempDir()}
	s.engine = &apps.Engine{Builder: b}

	gated := func(name, audience string, contracts []string, commit string) {
		t.Helper()
		id, _ := appWithToken(t, s, name)
		withSpec(t, s, id, apps.AppSpec{
			Source:  apps.Source{Type: "git", Repo: "https://example.test/" + name + ".git"},
			Routes:  []apps.Route{{Port: 80, Auth: true}},
			Env:     map[string]string{"TIME_ZONE": "Europe/Paris"},
			Secrets: []string{"SECRET_KEY_BASE"},
			Needs:   &apps.Needs{Postgres: &apps.PostgresNeed{Databases: []string{name}, Inject: map[string]string{"DATABASE_PASSWORD": "password"}}},
		})
		s.store.PutSigninPolicy(store.SigninPolicy{AppID: id, Audience: audience})
		s.store.SetAppContracts(id, contracts)
		s.store.SetAppDeployedCommit(id, commit)
	}
	gated("stream", store.AudienceHousehold, []string{"fog-docs/1"}, "c1")
	writeManual(t, b, "stream", map[string]string{
		"fog.yaml":                     docsYAML + "  openapi: swagger/v1/openapi.yaml\n",
		"swagger/v1/openapi.yaml":      "openapi: 3.0.1\ninfo: {title: Stream API}\npaths:\n  /api/v1/home:\n    get:\n      tags: [Browse]\n      summary: The hubs\n      responses:\n        200: {description: home}\n",
		"manual/reference/running.md":  fm("Mine", "An app can't write fog's pages.") + "x\n",
		"manual/overview.md":           fm("Stream", "The household's video player.") + "Plays films.\n",
		"manual/tasks/sign-in-a-tv.md": fm("Sign in a TV", "With a code.") + "Open [Sign in a TV](/pair).\n",
		"manual/troubleshooting.md":    fm("Troubleshooting", "When it goes wrong.") + "## There's no telescope beside search\n\nConnect Hook.\n",
	})
	gated("vault", store.AudienceOperator, []string{"fog-docs/1"}, "v1")
	writeManual(t, b, "vault", map[string]string{
		"fog.yaml":           docsYAML,
		"manual/overview.md": fm("Vault", "Secrets.") + "Keeps secrets.\n",
	})
	// Declares no manual: only fog's reference, whatever its repo holds.
	gated("wiki", store.AudienceHousehold, nil, "w1")
	writeManual(t, b, "wiki", map[string]string{"manual/overview.md": fm("Wiki", "w") + "x\n"})

	sources := func(c *http.Cookie) map[string]map[string]any {
		t.Helper()
		w := do(t, h, "GET", "/api/docs", "", withCookie(c))
		if w.Code != http.StatusOK {
			t.Fatalf("docs: %d %s", w.Code, w.Body)
		}
		out := map[string]map[string]any{}
		for _, x := range decode(t, w)["sources"].([]any) {
			m := x.(map[string]any)
			out[m["source"].(string)] = m
		}
		return out
	}

	all := sources(admin)
	if len(all) != 4 || all["fog"] == nil || all["stream"] == nil || all["vault"] == nil || all["wiki"] == nil {
		t.Fatalf("the operator reads %d manuals, want every app's and fog's", len(all))
	}
	paths := func(src map[string]any) string {
		var out []string
		for _, p := range src["pages"].([]any) {
			out = append(out, p.(map[string]any)["path"].(string))
		}
		return strings.Join(out, ",")
	}
	if got := paths(all["stream"]); got != "overview,tasks/sign-in-a-tv,troubleshooting,reference/running,reference/environment,reference/fog,reference/api" {
		t.Errorf("stream's pages for the operator: %s", got)
	}
	if all["wiki"]["authored"] != false || paths(all["wiki"]) != "reference/running,reference/environment,reference/fog" {
		t.Errorf("an app without a manual still has fog's reference: %v", paths(all["wiki"]))
	}
	if all["stream"]["title"] != "Stream" || all["stream"]["url"] != "https://stream."+idpDomain || all["stream"]["commit"] != "c1" {
		t.Errorf("stream: %v", all["stream"])
	}
	if got := len(all["fog"]["pages"].([]any)); got < 10 {
		t.Errorf("fog's own docs: %d pages", got)
	}
	for _, p := range all["fog"]["pages"].([]any) {
		if strings.HasSuffix(p.(map[string]any)["path"].(string), "-proposal") {
			t.Errorf("a proposal is served: %v", p)
		}
	}
	if probs, _ := all["vault"]["problems"].([]any); len(probs) == 0 {
		t.Errorf("vault's missing pages are the operator's to see: %v", all["vault"])
	}

	mine := sources(dave)
	if len(mine) != 2 || mine["stream"] == nil || mine["fog"] == nil {
		t.Fatalf("dave reads %d manuals, want fog's and stream's (wiki has nothing for a member)", len(mine))
	}
	if mine["stream"]["problems"] != nil {
		t.Errorf("a member isn't shown problems: %v", mine["stream"])
	}
	if got := paths(mine["stream"]); got != "overview,tasks/sign-in-a-tv,troubleshooting,reference/api" {
		t.Errorf("stream's pages for dave: %s", got)
	}
	if w := do(t, h, "GET", "/api/docs/stream/reference/environment", "", withCookie(dave)); w.Code != http.StatusNotFound {
		t.Errorf("dave reads the operator's reference: %d", w.Code)
	}
	for _, hit := range decode(t, do(t, h, "GET", "/api/docs/search?q=SECRET_KEY_BASE", "", withCookie(dave)))["hits"].([]any) {
		if hit.(map[string]any)["source"] == "stream" {
			t.Errorf("dave's search reaches the operator's reference: %v", hit)
		}
	}
	if w := do(t, h, "GET", "/api/docs/search?q=SECRET_KEY_BASE", "", withCookie(admin)); len(decode(t, w)["hits"].([]any)) == 0 {
		t.Errorf("the operator's search doesn't reach the reference: %s", w.Body)
	}
	w := do(t, h, "GET", "/api/docs/stream/reference/environment", "", withCookie(admin))
	env := decode(t, w)["page"].(map[string]any)["body"].(string)
	for _, want := range []string{"`FOG_API_TOKEN`", "`DATABASE_PASSWORD`", "`SECRET_KEY_BASE`", "`TIME_ZONE`"} {
		if !strings.Contains(env, want) {
			t.Errorf("environment lacks %s:\n%s", want, env)
		}
	}
	if strings.Contains(env, "Europe/Paris") {
		t.Errorf("a value reached the environment page:\n%s", env)
	}
	w = do(t, h, "GET", "/api/docs/stream/reference/running", "", withCookie(admin))
	if body := decode(t, w)["page"].(map[string]any)["body"].(string); !strings.Contains(body, "`https://example.test/stream.git`") || strings.Contains(body, "An app can't write") {
		t.Errorf("running:\n%s", body)
	}
	w = do(t, h, "GET", "/api/docs/stream/reference/api", "", withCookie(dave))
	if body := decode(t, w)["page"].(map[string]any)["body"].(string); !strings.Contains(body, "### GET /api/v1/home") || !strings.Contains(body, "**200**: home") {
		t.Errorf("api:\n%s", body)
	}

	w = do(t, h, "GET", "/api/docs/stream/tasks/sign-in-a-tv", "", withCookie(dave))
	page, _ := decode(t, w)["page"].(map[string]any)
	if w.Code != http.StatusOK || page["title"] != "Sign in a TV" || !strings.Contains(page["body"].(string), "(/pair)") {
		t.Fatalf("page: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "GET", "/api/docs/vault/overview", "", withCookie(dave)); w.Code != http.StatusNotFound {
		t.Errorf("dave reads vault's manual: %d", w.Code)
	}
	if w := do(t, h, "GET", "/api/docs/stream/nope", "", withCookie(dave)); w.Code != http.StatusNotFound {
		t.Errorf("a missing page: %d", w.Code)
	}
	if w := do(t, h, "GET", "/api/docs/fog/issues-contract", "", withCookie(dave)); w.Code != http.StatusOK {
		t.Errorf("fog's own page: %d", w.Code)
	}

	w = do(t, h, "GET", "/api/docs/search?q=telescope", "", withCookie(dave))
	hits := decode(t, w)["hits"].([]any)
	if len(hits) != 1 || hits[0].(map[string]any)["anchor"] != "theres-no-telescope-beside-search" {
		t.Fatalf("search: %s", w.Body)
	}
	w = do(t, h, "GET", "/api/docs/search?q=secrets", "", withCookie(dave))
	for _, hit := range decode(t, w)["hits"].([]any) {
		if hit.(map[string]any)["source"] == "vault" {
			t.Errorf("dave's search reaches vault: %v", hit)
		}
	}
	w = do(t, h, "GET", "/api/docs/search?q=secrets&source=vault", "", withCookie(admin))
	if hits := decode(t, w)["hits"].([]any); len(hits) != 1 {
		t.Errorf("the operator searches one manual: %s", w.Body)
	}

	// Plain markdown, for an agent: a session or an admin token reads it.
	if w := do(t, h, "GET", "/docs/stream/overview.md", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("markdown without a session: %d", w.Code)
	}
	w = do(t, h, "GET", "/docs/stream/overview.md", "", withCookie(dave))
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Body.String(), "# Stream\n\n> The household's video player.") ||
		!strings.Contains(w.Body.String(), "read from c1") || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/markdown") {
		t.Errorf("markdown: %d %q", w.Code, w.Body)
	}
	token, digest := NewAdminToken()
	if _, err := s.store.CreateAdminToken("ci", digest, store.AdminScopeRead); err != nil {
		t.Fatal(err)
	}
	bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
	if w := do(t, h, "GET", "/docs/vault/overview.md", "", bearer); w.Code != http.StatusOK {
		t.Errorf("an admin token reads every manual: %d", w.Code)
	}
	w = do(t, h, "GET", "/docs/llms.txt", "", bearer)
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(body, "## Stream (stream, c1)") ||
		!strings.Contains(body, "/docs/stream/tasks/sign-in-a-tv.md): With a code.") || !strings.Contains(body, "## Fog ") {
		t.Errorf("llms.txt: %d\n%s", w.Code, body)
	}
	w = do(t, h, "GET", "/docs/llms.txt", "", withCookie(dave))
	if strings.Contains(w.Body.String(), "Vault") {
		t.Errorf("dave's llms.txt lists vault:\n%s", w.Body)
	}

	// A new deploy is a new reading; the same commit is the same one.
	writeManual(t, b, "stream", map[string]string{"manual/overview.md": fm("Stream 2", "New.") + "x\n"})
	if got := sources(admin)["stream"]["title"]; got != "Stream" {
		t.Errorf("re-read without a deploy: %v", got)
	}
	app, _ := s.store.AppByName("stream")
	s.store.SetAppDeployedCommit(app.ID, "c2")
	if got := sources(admin)["stream"]["title"]; got != "Stream 2" {
		t.Errorf("after a deploy: %v", got)
	}
}

func TestManualOutsideTheRepoIsNotRead(t *testing.T) {
	t.Parallel()
	b := &build.Builder{DataDir: t.TempDir()}
	writeManual(t, b, "x", map[string]string{"real/overview.md": "x"})
	elsewhere := t.TempDir()
	os.Symlink(elsewhere, filepath.Join(b.CheckoutDir("x"), "linked"))
	for _, dir := range []string{"../../x", "linked", ".git", "missing", "real/overview.md"} {
		if _, err := b.ManualFS("x", build.DocsManifest{Dir: dir}); err == nil && dir != "../../x" {
			t.Errorf("dir %q was read", dir)
		}
	}
	// "../../x" cleans to "x", inside the checkout, which isn't there.
	if _, err := b.ManualFS("x", build.DocsManifest{Dir: "real"}); err != nil {
		t.Errorf("a plain directory: %v", err)
	}
}

// An agent reads the manuals over MCP and says when a page is wrong; a
// person says so from the Docs page; and a script reads them with an admin
// token. Every report lands in the Inbox as an issue of the app's.
func TestManualsOverMCPAndTheAdminAPI(t *testing.T) {
	t.Parallel()

	s, h := newTestServer(t)
	admin := setup(t, h)
	b := &build.Builder{DataDir: t.TempDir()}
	s.engine = &apps.Engine{Builder: b}
	id, _ := appWithToken(t, s, "stream")
	withSpec(t, s, id, apps.AppSpec{Source: apps.Source{Type: "git", Repo: "https://example.test/stream.git"}, Routes: []apps.Route{{Port: 80}}})
	s.store.SetAppContracts(id, []string{"fog-docs/1"})
	s.store.SetAppDeployedCommit(id, "c1")
	writeManual(t, b, "stream", map[string]string{
		"fog.yaml":                     docsYAML,
		"manual/overview.md":           fm("Stream", "The player.") + "Plays films.\n",
		"manual/tasks/sign-in-a-tv.md": fm("Sign in a TV", "With a code.") + "Type the code.\n",
		"manual/troubleshooting.md": fm("Troubleshooting", "When it goes wrong.") +
			"## A film won't start\n\nThe transcoder isn't running.\n\n## There's no telescope beside search\n\nConnect Hook.\n",
	})
	tok := createMCPTokenWith(t, h, admin, "agent", false).Token

	// The agent is told where the manuals are before its first call.
	w := do(t, h, "POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`, withMCPBearer(tok))
	if !strings.Contains(w.Body.String(), "fog_docs_search") || !strings.Contains(w.Body.String(), "reference/environment") {
		t.Errorf("initialize carries no index of the manuals: %s", w.Body)
	}

	a := mcpTool(t, h, tok, "fog_docs_search", map[string]any{"query": "telescope", "app": "stream"})
	if a.IsError || !strings.Contains(a.Text, `"anchor":"theres-no-telescope-beside-search"`) {
		t.Errorf("search: %+v", a)
	}
	a = mcpTool(t, h, tok, "fog_docs_read", map[string]any{"app": "stream", "page": "troubleshooting", "section": "a-film-wont-start"})
	if a.IsError || !strings.Contains(a.Text, "transcoder") || strings.Contains(a.Text, "telescope") || !strings.Contains(a.Text, `"commit":"c1"`) {
		t.Errorf("read one section: %+v", a)
	}
	a = mcpTool(t, h, tok, "fog_docs_read", map[string]any{"app": "stream"})
	if a.IsError || !strings.Contains(a.Text, `"path":"reference/environment"`) {
		t.Errorf("a manual's pages, the reference with them: %+v", a)
	}
	if a = mcpTool(t, h, tok, "fog_docs_read", map[string]any{"app": "stream", "page": "nope"}); !a.IsError || !strings.Contains(a.Text, "lists them") {
		t.Errorf("a missing page says how to find one: %+v", a)
	}
	if a = mcpTool(t, h, tok, "fog_docs_read", map[string]any{"app": "fog", "page": "docs-contract", "section": "error-codes"}); a.IsError || !strings.Contains(a.Text, "errors.yaml") {
		t.Errorf("fog's own page: %+v", a)
	}

	report := map[string]any{"app": "stream", "page": "troubleshooting", "problem": "The transcoder is a process of its own; restarting Stream doesn't start it."}
	a = mcpTool(t, h, tok, "fog_docs_report", report)
	if a.IsError || !strings.Contains(a.Text, `"issue":`) {
		t.Fatalf("report: %+v", a)
	}
	again := mcpTool(t, h, tok, "fog_docs_report", report)
	if again.Text != a.Text {
		t.Errorf("the same report is the same issue: %s then %s", a.Text, again.Text)
	}
	open, _ := s.store.ListIssues([]string{"open"}, 100)
	var filed []store.Issue
	for _, is := range open {
		if is.Kind == issues.KindDocsReport {
			filed = append(filed, is)
		}
	}
	if len(filed) != 1 || filed[0].AppName != "stream" || filed[0].FixURL != "/docs/stream/troubleshooting" ||
		!strings.Contains(filed[0].Detail, "an agent, over MCP") || !strings.Contains(filed[0].Detail, "restarting Stream") {
		t.Fatalf("filed: %+v", filed)
	}
	if a = mcpTool(t, h, tok, "fog_docs_report", map[string]any{"app": "stream", "page": "troubleshooting", "problem": "  "}); !a.IsError {
		t.Errorf("an empty report is refused")
	}

	// From the Docs page, as a person.
	w = do(t, h, "POST", "/api/docs/report", `{"source":"stream","page":"tasks/sign-in-a-tv","problem":"The code lasts five minutes now."}`, withCookie(admin))
	if w.Code != http.StatusOK {
		t.Fatalf("report from the page: %d %s", w.Code, w.Body)
	}
	for i := 0; i < maxOpenReports; i++ {
		mcpTool(t, h, tok, "fog_docs_report", map[string]any{"app": "stream", "page": "overview", "problem": fmt.Sprintf("wrong, %d", i)})
	}
	if a = mcpTool(t, h, tok, "fog_docs_report", map[string]any{"app": "stream", "page": "overview", "problem": "one more"}); !a.IsError || !strings.Contains(a.Text, "already has") {
		t.Errorf("reports past the cap: %+v", a)
	}

	// A script, with an admin token, reads as the operator does.
	token, digest := NewAdminToken()
	s.store.CreateAdminToken("ci", digest, store.AdminScopeRead)
	bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
	if w := do(t, h, "GET", "/admin/v1/docs", "", bearer); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"source":"stream"`) {
		t.Errorf("admin index: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "GET", "/admin/v1/docs/search?q=telescope", "", bearer); !strings.Contains(w.Body.String(), "theres-no-telescope") {
		t.Errorf("admin search: %s", w.Body)
	}
	if w := do(t, h, "GET", "/admin/v1/docs/stream/reference/running", "", bearer); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "example.test/stream.git") {
		t.Errorf("admin page: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "GET", "/admin/v1/docs", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("admin index without a token: %d", w.Code)
	}
}

// An app's error codes are a page of its manual, found by searching for a
// code, and an issue it reports links to what its code means.
func TestErrorCodesExplainIssues(t *testing.T) {
	t.Parallel()

	s, h := newTestServer(t)
	admin := setup(t, h)
	b := &build.Builder{DataDir: t.TempDir()}
	s.engine = &apps.Engine{Builder: b}
	id, _ := appWithToken(t, s, "stream")
	withSpec(t, s, id, apps.AppSpec{Source: apps.Source{Type: "git", Repo: "https://example.test/stream.git"}})
	s.store.SetAppContracts(id, []string{"fog-docs/1", "fog-issues/1"})
	s.store.SetAppDeployedCommit(id, "c1")
	writeManual(t, b, "stream", map[string]string{
		"fog.yaml":                     docsYAML + "  errors: manual/errors.yaml\n",
		"manual/overview.md":           fm("Stream", "The player.") + "x\n",
		"manual/tasks/sign-in-a-tv.md": fm("Sign in a TV", "With a code.") + "x\n",
		"manual/troubleshooting.md":    fm("Troubleshooting", "Fixes.") + "## A library is empty\n\nMount the share.\n",
		"manual/errors.yaml": "errors:\n" +
			"  - {code: library-unreadable, title: A library's folder can't be read, explanation: Usually a share that isn't mounted., doc: troubleshooting#a-library-is-empty}\n" +
			"  - {code: scan-failed, title: A scan failed, doc: troubleshooting#nowhere}\n",
	})

	w := do(t, h, "GET", "/api/docs/stream/reference/errors", "", withCookie(admin))
	body := decode(t, w)["page"].(map[string]any)["body"].(string)
	if !strings.Contains(body, "## library-unreadable") || !strings.Contains(body, "[What to do](../troubleshooting.md#a-library-is-empty)") {
		t.Fatalf("errors page:\n%s", body)
	}
	w = do(t, h, "GET", "/api/docs", "", withCookie(admin))
	if !strings.Contains(w.Body.String(), "scan-failed's doc troubleshooting#nowhere has no such heading") {
		t.Errorf("a code's doc that leads nowhere is a problem: %s", w.Body)
	}
	// The same grade fog docs-check gives: a task without routes and a
	// code leading nowhere hold it at bronze.
	if !strings.Contains(w.Body.String(), `"grade":{"level":"bronze","findings":[{"level":"silver","text":"tasks/sign-in-a-tv.md names no routes`) {
		t.Errorf("grade: %s", w.Body)
	}
	w = do(t, h, "GET", "/api/docs/search?q=library-unreadable", "", withCookie(admin))
	if hits := decode(t, w)["hits"].([]any); len(hits) == 0 || hits[0].(map[string]any)["anchor"] != "library-unreadable" {
		t.Errorf("searching for a code finds it: %s", w.Body)
	}

	if _, err := s.store.SyncIssues(issues.KindAppReported, []int64{id}, []store.IssueFinding{
		{Kind: issues.KindAppReported, AppID: id, AppName: "stream", Subject: "library-unreadable-movies", Severity: "warning", Title: "Can't read Movies"},
		{Kind: issues.KindAppReported, AppID: id, AppName: "stream", Subject: "something-else", Severity: "warning", Title: "Other"},
	}); err != nil {
		t.Fatal(err)
	}
	w = do(t, h, "GET", "/api/issues?status=open", "", withCookie(admin))
	explained := map[string]any{}
	for _, x := range decode(t, w)["issues"].([]any) {
		is := x.(map[string]any)
		explained[is["subject"].(string)] = is["explained"]
	}
	got, _ := explained["library-unreadable-movies"].(map[string]any)
	if got["code"] != "stream/library-unreadable" || got["url"] != "/docs/stream/reference/errors#library-unreadable" {
		t.Errorf("an issue whose id starts with a code: %v", explained["library-unreadable-movies"])
	}
	if explained["something-else"] != nil {
		t.Errorf("an issue with no code: %v", explained["something-else"])
	}
}
