package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/backup"
	"gitea.lan/matthew/fog/internal/catalog"
	"gitea.lan/matthew/fog/internal/store"
)

func guideOf(t *testing.T, h http.Handler, c *http.Cookie) setupGuideView {
	t.Helper()
	w := do(t, h, "GET", "/api/setup/guide", "", withCookie(c))
	if w.Code != http.StatusOK {
		t.Fatalf("guide: %d %s", w.Code, w.Body)
	}
	var g setupGuideView
	if err := json.Unmarshal(w.Body.Bytes(), &g); err != nil {
		t.Fatal(err)
	}
	return g
}

// The guide opens with the first account, is picked up where it was left,
// and closes for good.
func TestSetupGuideOpensResumesAndCloses(t *testing.T) {
	t.Parallel()
	s, h := newTestServer(t)
	open := func() bool {
		var st setupStatus
		json.Unmarshal(do(t, h, "GET", "/api/setup/status", "").Body.Bytes(), &st)
		return st.Guide
	}
	if open() {
		t.Error("no guide before there is an account: setup itself comes first")
	}
	c := setup(t, h)
	if !open() {
		t.Fatal("the guide should open once there is an account")
	}
	if hour, _ := s.store.GetSetting(backup.SettingBackupHourUTC); hour == "" {
		t.Error("a new server's nightly backups aren't scheduled")
	}
	if w := do(t, h, "PUT", "/api/setup/guide", `{"screen":"uses","packs":["video"]}`, withCookie(c)); w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	if g := guideOf(t, h, c); g.Screen != "uses" || !slices.Equal(g.Packs, []string{"video"}) {
		t.Errorf("picked up at %+v", g)
	}
	// Moving on without saying what is chosen keeps it.
	do(t, h, "PUT", "/api/setup/guide", `{"screen":"extras"}`, withCookie(c))
	if g := guideOf(t, h, c); g.Screen != "extras" || len(g.Packs) != 1 {
		t.Errorf("after moving on: %+v", g)
	}
	if w := do(t, h, "PUT", "/api/setup/guide", `{"screen":"nowhere"}`, withCookie(c)); w.Code != http.StatusBadRequest {
		t.Errorf("a screen there isn't: %d", w.Code)
	}
	if w := do(t, h, "GET", "/api/setup/guide", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("the guide is the operator's: %d", w.Code)
	}
	if w := do(t, h, "POST", "/api/setup/guide/finish", "", withCookie(c)); w.Code != http.StatusOK {
		t.Fatalf("finish: %d %s", w.Code, w.Body)
	}
	if open() {
		t.Error("the guide is still open")
	}
	for _, r := range [][2]string{{"PUT", "/api/setup/guide"}, {"POST", "/api/setup/guide/install"}} {
		if w := do(t, h, r[0], r[1], `{"screen":"uses"}`, withCookie(c)); w.Code != http.StatusConflict {
			t.Errorf("%s %s once finished: %d, want 409", r[0], r[1], w.Code)
		}
	}
	if v, _ := s.store.GetSetting(store.SettingSetupGuide); v != "" {
		t.Errorf("left behind: %q", v)
	}
}

const guideApp = `
id: %s
title: %s
description: d
category: c
icon: i
spec:
  source: {type: image, image: %s}
  routes: [{port: 80}]
`

// guideServer is a server whose one catalog has apps and packs of them.
func guideServer(t *testing.T) (*Server, http.Handler, *http.Cookie) {
	t.Helper()
	s, h := newTestServer(t)
	s.engine = &apps.Engine{Store: s.store, Vault: s.vault}
	name := catalog.DefaultRemotes[0].Name
	fsys := fstest.MapFS{
		name + "/catalog.yaml": {Data: []byte("format: fog-catalog/1\nname: " + name + "\n")},
		name + "/packs.yaml": {Data: []byte(`
packs:
  - {id: video, title: Watch videos, blurb: b, apps: [stream, hook]}
  - {id: books, title: Read books, blurb: b, apps: [orbit, hook]}
  - {id: ai, title: Enable AI, blurb: b, apps: [think], extra: true}
`)},
	}
	for _, id := range []string{"stream", "hook", "orbit", "think"} {
		fsys[name+"/apps/"+id+"/app.yaml"] = &fstest.MapFile{Data: []byte(strings.ReplaceAll(guideApp, "%s", id))}
	}
	s.catalogs.Seed = fsys
	s.catalogs.SetRemotes(catalog.DefaultRemotes[:1])
	return s, h, setup(t, h)
}

