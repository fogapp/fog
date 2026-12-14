package maintenance

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gitea.lan/matthew/fog/internal/vault"
)

func TestGuessingWhereAPatchGoesUpstream(t *testing.T) {
	for repo, want := range map[string]Contrib{
		"git@github.com:fogapp/fin.git":              {Forge: "github", APIBase: "https://api.github.com", Upstream: "fogapp/fin"},
		"https://github.com/fogapp/fin":              {Forge: "github", APIBase: "https://api.github.com", Upstream: "fogapp/fin"},
		"ssh://git@gitea.lan:2222/matthew/glass.git": {Forge: "gitea", APIBase: "https://gitea.lan/api/v1", Upstream: "matthew/glass"},
		"http://gitea.lan/matthew/glass.git":         {Forge: "gitea", APIBase: "https://gitea.lan/api/v1", Upstream: "matthew/glass"},
	} {
		got := guessContrib(repo)
		if got.Forge != want.Forge || got.APIBase != want.APIBase || got.Upstream != want.Upstream || !got.Guessed {
			t.Errorf("%s: %+v", repo, got)
		}
	}
}

// A patch goes upstream on its own: onto upstream's head, without fog's
// trailers, pushed to the fork, a pull request opened, the patch marked
// proposed. When upstream merges it, the next restack drops it.
func TestAPatchIsProposedUpstreamAndLeavesWhenMerged(t *testing.T) {
	ctx := context.Background()
	g := newGitFixture(t)
	unlock := g.b.Downstream.Lock("fin")
	stack, _ := OpenStack(ctx, g.b, *g.app, g.spec)
	stack.Apply(ctx, "--- a/app.py\n+++ b/app.py\n@@ -1 +1 @@\n-a = 1\n+a = 2\n", "Fix a\n\nIt was wrong.\n\nFog-Case: 7\nFixes-Error: flare:x", "")
	unlock()
	g.b.RefreshUpstream(ctx, "fin", g.origin, "main", "")

	fork := filepath.Join(t.TempDir(), "fork.git")
	exec.Command("git", "init", "--bare", "--quiet", fork).Run()
	var asked map[string]string
	var auth string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/repos/up/fin/pulls" {
			http.NotFound(w, r)
			return
		}
		auth = r.Header.Get("Authorization")
		json.NewDecoder(r.Body).Decode(&asked)
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{"html_url":"https://gitea.example/up/fin/pulls/3"}`))
	}))
	defer api.Close()
	raw, _ := json.Marshal(storedContrib{Contrib: Contrib{Forge: "gitea", APIBase: api.URL + "/api/v1", Upstream: "up/fin", Fork: "me/fin", PushURL: fork, User: "me"}, Token: "tok"})
	(vault.Secrets{Store: g.c.Store, Vault: g.c.Vault}).Put(g.app.ID, secretContrib, string(raw))

	patches, _ := stack.Patches(ctx)
	u := Upstreamer{Config: g.c}
	prop, err := u.Propose(ctx, g.b, g.app, g.spec, patches[0].SHA, "op")
	if err != nil {
		t.Fatal(err)
	}
	if prop.URL != "https://gitea.example/up/fin/pulls/3" || auth != "token tok" || asked["base"] != "main" || asked["head"] != "me:"+prop.Branch || asked["title"] != "Fix a" {
		t.Fatalf("proposal = %+v, asked %v, auth %q", prop, asked, auth)
	}
	if !strings.Contains(asked["body"], "It was wrong.") {
		t.Fatalf("body = %q", asked["body"])
	}
	msg, _ := exec.Command("git", "-C", fork, "log", "-1", "--format=%B", prop.Branch).Output()
	if strings.Contains(string(msg), "Fog-Case") || strings.Contains(string(msg), "Fixes-Error") || !strings.Contains(string(msg), "It was wrong.") {
		t.Fatalf("the fork got %q", msg)
	}
	patches, _ = stack.Patches(ctx)
	if patches[0].Status != "proposed" || patches[0].Detail != prop.URL {
		t.Fatalf("patch = %+v", patches[0])
	}

	// Upstream merges it.
	g.git("fetch", "--quiet", fork, prop.Branch)
	g.git("merge", "--quiet", "--ff-only", "FETCH_HEAD")
	if _, err := Restack(ctx, g.engine(), g.app, g.spec, "op", true); err != nil {
		t.Fatal(err)
	}
	if stack.Patched(ctx) {
		t.Fatal("the merged patch stayed in the stack")
	}
}

// With a token and no fork named, the first proposal has the forge make the
// fork, pushes there, and remembers it. A forge that refuses because the
// account already holds the fork is asked which one, and that one is used.
func TestProposingMakesOrFindsTheForkItNeeds(t *testing.T) {
	for name, exists := range map[string]bool{"made": false, "found": true} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			g := newGitFixture(t)
			unlock := g.b.Downstream.Lock("fin")
			stack, _ := OpenStack(ctx, g.b, *g.app, g.spec)
			stack.Apply(ctx, "--- a/app.py\n+++ b/app.py\n@@ -1 +1 @@\n-a = 1\n+a = 2\n", "Fix a", "")
			unlock()
			g.b.RefreshUpstream(ctx, "fin", g.origin, "main", "")

			fork := filepath.Join(t.TempDir(), "fork.git")
			exec.Command("git", "init", "--bare", "--quiet", fork).Run()
			repo, _ := json.Marshal(map[string]any{"full_name": "me/fin", "clone_url": fork, "fork": true, "owner": map[string]string{"login": "me"}, "parent": map[string]string{"full_name": "up/fin"}})
			var asked map[string]string
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "POST /api/v1/repos/up/fin/forks":
					if exists {
						w.WriteHeader(http.StatusConflict)
						w.Write([]byte(`{"message":"repository is already forked by user"}`))
						return
					}
					w.WriteHeader(http.StatusAccepted)
					w.Write(repo)
				case "GET /api/v1/user":
					w.Write([]byte(`{"login":"me"}`))
				case "GET /api/v1/repos/me/fin":
					w.Write(repo)
				case "POST /api/v1/repos/up/fin/pulls":
					json.NewDecoder(r.Body).Decode(&asked)
					w.WriteHeader(http.StatusCreated)
					w.Write([]byte(`{"html_url":"https://gitea.example/up/fin/pulls/3"}`))
				default:
					http.NotFound(w, r)
				}
			}))
			defer api.Close()
			if _, err := g.c.SaveContrib(g.app.ID, g.origin, ContribUpdate{Forge: "gitea", APIBase: api.URL + "/api/v1", Upstream: "up/fin", Token: ptr("tok")}); err != nil {
				t.Fatal(err)
			}

			patches, _ := stack.Patches(ctx)
			prop, err := Upstreamer{Config: g.c}.Propose(ctx, g.b, g.app, g.spec, patches[0].SHA, "op")
			if err != nil {
				t.Fatal(err)
			}
			if asked["head"] != "me:"+prop.Branch {
				t.Fatalf("asked %v", asked)
			}
			if out, err := exec.Command("git", "-C", fork, "rev-parse", prop.Branch).Output(); err != nil || strings.TrimSpace(string(out)) != prop.Commit {
				t.Fatalf("the fork has %q, %v", out, err)
			}
			if got, _ := g.c.LoadContrib(g.app.ID, g.origin); got.Fork != "me/fin" || got.PushURL != fork || got.User != "me" || !got.TokenSet {
				t.Fatalf("remembered %+v", got)
			}
		})
	}
}

func TestContribSettingsAreCheckedAndKeepTheirToken(t *testing.T) {
	c := testConfig(t)
	app, _ := c.Store.CreateApp("fin")
	repo := "git@github.com:fogapp/fin.git"
	if got, _ := c.LoadContrib(app.ID, repo); !got.Guessed || got.Upstream != "fogapp/fin" {
		t.Fatalf("guess = %+v", got)
	}
	good := ContribUpdate{Forge: "github", APIBase: "https://api.github.com", Upstream: "fogapp/fin", Fork: "me/fin", PushURL: "https://github.com/me/fin.git", Token: ptr("t")}
	for _, bad := range []func(u *ContribUpdate){
		func(u *ContribUpdate) { u.Forge = "gitlab" },
		func(u *ContribUpdate) { u.Fork = "me" },
		func(u *ContribUpdate) { u.PushURL = "https://me:pw@github.com/me/fin.git" },
		func(u *ContribUpdate) { u.PushURL = "" },
	} {
		u := good
		bad(&u)
		if _, err := c.SaveContrib(app.ID, repo, u); err == nil {
			t.Errorf("%+v was taken", u)
		}
	}
	if got, err := c.SaveContrib(app.ID, repo, good); err != nil || !got.TokenSet || got.Guessed {
		t.Fatalf("save = %+v, %v", got, err)
	}
	good.Token = nil
	if got, _ := c.SaveContrib(app.ID, repo, good); !got.TokenSet {
		t.Fatal("saving without a token dropped the stored one")
	}
	// The fork is fog's to make when none is named.
	good.Fork, good.PushURL = "", ""
	if got, err := c.SaveContrib(app.ID, repo, good); err != nil || got.Fork != "" || !got.TokenSet {
		t.Fatalf("save without a fork = %+v, %v", got, err)
	}
}
