// The fog-admin/1 boundary: /admin/v1 answers to a named admin token and
// nothing else, and an admin token opens /admin/v1 and nothing else. Apply
// is safe to run on every commit: the same manifest twice writes nothing,
// what a manifest stops naming goes, and what was added here stays.
package server

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/build"
	"gitea.lan/matthew/fog/internal/dockerx"
	"gitea.lan/matthew/fog/internal/store"
)

type adminTokenRow struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Scope string `json:"scope"`
	Token string `json:"token"`
}

func createAdminToken(t *testing.T, h http.Handler, c *http.Cookie, name, scope string) adminTokenRow {
	t.Helper()
	w := do(t, h, "POST", "/api/settings/admin-tokens", `{"name":"`+name+`","scope":"`+scope+`"}`, withCookie(c))
	if w.Code != http.StatusOK {
		t.Fatalf("create token %q: %d %s", name, w.Code, w.Body)
	}
	var row adminTokenRow
	json.Unmarshal(w.Body.Bytes(), &row)
	if !strings.HasPrefix(row.Token, AdminTokenPrefix) || row.ID == 0 || row.Scope != scope {
		t.Fatalf("create token %q: incomplete response %s", name, w.Body)
	}
	return row
}

// adminServer is a server with an engine that can keep apps (and never
// deploys them), set up, with a write token and a read token.
func adminServer(t *testing.T) (s *Server, h http.Handler, c *http.Cookie, write, read string) {
	t.Helper()
	s, h = newTestServer(t)
	// No Docker to talk to: every app reads as missing, and none deploys.
	t.Setenv("DOCKER_SOCK", filepath.Join(t.TempDir(), "none.sock"))
	s.engine = adminEngine(s)
	c = setup(t, h)
	return s, h, c, createAdminToken(t, h, c, "ci", "write").Token, createAdminToken(t, h, c, "plan", "read").Token
}

func adminEngine(s *Server) *apps.Engine {
	return &apps.Engine{Store: s.store, Vault: s.vault, Docker: dockerx.New(), Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Mat: &apps.Materializer{DataDir: s.cfg.DataDir}, Builder: &build.Builder{DataDir: s.cfg.DataDir}}
}

const paperclipV1 = `{"manifest":{"name":"paperclip","spec":{
	"source":{"type":"image","image":"ghcr.io/x/paperclip:1"},
	"env":{"TZ":"Etc/UTC","OLD_FLAG":"1"},
	"secrets":["SESSION_KEY"],
	"volumes":[{"name":"data","mount":"/data"}],
	"routes":[{"port":8080}],
	"acknowledgeRawSockets":true}},
	"secrets":{"SESSION_KEY":"s3cret"}}`

const paperclipV2 = `{"manifest":{"name":"paperclip","spec":{
	"source":{"type":"image","image":"ghcr.io/x/paperclip:2"},
	"env":{"TZ":"Etc/UTC"},
	"secrets":["SESSION_KEY"],
	"volumes":[{"name":"data","mount":"/data"}],
	"routes":[{"port":8080}]}},
	"secrets":{"SESSION_KEY":"s3cret"}}`

func apply(t *testing.T, h http.Handler, token, path, body string, want int) adminApplyResp {
	t.Helper()
	w := do(t, h, "PUT", path, body, withBearer(token))
	if w.Code != want {
		t.Fatalf("PUT %s: %d %s, want %d", path, w.Code, w.Body, want)
	}
	var res adminApplyResp
	json.Unmarshal(w.Body.Bytes(), &res)
	return res
}

func revisions(t *testing.T, s *Server, name string) int {
	t.Helper()
	app, err := s.store.AppByName(name)
	if err != nil {
		t.Fatal(err)
	}
	revs, err := s.store.ListRevisionSummaries(app.ID, 100)
	if err != nil {
		t.Fatal(err)
	}
	return len(revs)
}