func installBody(packs string, ids ...string) string {
	var out []string
	for _, id := range ids {
		out = append(out, `"`+id+`":{"spec":{"source":{"type":"image","image":"`+id+`"},"routes":[{"port":80}]}}`)
	}
	return `{"packs":[` + packs + `],"apps":{` + strings.Join(out, ",") + `}}`
}

// The packs' apps are created once each and queued in order; asking again
// with more adds only what is new.
func TestSetupGuideInstalls(t *testing.T) {
	t.Parallel()
	s, h, c := guideServer(t)
	post := func(body string) int {
		w := do(t, h, "POST", "/api/setup/guide/install", body, withCookie(c))
		if w.Code != http.StatusOK {
			t.Logf("install: %s", w.Body)
		}
		return w.Code
	}
	if code := post(installBody(`"video"`, "stream")); code != http.StatusBadRequest {
		t.Fatalf("hook isn't in the request: %d", code)
	}
	if list, _ := s.store.ListApps(); len(list) != 0 {
		t.Fatalf("a refused request installed %+v", list)
	}
	if code := post(installBody(`"video","books"`, "stream", "hook", "orbit", "think")); code != http.StatusOK {
		t.Fatalf("install: %d", code)
	}
	if job := s.loadSetupJob(); !slices.Equal(job.Deploy, []string{"stream", "hook", "orbit"}) || !slices.Equal(job.Connect, job.Deploy) {
		t.Fatalf("queued %+v", job)
	}
	if _, err := s.store.AppByName("think"); err == nil {
		t.Error("an app no chosen pack names was installed")
	}
	g := guideOf(t, h, c)
	want := []setupGuideApp{{"stream", guideAppInstalling}, {"hook", guideAppWaiting}, {"orbit", guideAppWaiting}}
	if !slices.Equal(g.Progress, want) {
		t.Errorf("progress = %+v", g.Progress)
	}

	// AI, a screen later. The three already there need nothing said of them.
	if code := post(installBody(`"video","books","ai"`, "think")); code != http.StatusOK {
		t.Fatalf("install more: %d", code)
	}
	if job := s.loadSetupJob(); !slices.Equal(job.Deploy, []string{"stream", "hook", "orbit", "think"}) {
		t.Errorf("queued %v", job.Deploy)
	}
	if g := guideOf(t, h, c); len(g.Apps) != 4 {
		t.Errorf("apps = %v", g.Apps)
	}

	// Deployed, or not: each leaves the queue, and says which it was.
	s.store.SetSetting(settingSetupJob, "")
	a, _ := s.store.AppByName("stream")
	s.store.SetAppCurrentRev(a.ID, 1)
	if g := guideOf(t, h, c); g.Progress[0].State != guideAppRunning || g.Progress[1].State != guideAppFailed {
		t.Errorf("after the queue: %+v", g.Progress)
	}
}

