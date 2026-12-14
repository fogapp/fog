package fogcli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// stub is a fog that records what it was asked and answers from a script.
type stub struct {
	mu      sync.Mutex
	applied []map[string]any
	deploys []string // one JSON deploy status per poll; the last repeats
	polls   int
	// docker is one JSON GET /admin/v1/docker answer per poll, the last
	// repeating; none means a server with Docker.
	docker      []string
	dockerPolls int
	installs    int
}

func (s *stub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer fogadm_test" {
		http.Error(w, `{"error":"admin token required"}`, http.StatusUnauthorized)
		return
	}
	switch {
	case r.Method == "GET" && r.URL.Path == "/admin/v1":
		if len(s.docker) > 0 {
			io.WriteString(w, `{"contract":"fog-admin/1","docker":false}`)
		} else {
			io.WriteString(w, `{"contract":"fog-admin/1","docker":true}`)
		}
	case r.Method == "GET" && r.URL.Path == "/admin/v1/docker":
		if len(s.docker) == 0 {
			io.WriteString(w, `{"available":true,"install":{"lines":[]}}`)
			return
		}
		i := min(s.dockerPolls, len(s.docker)-1)
		s.dockerPolls++
		io.WriteString(w, s.docker[i])
	case r.Method == "POST" && r.URL.Path == "/admin/v1/docker/install":
		s.installs++
		w.WriteHeader(http.StatusAccepted)
		io.WriteString(w, `{"ok":true}`)
	case r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/admin/v1/apps/"):
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		json.Unmarshal(raw, &body)
		s.applied = append(s.applied, body)
		io.WriteString(w, `{"changed":true,"changes":[],"secretsChanged":[],"deploying":true}`)
	case r.Method == "GET" && r.URL.Path == "/admin/v1/docs":
		io.WriteString(w, `{"sources":[{"source":"fog","title":"Fog","commit":"v0.15.20","authored":true,"pages":[{"path":"backup-contract","title":"fog-backup/2","summary":"Backups."}]},`+
			`{"source":"stream","title":"Stream","commit":"34ca453056c5412c","authored":true,"pages":[{"path":"troubleshooting","title":"Troubleshooting","summary":"When it goes wrong."}],"problems":["there is no task in tasks/"]}]}`)
	case r.Method == "GET" && r.URL.Path == "/admin/v1/docs/search":
		if r.URL.Query().Get("q") != "film start" || r.URL.Query().Get("source") != "stream" {
			io.WriteString(w, `{"hits":[]}`)
			return
		}
		io.WriteString(w, `{"hits":[{"source":"stream","path":"troubleshooting","title":"Troubleshooting","heading":"A film won't start","anchor":"a-film-wont-start","snippet":"The transcoder isn't running."}]}`)
	case r.Method == "GET" && r.URL.Path == "/admin/v1/docs/stream/troubleshooting":
		io.WriteString(w, `{"source":{"source":"stream","title":"Stream","commit":"34ca453056c5412c"},"page":{"path":"troubleshooting","title":"Troubleshooting","summary":"When it goes wrong.",`+
			`"body":"## A film won't start\n\nThe transcoder.\n\n## Playback stutters\n\nSlow.\n"}}`)
	case r.Method == "GET" && r.URL.Path == "/admin/v1/docs/stream/reference/errors":
		io.WriteString(w, `{"page":{"path":"reference/errors","body":"What the codes mean.\n\n## library\n\n**Something about libraries**\n\n## library-unreadable\n\n**A library's folder can't be read**\n\nUsually a share that isn't mounted.\n\n[What to do](../troubleshooting.md#a-library-is-empty)\n"}}`)
	case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/deploy"):
		i := min(s.polls, len(s.deploys)-1)
		s.polls++
		io.WriteString(w, s.deploys[i])
	default:
		http.NotFound(w, r)
	}
}

func runStub(t *testing.T, s *stub, vars map[string]string, args ...string) (int, string) {
	t.Helper()
	ts := httptest.NewServer(s)
	defer ts.Close()
	if vars == nil {
		vars = map[string]string{}
	}
	vars["FOG_URL"], vars["FOG_TOKEN"] = ts.URL, "fogadm_test"
	var out bytes.Buffer
	code := Run(args, Env{Stdout: &out, Stderr: &out, Getenv: func(k string) string { return vars[k] }, PollEvery: time.Millisecond})
	return code, out.String()
}