func TestAdminTokenOpensOnlyTheAdminSurface(t *testing.T) {
	s, h, c, write, _ := adminServer(t)

	if w := do(t, h, "GET", "/admin/v1", "", withBearer(write)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), AdminContract) {
		t.Fatalf("GET /admin/v1 with a token: %d %s", w.Code, w.Body)
	}
	// Nothing else gets in: no credential, a person's session, an MCP
	// token, or something merely shaped like an admin token.
	mcp := createMCPToken(t, h, c, "claude-code").Token
	for name, opt := range map[string]func(*http.Request){
		"no credential": func(*http.Request) {},
		"a session":     withCookie(c),
		"an MCP token":  withBearer(mcp),
		"a made-up one": withBearer(AdminTokenPrefix + "nope"),
	} {
		if w := do(t, h, "GET", "/admin/v1/apps", "", opt); w.Code != http.StatusUnauthorized {
			t.Errorf("GET /admin/v1/apps with %s: %d, want 401", name, w.Code)
		}
	}
	// And the token is no one on fog's own API, or to the MCP server.
	for _, path := range []string{"/api/apps", "/api/settings", "/api/settings/admin-tokens"} {
		if w := do(t, h, "GET", path, "", withBearer(write)); w.Code != http.StatusUnauthorized {
			t.Errorf("GET %s with an admin token: %d, want 401", path, w.Code)
		}
	}
	if w := do(t, h, "POST", "/mcp", mcpListIssues, withMCPBearer(write)); w.Code != http.StatusUnauthorized {
		t.Errorf("POST /mcp with an admin token: %d, want 401", w.Code)
	}
	// An app given one may use it: a CI runner on this server applies from
	// an app's network, where no session is accepted.
	s.signinLimitsState.containerNets = func() []netip.Prefix { return []netip.Prefix{netip.MustParsePrefix("172.18.0.0/16")} }
	if w := do(t, h, "GET", "/admin/v1", "", withBearer(write), withRemoteAddr("172.18.0.5:4000")); w.Code != http.StatusOK {
		t.Errorf("GET /admin/v1 from an app's network: %d, want 200", w.Code)
	}
	if w := do(t, h, "GET", "/admin/v1", "", withRemoteAddr("172.18.0.5:4000")); w.Code != http.StatusUnauthorized {
		t.Errorf("GET /admin/v1 from an app's network with no token: %d, want 401", w.Code)
	}
}

func TestAdminTokenIsShownOnceAndRevocable(t *testing.T) {
	_, h, c, _, _ := adminServer(t)
	row := createAdminToken(t, h, c, "laptop", "write")

	w := do(t, h, "GET", "/api/settings/admin-tokens", "", withCookie(c))
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), row.Token) || !strings.Contains(w.Body.String(), `"laptop"`) {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "POST", "/api/settings/admin-tokens", `{"name":"laptop","scope":"write"}`, withCookie(c)); w.Code != http.StatusConflict {
		t.Errorf("a second token of the same name: %d, want 409", w.Code)
	}
	if w := do(t, h, "POST", "/api/settings/admin-tokens", `{"name":"x","scope":"root"}`, withCookie(c)); w.Code != http.StatusBadRequest {
		t.Errorf("an unknown scope: %d, want 400", w.Code)
	}
	if w := do(t, h, "DELETE", "/api/settings/admin-tokens/"+itoa(int(row.ID)), "", withCookie(c)); w.Code != http.StatusOK {
		t.Fatalf("revoke: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "GET", "/admin/v1", "", withBearer(row.Token)); w.Code != http.StatusUnauthorized {
		t.Errorf("a revoked token: %d, want 401", w.Code)
	}
}