// An app from a catalog that isn't fog's own is created held, whatever the
// request says, and never queued to deploy.
func TestSetupGuideHoldsSomebodyElsesApps(t *testing.T) {
	t.Parallel()
	s, h, c := guideServer(t)
	// Anyone's catalog is read from its clone: give it one.
	repo := filepath.Join(s.catalogs.Dir, "builds", "theirs", "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	for p, f := range s.catalogs.Seed.(fstest.MapFS) {
		_, p, _ = strings.Cut(p, "/")
		os.MkdirAll(filepath.Dir(filepath.Join(repo, p)), 0o755)
		if err := os.WriteFile(filepath.Join(repo, p), f.Data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s.catalogs.SetRemotes([]catalog.Remote{{Name: "theirs", URL: "https://example.com/theirs.git", Branch: "main"}})
	if e := s.catalogs.Entries(); len(e) != 4 || e[0].Trusted {
		t.Fatalf("the catalog: %+v", s.catalogs.Statuses())
	}
	if w := do(t, h, "POST", "/api/setup/guide/install", installBody(`"ai"`, "think"), withCookie(c)); w.Code != http.StatusOK {
		t.Fatalf("install: %d %s", w.Code, w.Body)
	}
	if job := s.loadSetupJob(); len(job.Deploy) != 0 {
		t.Errorf("queued %v", job.Deploy)
	}
	if g := guideOf(t, h, c); len(g.Progress) != 1 || g.Progress[0].State != guideAppReview {
		t.Errorf("progress = %+v", g.Progress)
	}
}

// Fog keeps trying a connection its provider refuses, makes it once it
// doesn't, and is done when there is nothing left to connect.
func TestSetupConnectsOnceTheProviderWill(t *testing.T) {
	t.Parallel()
	f := newIntegrationFixture(t)
	f.s.store.SetAppCurrentRev(f.newtabID, 1)
	f.s.store.SetAppDesiredState(f.newtabID, "running")
	f.provider.refuse = "nobody has signed in to Glass yet"
	if err := f.s.queueSetupJob([]string{"glass", "newtab"}, nil, "admin"); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if wait := f.s.setupPass(ctx); wait != connectEvery || len(f.s.loadSetupJob().Connect) != 2 {
		t.Fatalf("refused: wait %v, job %+v", wait, f.s.loadSetupJob())
	}
	f.provider.refuse = ""
	f.s.setupPass(ctx)
	if got := f.list(t); len(got.Connected) != 1 {
		t.Fatalf("not connected: %+v", got)
	}
	if v, _ := f.s.store.GetSetting(settingSetupJob); v != "" {
		t.Errorf("nothing is left to do, but the job says %s", v)
	}
}

// What is a person's to decide is left to them: an offer that asks for
// approval, and a value they set by hand. So is an app they didn't pick.
func TestSetupLeavesAPersonsDecisions(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		spec    apps.AppSpec
		connect []string
	}{
		"consent":     {apps.AppSpec{Wants: []apps.Want{{Offer: "glass/read"}}}, []string{"glass", "newtab"}},
		"set by hand": {apps.AppSpec{Env: map[string]string{"GLASS_URL": "https://mine"}, Wants: []apps.Want{{Offer: "glass/telemetry"}}}, []string{"glass", "newtab"}},
		"not picked":  {apps.AppSpec{Wants: []apps.Want{{Offer: "glass/telemetry"}}}, []string{"newtab"}},
	} {
		f := newIntegrationFixture(t)
		c.spec.Source = apps.Source{Type: "image", Image: "newtab"}
		withSpec(t, f.s, f.newtabID, c.spec)
		f.s.store.SetAppCurrentRev(f.newtabID, 2)
		f.s.store.SetAppDesiredState(f.newtabID, "running")
		f.s.queueSetupJob(c.connect, nil, "admin")
		f.s.setupPass(context.Background())
		if len(f.provider.minted) != 0 {
			t.Errorf("%s: fog connected it: %v", name, f.provider.minted)
		}
		if v, _ := f.s.store.GetSetting(settingSetupJob); v != "" {
			t.Errorf("%s: fog is still waiting: %s", name, v)
		}
	}
}

// A month of refusals is an app nobody uses.
func TestSetupGivesUpConnecting(t *testing.T) {
	t.Parallel()
	f := newIntegrationFixture(t)
	f.s.queueSetupJob([]string{"glass", "newtab"}, nil, "admin") // newtab isn't running
	f.s.updateSetupJob(func(j *setupJob) { j.Since = time.Now().Add(-connectGiveUp - time.Hour).UTC().Format(time.RFC3339) })
	f.s.setupPass(context.Background())
	if v, _ := f.s.store.GetSetting(settingSetupJob); v != "" {
		t.Errorf("still trying: %s", v)
	}
}

func TestSetupGuidePassphrase(t *testing.T) {
	t.Parallel()
	_, h := newTestServer(t)
	c := setup(t, h)
	w := do(t, h, "GET", "/api/setup/guide/passphrase", "", withCookie(c))
	var got struct{ Passphrase string }
	json.Unmarshal(w.Body.Bytes(), &got)
	if strings.Count(got.Passphrase, "-") != 3 || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("%q, Cache-Control %q", got.Passphrase, w.Header().Get("Cache-Control"))
	}
	if w := do(t, h, "PUT", "/api/settings", `{"recovery_kit_passphrase":"`+got.Passphrase+`"}`, withCookie(c)); w.Code != http.StatusOK {
		t.Errorf("fog won't take its own passphrase: %d %s", w.Code, w.Body)
	}
}
