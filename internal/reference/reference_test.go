package reference

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/build"
	"gitea.lan/matthew/fog/internal/manual"
	"gitea.lan/matthew/fog/internal/store"
)

func streamInput(t *testing.T) Input {
	t.Helper()
	var m build.RepoManifest
	src := `
docs: {contract: fog-docs/1}
files: {contract: fog-files/1}
signin:
  contract: fog-signin/1
  redirect: /auth/oidc/callback
  roles: [admin, member, guest]
  default: {operator: admin, member: member}
  visitors: {role: guest}
fog-bogus: {}
`
	if err := yaml.Unmarshal([]byte(src), &m); err != nil {
		t.Fatal(err)
	}
	hour := 3
	return Input{
		App:      store.App{ID: 10, Name: "stream", DeployedCommit: "34ca453056c5412c3b75"},
		Title:    "Stream",
		URL:      "https://stream.example",
		Manifest: m,
		Spec: apps.AppSpec{
			Source:         apps.Source{Type: "git", Repo: "https://github.com/fogapp/stream.git"},
			Routes:         []apps.Route{{Port: 80}},
			Processes:      []apps.Process{{Name: "transcoder", Command: []string{"./bin/transcoder"}}},
			Release:        []string{"./bin/rails", "db:prepare"},
			DeployStrategy: "swap",
			Health:         &apps.Health{Path: "/up"},
			UpdatePolicy:   "auto",
			Volumes: []apps.Volume{
				{Name: "storage", Mount: "/rails/storage"},
				{Name: "movies", Mount: "/media/movies", Files: "Content/Movies"},
			},
			Needs:   &apps.Needs{Postgres: &apps.PostgresNeed{Databases: []string{"stream_production"}, Inject: map[string]string{"DATABASE_HOST": "host"}}},
			Backup:  &apps.BackupSpec{Enabled: true, Mode: "delegated", HourUTC: &hour},
			Env:     map[string]string{"STREAM_HOST": "stream.example"},
			Secrets: []string{"SECRET_KEY_BASE"},
			Wants:   []apps.Want{{Offer: "glass/monitoring"}, {Offer: "hook/library"}},
			Connection: &apps.Connection{Port: 80, Offers: []apps.Offer{
				{ID: "library", Title: "Library", Blurb: "Tell Stream about files."},
				{ID: "viewing", Title: "Viewing", Blurb: "Read what's playing."},
			}},
		},
		Connected: []store.Integration{
			{AppID: 10, Provider: "glass", Offer: "monitoring", Env: []string{"GLASS_URL"}, Secrets: []string{"GLASS_API_KEY"}, State: store.IntegrationConnected},
		},
		Consumers:  []store.Integration{{AppID: 4, Provider: "stream", Offer: "library", State: store.IntegrationConnected}},
		AppNames:   map[int64]string{4: "hook"},
		LastBackup: &store.Backup{CreatedAt: "2026-12-10T03:00:12Z", VerifiedAt: "2026-12-10T03:04:00Z"},
	}
}

func page(t *testing.T, pages []manual.Page, path string) string {
	t.Helper()
	for _, p := range pages {
		if p.Path == path {
			return p.Body
		}
	}
	t.Fatalf("no page %s", path)
	return ""
}

func expect(t *testing.T, body string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(body, w) {
			t.Errorf("missing %q in:\n%s", w, body)
		}
	}
}

func TestRunning(t *testing.T) {
	body := page(t, Pages(streamInput(t)), "reference/running")
	expect(t, body,
		"from `https://github.com/fogapp/stream.git`, branch `main`, and runs commit `34ca453056c5`",
		"- https://stream.example, to port 80",
		"People sign in to Stream with fog",
		"| transcoder | `./bin/transcoder` |",
		"fog runs `./bin/rails db:prepare` once",
		"moves traffic to it once it's healthy",
		"asking for `/up`",
		"as soon as fog sees them",
		"| movies | `/media/movies` | Drive: `Content/Movies` |",
		"in `stream_production`",
		"makes its own backup when fog asks",
		"at 03:00 UTC", "Also before each update",
		"newest backup was made at 2026-12-10T03:00:12Z and checked at 2026-12-10T03:04:00Z",
	)
}

func TestEnvironmentNamesButNeverValues(t *testing.T) {
	body := page(t, Pages(streamInput(t)), "reference/environment")
	expect(t, body, "`FOG_API_TOKEN`", "`FLARE_DSN`", "`OIDC_CLIENT_SECRET`", "`DATABASE_HOST`",
		"`GLASS_URL` | Connecting glass › monitoring", "`GLASS_API_KEY` | Connecting glass › monitoring, a credential glass made",
		"`SECRET_KEY_BASE` | A secret", "`STREAM_HOST` | Set in Stream's spec")
	if strings.Contains(body, "stream.example") {
		t.Errorf("a value is on the page:\n%s", body)
	}
	if strings.Contains(body, "SCIM_TOKEN") {
		t.Errorf("SCIM_TOKEN without a scim block:\n%s", body)
	}
}

