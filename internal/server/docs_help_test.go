package server

import (
	"net/http"
	"strings"
	"testing"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/build"
	"gitea.lan/matthew/fog/internal/store"
)

// The help sheet frames a page of the app's manual: the one for the screen
// in view, rendered read-only, framable by the app and nothing else.
func TestHelpSheet(t *testing.T) {
	t.Parallel()

	s, h := newTestServer(t)
	admin := setup(t, h)
	s.store.SetSetting(store.SettingBaseDomain, idpDomain)
	httpsSetup(t, s)
	b := &build.Builder{DataDir: t.TempDir()}
	s.engine = &apps.Engine{Builder: b}
	id, _ := appWithToken(t, s, "stream")
	withSpec(t, s, id, apps.AppSpec{Source: apps.Source{Type: "git", Repo: "https://example.test/stream.git"}, Routes: []apps.Route{{Port: 80}}})
	s.store.SetAppContracts(id, []string{"fog-docs/1"})
	s.store.SetAppDeployedCommit(id, "c1")
	writeManual(t, b, "stream", map[string]string{
		"fog.yaml":           docsYAML,
		"manual/overview.md": fm("Stream", "The player.") + "Plays films.\n",
		"manual/tasks/add-a-library.md": "---\ntitle: Add a library\nsummary: Point it at a folder.\nroutes: [\"/settings?tab=libraries\"]\n---\n" +
			"Open [Settings › Libraries](/settings?tab=libraries). See [how it plays](../concepts/how.md#the-ladder), " +
			"[backups](fog-docs:fog/backup-contract#endpoints) and [TMDB](https://www.themoviedb.org).\n\n" +
			"## Removing one\n\n![a screenshot](shot.png) <script>alert(1)</script>\n",
		"manual/concepts/how.md":    fm("How it plays", "The ladder.") + "## The ladder\n\nDirect first.\n",
		"manual/troubleshooting.md": fm("Troubleshooting", "Fixes.") + "x\n",
	})

	w := do(t, h, "GET", "/docs-help/stream?route="+"%2Fsettings%3Ftab%3Dlibraries&theme=dark", "", withCookie(admin))
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(body, "<h1>Add a library</h1>") {
		t.Fatalf("help for a screen: %d\n%s", w.Code, body)
	}
	csp := w.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "frame-ancestors 'self' https://stream."+idpDomain) || !strings.Contains(csp, "default-src 'none'") ||
		strings.Contains(csp, "script-src") || w.Header().Get("X-Frame-Options") != "" {
		t.Errorf("framing: CSP %q, XFO %q", csp, w.Header().Get("X-Frame-Options"))
	}
	for _, want := range []string{
		`href="https://stream.` + idpDomain + `/settings?tab=libraries" target="_top"`, // a screen opens in the app
		`href="/docs-help/stream/concepts/how?theme=dark#the-ladder"`,                  // a page stays in the frame
		`href="/docs-help/fog/backup-contract?theme=dark#endpoints"`,                   // so does fog's
		`href="https://www.themoviedb.org" target="_blank"`,                            // the web opens in a tab
		`<h2 id="removing-one">`,
		`[a screenshot]`,
		`data-theme="dark"`,
		`href="/docs/stream/tasks/add-a-library" target="_blank"`,
		`class="here" aria-current="page">Add a library`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s", want)
		}
	}
	if strings.Contains(body, "<script") || strings.Contains(body, "<img") || strings.Contains(body, "<form") {
		t.Errorf("the page carries script, a picture or a form:\n%s", body)
	}

	if w := do(t, h, "GET", "/docs-help/stream?route=%2Fnowhere", "", withCookie(admin)); !strings.Contains(w.Body.String(), "<h1>Stream</h1>") {
		t.Errorf("an unknown screen opens the overview:\n%s", w.Body)
	}
	if w := do(t, h, "GET", "/docs-help/stream/concepts/how", "", withCookie(admin)); !strings.Contains(w.Body.String(), "<h1>How it plays</h1>") {
		t.Errorf("a page by path:\n%s", w.Body)
	}

	w = do(t, h, "GET", "/docs-help/stream", "")
	if !strings.Contains(w.Body.String(), "Sign in to fog") || !strings.Contains(w.Header().Get("Content-Security-Policy"), "https://stream."+idpDomain) || strings.Contains(w.Body.String(), "Plays films") {
		t.Errorf("signed out: %s\n%s", w.Header().Get("Content-Security-Policy"), w.Body)
	}
	w = do(t, h, "GET", "/docs-help/nope", "", withCookie(admin))
	if !strings.Contains(w.Body.String(), "no help for nope") || !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'self';") && !strings.HasSuffix(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'self'") {
		t.Errorf("an unknown app: %s\n%s", w.Header().Get("Content-Security-Policy"), w.Body)
	}
}
