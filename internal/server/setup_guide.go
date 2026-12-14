package server

// The setup guide: what first-run setup asks once there is an account
// (frontend/src/pages/setup). The person picks what they'll use fog for;
// fog installs the apps that do it and connects them to each other.
//
// The browser only says what was chosen. The installing is fog's own,
// queued in the store: each app deploys in turn, so a small machine isn't
// asked to build ten at once, and a closed tab or a restarted fogd leaves
// nothing half done. Connecting takes longer than a person sits there: most
// apps make no credential until someone has signed in to them, so fog keeps
// trying until each pair it installed is connected.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"gitea.lan/matthew/fog/internal/catalog"
	"gitea.lan/matthew/fog/internal/hostcpu"
	"gitea.lan/matthew/fog/internal/integrations"
	"gitea.lan/matthew/fog/internal/loop"
	"gitea.lan/matthew/fog/internal/passphrase"
	"gitea.lan/matthew/fog/internal/store"
)

// guideScreens are the screens a guide can be left at and picked up from.
var guideScreens = []string{"look", "domain", "uses", "extras", "recovery", "offsite", "passkey", "ready"}

// setupGuide is what the guide remembers between visits: never a key or a
// passphrase, which go where they are used and nowhere else.
type setupGuide struct {
	// Screen is where it was left; empty at the start.
	Screen string `json:"screen,omitempty"`
	// Packs are the uses chosen (catalog.Pack ids).
	Packs []string `json:"packs,omitempty"`
	// AI is where the models come from, when AI was chosen; AIKey whether
	// the provider's key was given.
	AI    string `json:"ai,omitempty" ts:"\"anthropic\" | \"openrouter\" | \"local\""`
	AIKey bool   `json:"aiKey,omitempty"`
	// Apps are what it installed, in the order they install.
	Apps []string `json:"apps,omitempty"`
}

// The states of an app the guide installed.
const (
	guideAppWaiting    = "waiting"
	guideAppInstalling = "installing"
	guideAppRunning    = "running"
	guideAppFailed     = "failed"
	// guideAppReview: from a catalog that isn't fog's own, so nothing of it
	// runs until the operator has read what it would.
	guideAppReview = "review"
)

// setupGuideView is GET /api/setup/guide.
type setupGuideView struct {
	setupGuide
	Progress []setupGuideApp `json:"progress"`
}

type setupGuideApp struct {
	Name  string `json:"name"`
	State string `json:"state" ts:"\"waiting\" | \"installing\" | \"running\" | \"failed\" | \"review\""`
}

// guideOpen is whether the guide is still to be finished.
func (s *Server) guideOpen() bool {
	v, err := s.store.GetSetting(store.SettingSetupGuide)
	return err == nil && v != ""
}

func (s *Server) loadGuide() setupGuide {
	var g setupGuide
	if v, err := s.store.GetSetting(store.SettingSetupGuide); err == nil && v != "" {
		// A guide that can't be read starts again from its first screen.
		_ = json.Unmarshal([]byte(v), &g)
	}
	return g
}

func (s *Server) saveGuide(g setupGuide) error {
	raw, err := json.Marshal(g)
	if err != nil {
		return err
	}
	return s.store.SetSetting(store.SettingSetupGuide, string(raw))
}

// requireGuide refuses once the guide is finished: its endpoints install
// apps and connect them without asking again.
func (s *Server) requireGuide(w http.ResponseWriter) bool {
	if !s.guideOpen() {
		conflict(w, "setup is already finished")
		return false
	}
	return true
}

func (s *Server) handleGetGuide(w http.ResponseWriter, r *http.Request) {
	g := s.loadGuide()
	view := setupGuideView{setupGuide: g, Progress: []setupGuideApp{}}
	job := s.loadSetupJob()
	held, err := s.store.HeldApps()
	if err != nil {
		writeError(w, err)
		return
	}
	for _, name := range g.Apps {
		a, err := s.store.AppByName(name)
		if errors.Is(err, store.ErrNotFound) {
			continue // removed since
		}
		if err != nil {
			writeError(w, err)
			return
		}
		state := guideAppFailed
		switch {
		case held[name]:
			state = guideAppReview
		case len(job.Deploy) > 0 && job.Deploy[0] == name:
			state = guideAppInstalling
		case slices.Contains(job.Deploy, name):
			state = guideAppWaiting
		case a.CurrentRev > 0:
			state = guideAppRunning
		}
		view.Progress = append(view.Progress, setupGuideApp{Name: name, State: state})
	}
	writeJSON(w, http.StatusOK, view)
}

// handlePutGuide remembers where the guide is and what is chosen so far.
func (s *Server) handlePutGuide(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Screen string   `json:"screen"`
		Packs  []string `json:"packs"`
	}
	if !readJSON(w, r, &req) || !s.requireGuide(w) {
		return
	}
	if !slices.Contains(guideScreens, req.Screen) {
		badRequest(w, "no such screen: "+req.Screen)
		return
	}
	s.guideMu.Lock()
	defer s.guideMu.Unlock()
	g := s.loadGuide()
	g.Screen = req.Screen
	if req.Packs != nil {
		g.Packs = req.Packs
	}
	if err := s.saveGuide(g); err != nil {
		writeError(w, err)
		return
	}
	writeOK(w)
}