func manifestDir(t *testing.T, name, body string) string {
	t.Helper()
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "apps"), 0o755)
	if err := os.WriteFile(filepath.Join(dir, "apps", name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

const hostApp = `spec:
  source: {type: image, image: "x:1"}
  secrets: [API_KEY, DB_PASSWORD, UNSET]
  volumes: [{name: media, mount: /media, host: /mnt/tank}]
  acknowledgeHostAccess: [/mnt/tank]
`

// Secrets reach the server from the secrets file first and the environment
// second, and only the ones the manifest names; one with no value anywhere
// is not sent, so the server keeps what it has. What a manifest acknowledges
// is stated to the server only when --acknowledge says the operator read it.
func TestApplySendsSecretsAndAcknowledgementsOnlyWhenTold(t *testing.T) {
	dir := manifestDir(t, "media-server.fog.yaml", hostApp)
	secrets := filepath.Join(t.TempDir(), "secrets.env")
	os.WriteFile(secrets, []byte("# comment\nmedia-server.API_KEY=from-file\nother.API_KEY=nope\n"), 0o600)
	vars := map[string]string{"FOG_SECRET_MEDIA_SERVER_API_KEY": "from-env", "FOG_SECRET_MEDIA_SERVER_DB_PASSWORD": "pw", "FOG_SECRET_MEDIA_SERVER_OTHER": "unnamed"}

	s := &stub{}
	if code, out := runStub(t, s, vars, "apply", "-f", dir, "--secrets-file", secrets); code != ExitOK {
		t.Fatalf("apply: exit %d\n%s", code, out)
	}
	if code, out := runStub(t, s, vars, "apply", "-f", dir, "--acknowledge", "--no-deploy"); code != ExitOK {
		t.Fatalf("apply --acknowledge: exit %d\n%s", code, out)
	}
	first, second := s.applied[0], s.applied[1]
	got := first["secrets"].(map[string]any)
	if len(got) != 2 || got["API_KEY"] != "from-file" || got["DB_PASSWORD"] != "pw" {
		t.Errorf("secrets sent = %v", got)
	}
	if _, sent := first["acknowledge"]; sent || first["deploy"] != true {
		t.Errorf("first apply sent acknowledge = %v, deploy = %v", first["acknowledge"], first["deploy"])
	}
	ack, _ := second["acknowledge"].(map[string]any)
	if paths, _ := ack["hostAccess"].([]any); len(paths) != 1 || paths[0] != "/mnt/tank" || second["deploy"] != false {
		t.Errorf("second apply sent acknowledge = %v, deploy = %v", second["acknowledge"], second["deploy"])
	}
	if m := first["manifest"].(map[string]any); m["name"] != "media-server" {
		t.Errorf("manifest name = %v", m["name"])
	}
}

// --wait is over when the deploy this apply started has finished, and says
// how it went. A deploy that finished before the apply is an earlier one:
// taking it for this one would call a deploy done before it had begun.
func TestApplyWaitFollowsItsOwnDeploy(t *testing.T) {
	dir := manifestDir(t, "paperclip.fog.yaml", "spec:\n  source: {type: image, image: \"x:1\"}\n")
	old := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	soon := time.Now().Add(time.Minute).UTC().Format(time.RFC3339)

	s := &stub{deploys: []string{
		`{"current":{"running":false},"last":{"status":"failed","finishedAt":"` + old + `"}}`,
		`{"current":{"running":true,"stage":"pull"},"last":{"status":"failed","finishedAt":"` + old + `"}}`,
		`{"current":{"running":false},"last":{"status":"succeeded","finishedAt":"` + soon + `"}}`,
	}}
	if code, out := runStub(t, s, nil, "apply", "-f", dir, "--wait"); code != ExitOK || !strings.Contains(out, "paperclip: deployed") || s.polls != 3 {
		t.Errorf("exit %d after %d polls\n%s", code, s.polls, out)
	}

	s = &stub{deploys: []string{
		`{"current":{"running":false},"last":{"status":"failed","finishedAt":"` + soon + `","logTail":"pull access denied\n","diagnosis":{"title":"The image could not be pulled","fix":"Check its name"}}}`,
	}}
	code, out := runStub(t, s, nil, "apply", "-f", dir, "--wait")
	if code != ExitFailed || !strings.Contains(out, "The image could not be pulled") || !strings.Contains(out, "pull access denied") {
		t.Errorf("exit %d\n%s", code, out)
	}
}

// A manifest is named for its app. One saying another name is not applied
// to either: the command stops before it has asked the server anything.
func TestApplyRefusesAManifestNamedForAnotherApp(t *testing.T) {
	dir := manifestDir(t, "paperclip.fog.yaml", "name: notebook\nspec:\n  source: {type: image, image: \"x:1\"}\n")
	s := &stub{}
	if code, out := runStub(t, s, nil, "apply", "-f", dir); code != ExitFailed || len(s.applied) != 0 || !strings.Contains(out, "notebook") {
		t.Errorf("exit %d, %d applied\n%s", code, len(s.applied), out)
	}
	if code, _ := runStub(t, s, nil, "apply", "-f", t.TempDir()); code != ExitFailed {
		t.Errorf("an empty directory: exit %d", code)
	}
}

// A server without Docker is said to be one before anything is applied,
// and "fog docker install" follows fog's own install of it to the end.
func TestDockerIsAskedForBeforeAnApplyAndInstalledOnRequest(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "apps"), 0o755)
	os.WriteFile(filepath.Join(dir, "apps", "notes.fog.yaml"), []byte("name: notes\nspec:\n  source: {type: image, image: \"x/notes:1\"}\n"), 0o644)

	const none = `{"available":false,"install":{"supported":true,"lines":[]}}`
	s := &stub{docker: []string{none}}
	code, out := runStub(t, s, nil, "apply", "-f", dir)
	if code != ExitFailed || !strings.Contains(out, "fog docker install") || len(s.applied) != 0 {
		t.Errorf("apply without Docker: exit %d, %d applied\n%s", code, len(s.applied), out)
	}
	// Saving without deploying needs no Docker.
	if code, out := runStub(t, s, nil, "apply", "-f", dir, "--no-deploy"); code != ExitOK || len(s.applied) != 1 {
		t.Errorf("apply --no-deploy without Docker: exit %d\n%s", code, out)
	}
	if code, out := runStub(t, s, nil, "docker"); code != ExitFailed || !strings.Contains(out, "isn't running") {
		t.Errorf("docker on a server without it: exit %d\n%s", code, out)
	}

	s = &stub{docker: []string{
		none,
		`{"available":false,"install":{"supported":true,"running":true,"lines":["fetching"]}}`,
		`{"available":false,"install":{"supported":true,"running":true,"lines":["fetching","installing"]}}`,
		`{"available":true,"install":{"supported":true,"done":true,"lines":["fetching","installing","done"]}}`,
	}}
	code, out = runStub(t, s, nil, "docker", "install")
	if code != ExitOK || s.installs != 1 || strings.Count(out, "fetching") != 1 || !strings.Contains(out, "installing") || !strings.Contains(out, "Docker is running.") {
		t.Errorf("docker install: exit %d, %d installs\n%s", code, s.installs, out)
	}

	s = &stub{docker: []string{none, `{"available":false,"install":{"supported":true,"done":true,"error":"exit status 1","lines":["E: no"]}}`}}
	if code, out := runStub(t, s, nil, "docker", "install"); code != ExitFailed || !strings.Contains(out, "exit status 1") {
		t.Errorf("a failed install: exit %d\n%s", code, out)
	}

	// A server that has it is left alone.
	s = &stub{}
	if code, out := runStub(t, s, nil, "docker", "install"); code != ExitOK || s.installs != 0 {
		t.Errorf("docker install where it runs: exit %d, %d installs\n%s", code, s.installs, out)
	}
}

