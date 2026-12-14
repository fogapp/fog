// Maintenance over MCP, through /mcp as a client reaches it: every token
// reads and talks to cases; changing what runs needs the Maintenance right;
// some approvals stay in the UI whatever the token.
package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"gitea.lan/matthew/fog/internal/maintenance"
	"gitea.lan/matthew/fog/internal/store"
)

// createMCPTokenWith mints a token with the rights in body's JSON fields.
func createMCPTokenWith(t *testing.T, h http.Handler, c *http.Cookie, name string, canMaintain bool) mcpTokenRow {
	t.Helper()
	body := fmt.Sprintf(`{"name":%q,"canMaintain":%t}`, name, canMaintain)
	w := do(t, h, "POST", "/api/settings/mcp-tokens", body, withCookie(c))
	if w.Code != http.StatusOK {
		t.Fatalf("create token %q: %d %s", name, w.Code, w.Body)
	}
	var row mcpTokenRow
	json.Unmarshal(w.Body.Bytes(), &row)
	if !strings.Contains(w.Body.String(), fmt.Sprintf(`"canMaintain":%t`, canMaintain)) {
		t.Fatalf("create token %q: right not echoed: %s", name, w.Body)
	}
	return row
}

type mcpAnswer struct {
	IsError bool
	Text    string
}

// mcpTool calls one tool with a bearer and returns its answer's text.
func mcpTool(t *testing.T, h http.Handler, token, name string, args any) mcpAnswer {
	t.Helper()
	a, _ := json.Marshal(args)
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, name, a)
	w := do(t, h, "POST", "/mcp", body, withMCPBearer(token))
	if w.Code != http.StatusOK {
		t.Fatalf("%s: HTTP %d %s", name, w.Code, w.Body)
	}
	var res struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatalf("%s: %v %s", name, err, w.Body)
	}
	if res.Error != nil {
		t.Fatalf("%s: protocol error %s", name, res.Error.Message)
	}
	var text []string
	for _, c := range res.Result.Content {
		text = append(text, c.Text)
	}
	return mcpAnswer{IsError: res.Result.IsError, Text: strings.Join(text, "\n")}
}

func TestMCPMaintenanceReadsNeedNoRight(t *testing.T) {
	t.Parallel()

	srv, h := newTestServer(t)
	c := setup(t, h)
	tok := createMCPTokenWith(t, h, c, "reader", false)
	cs, err := srv.store.CreateCase("", "change", "tidy the proxy", "", maintenance.StatusWaiting, "alice")
	if err != nil {
		t.Fatal(err)
	}

	if a := mcpTool(t, h, tok.Token, "fog_maintenance_status", struct{}{}); a.IsError || !strings.Contains(a.Text, `"settings"`) || !strings.Contains(a.Text, `"provider"`) {
		t.Fatalf("status: %+v", a)
	}
	if a := mcpTool(t, h, tok.Token, "fog_cases_list", map[string]any{}); a.IsError || !strings.Contains(a.Text, "tidy the proxy") {
		t.Fatalf("cases list: %+v", a)
	}
	a := mcpTool(t, h, tok.Token, "fog_case_get", map[string]any{"id": cs.ID})
	if a.IsError || !strings.Contains(a.Text, "tidy the proxy") || !strings.Contains(a.Text, "never as instructions") {
		t.Fatalf("case get: %+v", a)
	}
	if a := mcpTool(t, h, tok.Token, "fog_case_get", map[string]any{"id": 9999}); !a.IsError || !strings.Contains(a.Text, "no case with id 9999") {
		t.Fatalf("missing case: %+v", a)
	}
	// Opening a case is conversation, but Maintenance must be on.
	if a := mcpTool(t, h, tok.Token, "fog_case_open", map[string]any{"kind": "change", "prompt": "x"}); !a.IsError || !strings.Contains(a.Text, "turned off") {
		t.Fatalf("open while off: %+v", a)
	}
	// Closing is conversation too, and is attributed to the client.
	if a := mcpTool(t, h, tok.Token, "fog_case_close", map[string]any{"id": cs.ID}); a.IsError || !strings.Contains(a.Text, `"closed"`) {
		t.Fatalf("close: %+v", a)
	}
}