// handleGuidePassphrase makes up a recovery passphrase. It is kept only if
// the person takes it, by saving it as they would their own.
func (s *Server) handleGuidePassphrase(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"passphrase": passphrase.New()})
}

// handleFinishGuide closes the guide. What it started carries on.
func (s *Server) handleFinishGuide(w http.ResponseWriter, r *http.Request) {
	s.guideMu.Lock()
	defer s.guideMu.Unlock()
	if err := s.store.DeleteSetting(store.SettingSetupGuide); err != nil {
		writeError(w, err)
		return
	}
	s.audit(r, "setup.guide.finish", "", nil)
	writeOK(w)
}

// guideInstallReq is what was chosen, and each app's spec and secrets as
// the store's install pane builds them from its defaults.
type guideInstallReq struct {
	Packs []string                `json:"packs"`
	Apps  map[string]createAppReq `json:"apps"`
	AI    string                  `json:"ai"`
	AIKey bool                    `json:"aiKey"`
}

// handleGuideInstall creates every app the chosen packs name, and queues
// their deploys. Which apps, and in what order, is worked out here from the
// packs, not taken from the request. One already installed is left as it
// is: the guide asks once for the uses, so they install while the person
// carries on, and again with AI and developer tools added, and a request
// that failed part way is sent again as it was.
func (s *Server) handleGuideInstall(w http.ResponseWriter, r *http.Request) {
	var req guideInstallReq
	if !readJSON(w, r, &req) || !s.requireGuide(w) {
		return
	}
	if req.AI != "" && !slices.Contains([]string{"anthropic", "openrouter", "local"}, req.AI) {
		badRequest(w, "no such AI provider: "+req.AI)
		return
	}
	s.guideMu.Lock()
	defer s.guideMu.Unlock()

	entries := map[string]catalog.Entry{}
	var offered []catalog.Entry
	host, domain := hostcpu.Detect(), s.baseDomain() != ""
	for _, e := range s.catalogEntries() {
		if catalog.Available(e) {
			e.Blocker = e.Preflight(host, domain)
			entries[e.ID] = e
			offered = append(offered, e)
		}
	}
	names, err := catalog.PackApps(catalog.PacksFor(s.catalogs.Packs(), offered), req.Packs)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	// Everything is checked before anything is created.
	var missing []string
	for _, name := range names {
		if _, err := s.store.AppByName(name); err == nil {
			continue
		} else if !errors.Is(err, store.ErrNotFound) {
			writeError(w, err)
			return
		}
		if _, ok := req.Apps[name]; !ok {
			badRequest(w, "the request doesn't say how to install "+name)
			return
		}
		missing = append(missing, name)
	}
	actor := s.actor(r)
	var deploy []string
	for _, name := range missing {
		e := entries[name]
		app := req.Apps[name]
		app.Name, app.Catalog, app.CatalogEntry, app.RestoreFrom = name, e.Catalog, e.ID, nil
		// Somebody else's spec is read before it runs, here as in the store.
		app.Review = !e.Trusted
		if err := s.createApp(r.Context(), &app, actor); err != nil {
			// What was created so far still deploys.
			s.queueSetupJob(nil, deploy, actor)
			badRequest(w, e.Title+" couldn't be installed: "+err.Error())
			return
		}
		if !app.Review {
			deploy = append(deploy, name)
		}
	}
	if err := s.queueSetupJob(names, deploy, actor); err != nil {
		writeError(w, err)
		return
	}
	g := s.loadGuide()
	g.Packs, g.Apps, g.AI, g.AIKey = req.Packs, names, req.AI, req.AIKey
	if err := s.saveGuide(g); err != nil {
		writeError(w, err)
		return
	}
	s.auditAs(actor, "setup.install", "", map[string]any{"packs": req.Packs, "apps": names})
	writeOK(w)
}

// ---- the work behind it ----

// settingSetupJob is what the guide set off and fog has still to do, as
// JSON. Gone once it is done.
const settingSetupJob = "setup_job"

// setupJob is the deploys still to run, in order, and the apps to connect
// to one another.
type setupJob struct {
	Deploy  []string `json:"deploy,omitempty"`
	Connect []string `json:"connect,omitempty"`
	Actor   string   `json:"actor,omitempty"`
	// Since is when it was set off, RFC 3339.
	Since string `json:"since"`
}

const (
	// connectEvery is how often the connections still missing are tried:
	// soon after someone signs in to an app, it is connected.
	connectEvery = time.Minute
	// connectSlowly is how often after the first day.
	connectSlowly = 10 * time.Minute
	// connectGiveUp is when fog leaves the rest to each app's Integrations
	// tab: an app nobody has opened in a month may never be.
	connectGiveUp = 30 * 24 * time.Hour
)

func (s *Server) loadSetupJob() setupJob {
	var job setupJob
	if v, err := s.store.GetSetting(settingSetupJob); err == nil && v != "" {
		_ = json.Unmarshal([]byte(v), &job)
	}
	return job
}