func TestDocs(t *testing.T) {
	code, out := runStub(t, &stub{}, nil, "docs")
	if code != ExitOK || !strings.Contains(out, "fog              1 pages  fog's own pages") || !strings.Contains(out, "stream           1 pages  its manual and fog's reference") {
		t.Errorf("docs: %d\n%s", code, out)
	}
	code, out = runStub(t, &stub{}, nil, "docs", "stream")
	if code != ExitOK || !strings.Contains(out, "Stream, read from 34ca453056c5") || !strings.Contains(out, "troubleshooting") || !strings.Contains(out, "! there is no task in tasks/") {
		t.Errorf("docs stream: %d\n%s", code, out)
	}
	if code, out := runStub(t, &stub{}, nil, "docs", "nope"); code != ExitFailed || !strings.Contains(out, `no manual called "nope"`) {
		t.Errorf("an unknown manual: %d\n%s", code, out)
	}
	code, out = runStub(t, &stub{}, nil, "docs", "stream", "troubleshooting#playback-stutters")
	if code != ExitOK || !strings.HasPrefix(out, "## Playback stutters\n\nSlow.") || strings.Contains(out, "film") {
		t.Errorf("one part: %d\n%s", code, out)
	}
	code, out = runStub(t, &stub{}, nil, "docs", "stream", "troubleshooting")
	if code != ExitOK || !strings.HasPrefix(out, "# Troubleshooting\n\nWhen it goes wrong.\n\n## A film") {
		t.Errorf("a page: %d\n%s", code, out)
	}
	code, out = runStub(t, &stub{}, nil, "docs", "-q", "film start", "stream")
	if code != ExitOK || !strings.Contains(out, "Troubleshooting › A film won't start") || !strings.Contains(out, "fog docs stream troubleshooting#a-film-wont-start") {
		t.Errorf("search: %d\n%s", code, out)
	}
}

