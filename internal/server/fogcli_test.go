package server

import (
	"bytes"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/fogcli"
)

// The whole of "fog without a browser", against the real handlers: a new
// server is set up and given a token from the command line, a directory of
// manifests is applied to it, and from then on the directory and the server
// agree — what the server exports applies back to it as no change, a line
// deleted from a manifest is gone from the app, and an app whose manifest
// is deleted goes only when asked.
func TestFogCommandRunsAServerFromADirectory(t *testing.T) {
	s, h := newTestServer(t)
	t.Setenv("DOCKER_SOCK", filepath.Join(t.TempDir(), "none.sock"))
	s.engine = adminEngine(s)
	ts := httptest.NewServer(h)
	defer ts.Close()

	vars := map[string]string{"FOG_URL": ts.URL, "FOG_ADMIN_PASSWORD": "correct horse battery", "FOG_SECRET_PAPERCLIP_SESSION_KEY": "s3cret"}
	fog := func(want int, args ...string) string {
		t.Helper()
		var out, errb bytes.Buffer
		code := fogcli.Run(args, fogcli.Env{Stdout: &out, Stderr: &errb, Getenv: func(k string) string { return vars[k] }})
		if code != want {
			t.Fatalf("fog %s: exit %d, want %d\nstdout: %s\nstderr: %s", strings.Join(args, " "), code, want, &out, &errb)
		}
		return out.String()
	}

	// No token yet: nothing answers but setup.
	fog(fogcli.ExitFailed, "status")
	token := strings.TrimSpace(fog(fogcli.ExitOK, "setup", "--username", "admin", "--token", "ci"))
	if !strings.HasPrefix(token, AdminTokenPrefix) {
		t.Fatalf("setup printed %q", token)
	}
	vars["FOG_TOKEN"] = token
	// The session setup made is signed out again: only the token remains.
	if n, _ := s.store.LiveSessionAddrs(); len(n) != 0 {
		t.Errorf("setup left %d session(s) signed in", len(n))
	}

	dir := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(dir, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const manifest = `name: paperclip
spec:
  source: {type: image, image: "ghcr.io/x/paperclip:1"}
  env: {TZ: Etc/UTC, OLD_FLAG: "1"}
  secrets: [SESSION_KEY]
  volumes: [{name: data, mount: /data}]
  routes: [{port: 8080}]
`
	write("apps/paperclip.fog.yaml", manifest)
	write("settings.yaml", "server_name: attic\n")

	if out := fog(fogcli.ExitChanges, "diff", "-f", dir); !strings.Contains(out, "paperclip: new") || !strings.Contains(out, "~ server_name") {
		t.Errorf("first diff:\n%s", out)
	}
	if _, err := s.store.AppByName("paperclip"); err == nil {
		t.Fatal("diff created the app")
	}
	fog(fogcli.ExitOK, "apply", "-f", dir, "--no-deploy")
	if out := fog(fogcli.ExitOK, "diff", "-f", dir); !strings.Contains(out, "paperclip: unchanged") || !strings.Contains(out, "settings: unchanged") {
		t.Errorf("diff after apply:\n%s", out)
	}
	app, _ := s.store.AppByName("paperclip")
	if out := fog(fogcli.ExitOK, "status"); !strings.Contains(out, "attic: fog") || !strings.Contains(out, "paperclip") || !strings.Contains(out, "never deployed") {
		t.Errorf("status:\n%s", out)
	}

	// What the server exports is what it has: applying it changes nothing.
	exported := t.TempDir()
	fog(fogcli.ExitOK, "export", "-o", exported)
	fog(fogcli.ExitOK, "diff", "-f", exported)

	// A line deleted from the manifest is gone from the app.
	write("apps/paperclip.fog.yaml", strings.Replace(manifest, `, OLD_FLAG: "1"`, "", 1))
	if out := fog(fogcli.ExitChanges, "diff", "-f", dir); !strings.Contains(out, "- env OLD_FLAG") {
		t.Errorf("diff of a deleted line:\n%s", out)
	}
	fog(fogcli.ExitOK, "apply", "-f", dir, "--no-deploy")
	if spec, _ := apps.LatestSpec(s.store, app.ID); spec.Env["OLD_FLAG"] != "" || spec.Env["TZ"] != "Etc/UTC" {
		t.Errorf("env after apply = %v", spec.Env)
	}

	// An app whose manifest is deleted stays until --prune says otherwise.
	os.Remove(filepath.Join(dir, "apps", "paperclip.fog.yaml"))
	fog(fogcli.ExitOK, "apply", "-f", dir, "--no-deploy")
	if _, err := s.store.AppByName("paperclip"); err != nil {
		t.Fatal("an apply without --prune deleted the app")
	}
	if out := fog(fogcli.ExitChanges, "diff", "-f", dir, "--prune"); !strings.Contains(out, "paperclip: deleted") {
		t.Errorf("diff --prune:\n%s", out)
	}
	fog(fogcli.ExitOK, "apply", "-f", dir, "--no-deploy", "--prune")
	if _, err := s.store.AppByName("paperclip"); err == nil {
		t.Error("apply --prune left the app")
	}
}