func (s *Server) saveSetupJob(job setupJob) error {
	if len(job.Deploy) == 0 && len(job.Connect) == 0 {
		return s.store.DeleteSetting(settingSetupJob)
	}
	raw, err := json.Marshal(job)
	if err != nil {
		return err
	}
	return s.store.SetSetting(settingSetupJob, string(raw))
}

// SetupInstalling is whether there are apps setup has still to install.
func (s *Server) SetupInstalling() bool { return len(s.loadSetupJob().Deploy) > 0 }

// updateSetupJob changes the job under its lock: the guide adds to it while
// the loop takes from it.
func (s *Server) updateSetupJob(change func(*setupJob)) error {
	s.setupJobMu.Lock()
	defer s.setupJobMu.Unlock()
	job := s.loadSetupJob()
	change(&job)
	return s.saveSetupJob(job)
}

// queueSetupJob adds apps to deploy and to connect, and wakes the loop.
func (s *Server) queueSetupJob(connect, deploy []string, actor string) error {
	err := s.updateSetupJob(func(job *setupJob) {
		for _, a := range deploy {
			if !slices.Contains(job.Deploy, a) {
				job.Deploy = append(job.Deploy, a)
			}
		}
		for _, a := range connect {
			if !slices.Contains(job.Connect, a) {
				job.Connect = append(job.Connect, a)
			}
		}
		job.Actor, job.Since = actor, time.Now().UTC().Format(time.RFC3339)
	})
	select {
	case s.setupWake <- struct{}{}:
	default:
	}
	return err
}

// SetupLoop does what the setup guide set off: the deploys, one after
// another, then the connections between the apps until there are none left
// to make.
func (s *Server) SetupLoop(ctx context.Context) {
	loop.Run(ctx, 15*time.Second, s.setupWake, s.setupPass)
}

// setupPass does the next thing and answers how long to wait for the one
// after.
func (s *Server) setupPass(ctx context.Context) time.Duration {
	const idle = 24 * time.Hour // a new job wakes the loop
	job := s.loadSetupJob()
	if len(job.Deploy) > 0 {
		name := job.Deploy[0]
		dctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
		err := s.engine.Deploy(dctx, name, 0, job.Actor)
		cancel()
		if ctx.Err() != nil {
			return idle // fogd is stopping: the next one deploys it
		}
		if err != nil {
			// Its page says why, and has the button to try again.
			s.log.Warn("setup: deploy", "app", name, "err", err)
		}
		if err := s.updateSetupJob(func(job *setupJob) {
			job.Deploy = slices.DeleteFunc(job.Deploy, func(a string) bool { return a == name })
		}); err != nil {
			s.log.Error("setup: remember a deploy", "app", name, "err", err)
			return connectEvery
		}
		return 0
	}
	if len(job.Connect) == 0 {
		return idle
	}
	since, err := time.Parse(time.RFC3339, job.Since)
	age := time.Since(since)
	if s.connectSetupApps(ctx, job) && err == nil && age < connectGiveUp {
		if age > 24*time.Hour {
			return connectSlowly
		}
		return connectEvery
	}
	if err := s.updateSetupJob(func(cur *setupJob) {
		// Only what this pass looked at: the guide may have added more.
		if cur.Since == job.Since {
			cur.Connect = nil
		}
	}); err != nil {
		s.log.Error("setup: finish", "err", err)
	}
	return connectEvery
}

// connectSetupApps connects each app the guide installed to the others it
// wants, and reports whether any are still waiting on something that may
// change: an app not running yet, or one that has no one signed in to it.
// It leaves to a person what is theirs to decide: an offer that asks for
// approval, and a value they set by hand.
func (s *Server) connectSetupApps(ctx context.Context, job setupJob) (waiting bool) {
	svc := s.integrations()
	for _, name := range job.Connect {
		if ctx.Err() != nil {
			return true
		}
		consumer, err := s.store.AppByName(name)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil || !integrations.Running(consumer) {
			waiting = true
			continue
		}
		near, err := svc.Neighbours(consumer)
		if err != nil {
			s.log.Warn("setup: what to connect", "app", name, "err", err)
			waiting = true
			continue
		}
		connected := false
		for _, n := range near {
			done := n.State == integrations.StateConnected && !n.Incomplete
			if n.Role != integrations.RoleProvider || !n.Installed || done || n.Consent || n.Replaces ||
				n.State == integrations.StatePending || !slices.Contains(job.Connect, n.App) {
				continue
			}
			if n.Problem != "" {
				waiting = true
				continue
			}
			if _, err := svc.Connect(ctx, consumer, integrations.ConnectRequest{Provider: n.App}, "", job.Actor); err != nil {
				// Most often: nobody has signed in to the provider yet.
				s.log.Debug("setup: not connected yet", "app", name, "provider", n.App, "err", err)
				waiting = true
				continue
			}
			connected = true
		}
		if connected {
			s.deployAfterIntegration(consumer, true, job.Actor)
		}
	}
	return waiting
}