func TestExplain(t *testing.T) {
	code, out := runStub(t, &stub{}, nil, "explain", "stream/library-unreadable-movies")
	if code != ExitOK || !strings.HasPrefix(out, "## library-unreadable\n") || !strings.Contains(out, "share that isn't mounted") ||
		!strings.Contains(out, "(fog docs stream troubleshooting#a-library-is-empty)") {
		t.Errorf("explain an issue's id: %d\n%s", code, out)
	}
	if code, out := runStub(t, &stub{}, nil, "explain", "stream/nope"); code != ExitFailed || !strings.Contains(out, `no code "nope"`) {
		t.Errorf("an unknown code: %d\n%s", code, out)
	}
	if code, out := runStub(t, &stub{}, nil, "explain", "glass/x"); code != ExitFailed || !strings.Contains(out, "glass has no error codes") {
		t.Errorf("an app without codes: %d\n%s", code, out)
	}
	if code, _ := runStub(t, &stub{}, nil, "explain", "nocode"); code != ExitOK {
		t.Errorf("usage: %d", code)
	}
}

func TestDocsCheck(t *testing.T) {
	repo := t.TempDir()
	write := func(name, body string) {
		p := filepath.Join(repo, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(body), 0o644)
	}
	page := func(title, extra, body string) string {
		return "---\ntitle: " + title + "\nsummary: s\n" + extra + "---\n" + body
	}
	run := func(args ...string) (int, string) {
		var out bytes.Buffer
		code := Run(append([]string{"docs-check"}, args...), Env{Stdout: &out, Stderr: &out, Getenv: func(string) string { return "" }})
		return code, out.String()
	}

	if code, out := run(repo); code != ExitFailed || !strings.Contains(out, "no fog.yaml") {
		t.Errorf("no fog.yaml: %d %s", code, out)
	}
	write("fog.yaml", "docs: {contract: fog-docs/1, errors: manual/errors.yaml}\n")
	write("manual/overview.md", page("X", "", "x\n"))
	write("manual/tasks/a.md", page("A", "", "Please do it!\n"))
	write("manual/troubleshooting.md", page("T", "", "## It breaks\n\nFix it.\n"))
	code, out := run(repo)
	if code != ExitOK || !strings.Contains(out, "manual: bronze, 3 pages") || !strings.Contains(out, "silver fog.yaml names an errors file") ||
		!strings.Contains(out, "silver tasks/a.md names no routes") || !strings.Contains(out, `gold   tasks/a.md: says "please"`) {
		t.Errorf("bronze: %d\n%s", code, out)
	}
	if code, out := run("-min", "silver", repo); code != ExitFailed || !strings.Contains(out, "the manual is bronze, under silver") {
		t.Errorf("-min silver: %d\n%s", code, out)
	}
	write("manual/errors.yaml", "errors: [{code: it-breaks, title: It breaks, doc: troubleshooting#it-breaks}]\n")
	write("manual/tasks/a.md", page("A", "routes: [\"/a\"]\n", "Do it.\n"))
	if code, out := run("-min", "gold", repo); code != ExitOK || !strings.Contains(out, "manual: gold") {
		t.Errorf("gold: %d\n%s", code, out)
	}
	if code, _ := run("-min", "platinum", repo); code != ExitFailed {
		t.Error("an unknown level")
	}
}