func TestContractsAndIntegrations(t *testing.T) {
	body := page(t, Pages(streamInput(t)), "reference/fog")
	expect(t, body,
		"Its roles are admin, member, guest.",
		"a fog member is its member and a fog operator is its admin",
		"may visit, as guest",
		"**fog-files/1**: Fog tells Stream when a folder",
		"**fog-docs/1**",
		"**fog-backup/2**",
		"| glass/monitoring | Connected |",
		"| hook/library | Not connected |",
		"**Library** (`stream/library`): Tell Stream about files. Connected now: hook.",
		"**Viewing** (`stream/viewing`): Read what's playing. Nothing is connected to it.",
		"](fog-docs:fog/signin-contract)",
	)
}

func TestAnImageAppHasTheSamePages(t *testing.T) {
	in := Input{App: store.App{Name: "sonarr"}, Title: "sonarr", Spec: apps.AppSpec{Source: apps.Source{Type: "image", Image: "lscr.io/linuxserver/sonarr:4"}}}
	pages := Pages(in)
	if len(pages) != 3 {
		t.Fatalf("%d pages", len(pages))
	}
	expect(t, page(t, pages, "reference/running"), "from the image `lscr.io/linuxserver/sonarr:4`", "has no address", "doesn't back sonarr up", "only when asked")
	for _, p := range pages {
		if p.Audience != "operator" || !strings.HasPrefix(p.Path, Dir) || p.Summary == "" {
			t.Errorf("%+v", p)
		}
	}
}

func TestAPI(t *testing.T) {
	in := streamInput(t)
	in.OpenAPI = []byte(`
openapi: 3.0.1
info: {title: Stream API, version: v1, description: Sign in for a token.}
tags: [{name: Browse, description: What to watch.}, {name: Admin}]
paths:
  /api/v1/movies/{id}:
    parameters: [{$ref: '#/components/parameters/Id'}]
    get:
      tags: [Browse]
      summary: A movie
      parameters:
        - {name: profile, in: header, schema: {type: string, enum: [a, b]}, description: "Whose
            history"}
      responses:
        200: {description: the movie, content: {application/json: {schema: {$ref: '#/components/schemas/Movie'}}}}
        "404": {description: not there}
  /api/v1/admin/scan:
    post:
      tags: [Admin]
      requestBody: {content: {application/json: {schema: {type: array, items: {$ref: '#/components/schemas/Movie'}}}}}
      responses: {"202": {description: started}}
components:
  parameters:
    Id: {name: id, in: path, required: true, schema: {type: string, format: uuid}}
  securitySchemes:
    bearer: {type: http, scheme: bearer}
  schemas:
    Movie:
      type: object
      required: [id]
      properties:
        id: {type: string}
        year: {type: integer, nullable: true, description: When it came out}
`)
	pages := Pages(in)
	var api manual.Page
	for _, p := range pages {
		if p.Path == "reference/api" {
			api = p
		}
	}
	if api.Audience != "member" {
		t.Fatalf("the API is everyone's: %+v", api)
	}
	expect(t, api.Body,
		"Stream API, version v1", "Paths are from https://stream.example.", "Sign in for a token.",
		"- **bearer**: a bearer token in the Authorization header",
		"## Browse\n\nWhat to watch.", "### GET /api/v1/movies/{id}",
		"| `id` | path | string (uuid) | required. |",
		"| `profile` | header | one of a, b | Whose history |",
		"- **200**: the movie, a Movie", "- **404**: not there",
		"## Admin", "### POST /api/v1/admin/scan", "Takes `application/json`, list of Movie.",
		"## Shapes", "### Movie", "| `id` | string | required. |", "| `year` | integer | When it came out. May be null. |",
	)
	if strings.Index(api.Body, "## Browse") > strings.Index(api.Body, "## Admin") {
		t.Error("tags out of the document's order")
	}

	in.OpenAPI = []byte("not: [an, api")
	for _, p := range Pages(in) {
		if p.Path == "reference/api" {
			t.Error("an unreadable document still made a page")
		}
	}
}

func TestDescribe(t *testing.T) {
	for in, want := range map[string]string{
		"Sort by:\n * `title`\n * `year`\n": "Sort by: `title`, `year`",
		":\n  * `a`\n  * `b`":               "`a`, `b`",
		"Plain words.":                      "Plain words.",
	} {
		if got := describe(in); got != want {
			t.Errorf("describe(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestErrorsPage(t *testing.T) {
	in := streamInput(t)
	in.Errors = []manual.ErrorCode{
		{Code: "transcoder-down", Title: "The transcoder isn't running", Explanation: "Nothing that converts can start.", Doc: "troubleshooting#a-film-wont-start"},
		{Code: "scan.failed", Title: "A scan failed"},
	}
	var pg manual.Page
	for _, p := range Pages(in) {
		if p.Path == "reference/errors" {
			pg = p
		}
	}
	if pg.Audience != "member" {
		t.Fatalf("%+v", pg)
	}
	expect(t, pg.Body, "## transcoder-down\n\n**The transcoder isn't running**\n\nNothing that converts can start.\n\n[What to do](../troubleshooting.md#a-film-wont-start)", "## scan.failed")
	if manual.Anchor("scan.failed") != "scan-failed" {
		t.Error("a code's anchor")
	}
}