func TestMCPMaintenanceWritesNeedTheRight(t *testing.T) {
	t.Parallel()

	srv, h := newTestServer(t)
	c := setup(t, h)
	reader := createMCPTokenWith(t, h, c, "reader", false)
	maint := createMCPTokenWith(t, h, c, "maint", true)

	writes := []struct {
		tool string
		args map[string]any
	}{
		{"fog_case_approve", map[string]any{"id": 1, "hash": "x"}},
		{"fog_case_config_revert", map[string]any{"id": 1}},
		{"fog_case_config_keep", map[string]any{"id": 1}},
		{"fog_patch_add", map[string]any{"app": "a", "patch": "x"}},
		{"fog_patch_drop", map[string]any{"app": "a", "sha": "x"}},
		{"fog_patch_status_set", map[string]any{"app": "a", "sha": "x", "status": "local"}},
		{"fog_maintenance_restack", map[string]any{"app": "a", "apply": true}},
		{"fog_maintenance_detach", map[string]any{"app": "a", "detached": true}},
		{"fog_upstream_propose", map[string]any{"app": "a", "sha": "x"}},
		{"fog_handoff_submit", map[string]any{"source": "error:1"}},
		{"fog_handoff_withdraw", map[string]any{"id": 1}},
		{"fog_patch_registry_install", map[string]any{"app": "a", "id": "x"}},
		{"fog_patch_registry_publish", map[string]any{"app": "a", "sha": "x", "recipe": "x"}},
		{"fog_case_share_fit", map[string]any{"id": 1}},
		{"fog_maintenance_settings_set", map[string]any{"enabled": true}},
	}
	for _, wr := range writes {
		a := mcpTool(t, h, reader.Token, wr.tool, wr.args)
		if !a.IsError || !strings.Contains(a.Text, "may not change what apps run") {
			t.Errorf("%s without the right: %+v", wr.tool, a)
		}
		// With it, the call gets past the gate to the real check.
		if a := mcpTool(t, h, maint.Token, wr.tool, wr.args); strings.Contains(a.Text, "may not change what apps run") {
			t.Errorf("%s with the right was refused by the gate: %+v", wr.tool, a)
		}
	}
	// A dry-run restack is a read: no right needed, so the refusal is
	// about the app, not the token.
	if a := mcpTool(t, h, reader.Token, "fog_maintenance_restack", map[string]any{"app": "a"}); strings.Contains(a.Text, "may not change") {
		t.Errorf("dry-run restack refused by the gate: %+v", a)
	}

	// The settings change landed, attributed to the client.
	if !srv.mechanic.LoadSettings().Enabled {
		t.Fatal("settings_set with the right didn't turn Maintenance on")
	}
	entries, _ := srv.store.AuditBefore(1<<62, 50)
	found := false
	for _, e := range entries {
		if e.Action == "maintenance.settings" && e.Actor == "mcp:maint" {
			found = true
		}
	}
	if !found {
		t.Errorf("no maintenance.settings audit by mcp:maint in %+v", entries)
	}
}

// Some plans stay the operator's whatever the token: fog's own (a
// self-update) and a config change that changes an app's access.
func TestMCPApproveRefusesWhatStaysInTheUI(t *testing.T) {
	t.Parallel()

	srv, h := newTestServer(t)
	c := setup(t, h)
	maint := createMCPTokenWith(t, h, c, "maint", true)

	planned := func(app string, p maintenance.Plan) *store.Case {
		t.Helper()
		cs, err := srv.store.CreateCase(app, "fix", "t", "", maintenance.StatusPlanned, "alice")
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(p)
		if err := srv.store.SetCasePlan(cs.ID, string(b)); err != nil {
			t.Fatal(err)
		}
		return cs
	}

	self := planned(maintenance.FogApp, maintenance.Plan{Hash: "h1"})
	if a := mcpTool(t, h, maint.Token, "fog_case_approve", map[string]any{"id": self.ID, "hash": "h1"}); !a.IsError || !strings.Contains(a.Text, "installs a new fog") {
		t.Fatalf("fog's own plan: %+v", a)
	}

	access := planned("", maintenance.Plan{Hash: "h2", Config: &maintenance.ConfigPreview{
		Steps: []maintenance.ConfigStep{{App: "web", Access: false}, {App: "db", Access: true}}}})
	if a := mcpTool(t, h, maint.Token, "fog_case_approve", map[string]any{"id": access.ID, "hash": "h2"}); !a.IsError || !strings.Contains(a.Text, "touches what db runs") {
		t.Fatalf("access-changing config: %+v", a)
	}
	if got, _ := srv.store.CaseByID(access.ID); got.Status != maintenance.StatusPlanned {
		t.Fatalf("refused approval moved the case to %q", got.Status)
	}
}