func TestAdminReadTokenChangesNothing(t *testing.T) {
	s, h, _, write, read := adminServer(t)
	apply(t, h, write, "/admin/v1/apps/paperclip", paperclipV1, http.StatusCreated)

	for _, req := range [][2]string{
		{"PUT", "/admin/v1/apps/paperclip"},
		{"DELETE", "/admin/v1/apps/paperclip"},
		{"PUT", "/admin/v1/settings"},
		{"POST", "/admin/v1/docker/install"},
	} {
		if w := do(t, h, req[0], req[1], paperclipV2, withBearer(read)); w.Code != http.StatusForbidden {
			t.Errorf("%s %s with a read token: %d, want 403", req[0], req[1], w.Code)
		}
	}
	// It may ask what an apply would do, and that writes nothing.
	res := apply(t, h, read, "/admin/v1/apps/paperclip?dryRun=1", paperclipV2, http.StatusOK)
	if !res.Changed || !res.DryRun || revisions(t, s, "paperclip") != 1 {
		t.Errorf("dry run = %+v, revisions = %d", res, revisions(t, s, "paperclip"))
	}
	if w := do(t, h, "GET", "/admin/v1/apps/paperclip", "", withBearer(read)); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "s3cret") {
		t.Errorf("GET app with a read token: %d %s", w.Code, w.Body)
	}
	// And whether the server has Docker: this one, with no socket, doesn't.
	if w := do(t, h, "GET", "/admin/v1/docker", "", withBearer(read)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"available":false`) {
		t.Errorf("GET docker with a read token: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "GET", "/admin/v1", "", withBearer(read)); !strings.Contains(w.Body.String(), `"docker":false`) {
		t.Errorf("GET /admin/v1 = %s, want docker false", w.Body)
	}
}

func TestAdminApplyIsIdempotentAndRemovesOnlyWhatItDeclared(t *testing.T) {
	s, h, _, write, _ := adminServer(t)

	res := apply(t, h, write, "/admin/v1/apps/paperclip", paperclipV1, http.StatusCreated)
	if !res.Created || !res.Changed || !slices.Equal(res.SecretsChanged, []string{"SESSION_KEY"}) {
		t.Fatalf("create = %+v", res)
	}
	app, _ := s.store.AppByName("paperclip")
	spec, _ := apps.LatestSpec(s.store, app.ID)
	// A manifest acknowledges nothing for itself.
	if spec.AcknowledgeRawSockets {
		t.Error("the manifest's own acknowledgement was taken")
	}

	// The same manifest again: no revision, nothing changed.
	res = apply(t, h, write, "/admin/v1/apps/paperclip", paperclipV1, http.StatusOK)
	if res.Changed || res.Created || len(res.SecretsChanged) != 0 || revisions(t, s, "paperclip") != 1 {
		t.Fatalf("second apply = %+v, revisions = %d", res, revisions(t, s, "paperclip"))
	}

	// Something added here, as an integration or a save in the UI would.
	spec.Env["GLASS_URL"] = "http://glass"
	if err := s.engine.UpdateSpec(t.Context(), "paperclip", spec, nil, "by hand", "admin"); err != nil {
		t.Fatal(err)
	}

	res = apply(t, h, write, "/admin/v1/apps/paperclip", paperclipV2, http.StatusOK)
	if !res.Changed || !slices.Contains(res.Changes, apps.ManifestChange{Section: "env", Item: "OLD_FLAG", What: "removed"}) {
		t.Fatalf("third apply = %+v", res)
	}
	spec, _ = apps.LatestSpec(s.store, app.ID)
	if _, has := spec.Env["OLD_FLAG"]; has || spec.Env["GLASS_URL"] != "http://glass" || spec.Source.Image != "ghcr.io/x/paperclip:2" {
		t.Errorf("spec after apply = %+v", spec)
	}

	var detail adminAppDetail
	w := do(t, h, "GET", "/admin/v1/apps/paperclip", "", withBearer(write))
	json.Unmarshal(w.Body.Bytes(), &detail)
	if !detail.Declared || detail.AppliedBy != "api:ci" || detail.Drifted || detail.DeclaredSpec == nil || !slices.Equal(detail.SecretKeys, []string{"SESSION_KEY"}) {
		t.Errorf("detail = %s", w.Body)
	}

	// A value the manifest names, changed here, is drift; applying again
	// puts it back.
	spec.Env["TZ"] = "Europe/London"
	if err := s.engine.UpdateSpec(t.Context(), "paperclip", spec, nil, "by hand", "admin"); err != nil {
		t.Fatal(err)
	}
	w = do(t, h, "GET", "/admin/v1/apps/paperclip", "", withBearer(write))
	json.Unmarshal(w.Body.Bytes(), &detail)
	if !detail.Drifted || !slices.Contains(detail.Drift, apps.ManifestChange{Section: "env", Item: "TZ", What: "changed"}) {
		t.Errorf("drift = %+v", detail.Drift)
	}

	// Every change is the token's own in the audit log.
	entries, _ := s.store.RecentAudit(50)
	if !slices.ContainsFunc(entries, func(e store.AuditEntry) bool { return e.Actor == "api:ci" && e.Action == "app.update" }) {
		t.Errorf("no app.update by api:ci in the audit log: %+v", entries)
	}
}

func TestAdminApplySetsOnlyTheSecretsThatChanged(t *testing.T) {
	s, h, _, write, _ := adminServer(t)
	apply(t, h, write, "/admin/v1/apps/paperclip", paperclipV1, http.StatusCreated)

	rotated := strings.Replace(paperclipV1, "s3cret", "rotated", 1)
	res := apply(t, h, write, "/admin/v1/apps/paperclip?dryRun=1", rotated, http.StatusOK)
	if !res.Changed || !slices.Equal(res.SecretsChanged, []string{"SESSION_KEY"}) {
		t.Fatalf("dry run of a rotated secret = %+v", res)
	}
	res = apply(t, h, write, "/admin/v1/apps/paperclip", rotated, http.StatusOK)
	if !res.Changed || revisions(t, s, "paperclip") != 2 {
		t.Fatalf("rotating = %+v, revisions = %d", res, revisions(t, s, "paperclip"))
	}
	if res = apply(t, h, write, "/admin/v1/apps/paperclip", rotated, http.StatusOK); res.Changed {
		t.Errorf("the rotated secret applied again = %+v", res)
	}
}

func TestAdminApplyRefusesAManifestForAnotherApp(t *testing.T) {
	_, h, _, write, _ := adminServer(t)
	if w := do(t, h, "PUT", "/admin/v1/apps/notebook", paperclipV1, withBearer(write)); w.Code != http.StatusBadRequest {
		t.Errorf("paperclip's manifest applied to notebook: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "PUT", "/admin/v1/apps/Bad_Name", `{"manifest":{"spec":{}}}`, withBearer(write)); w.Code != http.StatusBadRequest {
		t.Errorf("a bad app name: %d %s", w.Code, w.Body)
	}
}

func TestAdminSettingsAndDelete(t *testing.T) {
	s, h, _, write, read := adminServer(t)
	if w := do(t, h, "PUT", "/admin/v1/settings", `{"server_name":"attic"}`, withBearer(write)); w.Code != http.StatusOK {
		t.Fatalf("PUT settings: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "GET", "/admin/v1/settings", "", withBearer(read)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"attic"`) {
		t.Errorf("GET settings: %d %s", w.Code, w.Body)
	}
	apply(t, h, write, "/admin/v1/apps/paperclip", paperclipV1, http.StatusCreated)
	if w := do(t, h, "DELETE", "/admin/v1/apps/paperclip", "", withBearer(write)); w.Code != http.StatusOK {
		t.Fatalf("DELETE: %d %s", w.Code, w.Body)
	}
	if _, err := s.store.AppByName("paperclip"); err == nil {
		t.Error("the app is still there")
	}
}
