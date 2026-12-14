// Maintenance: the mechanic's provider (Settings › AI assistants) and,
// in the files beside this one, the Maintenance page's drift, cases and
// plans. Operator only, like everything that can change what an app runs.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/downstream"
	"gitea.lan/matthew/fog/internal/integrations"
	"gitea.lan/matthew/fog/internal/maintenance"
	"gitea.lan/matthew/fog/internal/store"
)

func (s *Server) maintConfig() maintenance.Config {
	return maintenance.Config{Store: s.store, Vault: s.vault, Think: thinkLink{s}}
}

func (s *Server) handleGetMaintenanceProvider(w http.ResponseWriter, r *http.Request) {
	p, err := s.maintConfig().LoadProvider()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) handlePutMaintenanceProvider(w http.ResponseWriter, r *http.Request) {
	var u maintenance.ProviderUpdate
	if !readJSON(w, r, &u) {
		return
	}
	if err := s.maintConfig().SaveProvider(u); err != nil {
		badRequest(w, err.Error())
		return
	}
	// The audit names what changed, never a value: two of these are keys.
	changed := []string{}
	for name, set := range map[string]bool{"model": u.Model != nil, "apiKey": u.APIKey != nil, "keyProvider": u.KeyProvider != nil,
		"glassUrl": u.GlassURL != nil, "glassToken": u.GlassToken != nil} {
		if set {
			changed = append(changed, name)
		}
	}
	s.audit(r, "maintenance.provider", "mechanic", map[string]any{"changed": changed})
	s.handleGetMaintenanceProvider(w, r)
}

// handleConnectMechanicThink has think mint the mechanic a key: from then
// on it asks think first. Whether think lets it ask for frontier models is
// think's to say, on its own pages.
func (s *Server) handleConnectMechanicThink(w http.ResponseWriter, r *http.Request) {
	if err := s.maintConfig().ConnectThink(r.Context()); err != nil {
		var ie *integrations.Error
		if errors.As(err, &ie) {
			writeIntegrationError(w, err)
			return
		}
		badRequest(w, err.Error())
		return
	}
	s.audit(r, "maintenance.provider.think", "mechanic", map[string]any{"connected": true})
	s.handleGetMaintenanceProvider(w, r)
}

func (s *Server) handleDisconnectMechanicThink(w http.ResponseWriter, r *http.Request) {
	if err := s.maintConfig().DisconnectThink(r.Context()); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	s.audit(r, "maintenance.provider.think", "mechanic", map[string]any{"connected": false})
	s.handleGetMaintenanceProvider(w, r)
}

// ---- drift and patches ----

// gitApp is the app named in the path with its latest spec, refused unless
// fog builds it from git.
func (s *Server) gitApp(w http.ResponseWriter, r *http.Request) (*store.App, *apps.AppSpec, bool) {
	app, spec, err := s.gitAppNamed(r.Context(), r.PathValue("name"))
	switch {
	case errors.Is(err, errNoSelf):
		notFound(w, err.Error())
	case errors.Is(err, store.ErrNotFound):
		notFound(w, "no such app")
	case errors.Is(err, maintenance.ErrNotGit):
		badRequest(w, err.Error())
	case err != nil:
		writeError(w, err)
	default:
		return app, spec, true
	}
	return nil, nil, false
}

var errNoSelf = errors.New("fog's own source isn't available here")

// gitAppNamed is gitApp for a caller with only a name: fog itself, or an
// app fog builds from git.
func (s *Server) gitAppNamed(ctx context.Context, name string) (*store.App, *apps.AppSpec, error) {
	if maintenance.IsFog(name) {
		if s.self == nil {
			return nil, nil, errNoSelf
		}
		app, spec := s.self.App(ctx)
		return app, spec, nil
	}
	app, err := s.store.AppByName(name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil, fmt.Errorf("no such app %q (%w)", name, store.ErrNotFound)
	}
	if err != nil {
		return nil, nil, err
	}
	spec, err := apps.LatestSpec(s.store, app.ID)
	if err != nil {
		return nil, nil, err
	}
	if spec.Source.Type != "git" {
		return nil, nil, maintenance.ErrNotGit
	}
	return app, spec, nil
}

// handleDrift is every git app's drift, for the Maintenance page.
func (s *Server) handleDrift(w http.ResponseWriter, r *http.Request) {
	out, err := s.allDrift(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// allDrift is fog's own drift and every git app's.
func (s *Server) allDrift(ctx context.Context) ([]maintenance.AppDrift, error) {
	list, err := s.store.ListApps()
	if err != nil {
		return nil, err
	}
	specs, err := apps.LatestSpecs(s.store)
	if err != nil {
		return nil, err
	}
	out := []maintenance.AppDrift{}
	if s.self != nil {
		out = append(out, s.self.Drift(ctx))
	}
	for _, a := range list {
		spec := specs[a.ID]
		if spec == nil || spec.Source.Type != "git" {
			continue
		}
		out = append(out, maintenance.Drift(ctx, s.engine.Builder, a, spec))
	}
	return out, nil
}

func (s *Server) handleAppDrift(w http.ResponseWriter, r *http.Request) {
	app, spec, ok := s.gitApp(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.driftOf(r.Context(), app, spec))
}

// handleRefreshDrift fetches upstream without building, so the incoming
// list is current.
func (s *Server) handleRefreshDrift(w http.ResponseWriter, r *http.Request) {
	app, spec, ok := s.gitApp(w, r)
	if !ok {
		return
	}
	if err := s.refreshUpstream(r.Context(), app, spec); err != nil {
		badRequest(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.driftOf(r.Context(), app, spec))
}

// refreshUpstream fetches an app's upstream, or fog's, without building.
func (s *Server) refreshUpstream(ctx context.Context, app *store.App, spec *apps.AppSpec) error {
	if maintenance.IsFog(app.Name) {
		return s.self.Fetch(ctx)
	}
	key, err := s.engine.DeployKey(app.ID)
	if err != nil {
		return err
	}
	return s.engine.Builder.RefreshUpstream(ctx, app.Name, spec.Source.Repo, spec.Source.BranchOrDefault(), key)
}

// handleShowCommit is one commit as a patch — an incoming one, read from
// the build checkout, or one of the app's own, read from its stack.
func (s *Server) handleShowCommit(w http.ResponseWriter, r *http.Request) {
	app, _, ok := s.gitApp(w, r)
	if !ok {
		return
	}
	diff, err := downstream.Show(r.Context(), s.commitRepo(app), r.PathValue("sha"))
	if err != nil {
		notFound(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"diff": diff})
}

// commitRepo is where an app's commits are read: its stack when it has
// one, else its build checkout.
func (s *Server) commitRepo(app *store.App) string {
	if d := s.engine.Builder.Downstream.Get(app.Name); d != nil {
		return d.Path()
	}
	return s.engine.Builder.CheckoutDir(app.Name)
}

type addPatchRequest struct {
	// Patch is git format-patch output (one or more), or a bare diff.
	Patch string `json:"patch"`
	// Subject commits a bare diff; an mbox brings its own.
	Subject string `json:"subject,omitempty"`
}

func (s *Server) handleAddPatch(w http.ResponseWriter, r *http.Request) {
	app, spec, ok := s.gitApp(w, r)
	if !ok {
		return
	}
	var req addPatchRequest
	r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		badRequest(w, "invalid JSON body")
		return
	}
	if err := s.addPatch(r.Context(), app, spec, req.Patch, req.Subject, s.actor(r)); err != nil {
		badRequest(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.driftOf(r.Context(), app, spec))
}

// addPatch lays patches onto the app's stack, committed as actor.
func (s *Server) addPatch(ctx context.Context, app *store.App, spec *apps.AppSpec, patch, subject, actor string) error {
	unlock := s.engine.Builder.Downstream.Lock(app.Name)
	defer unlock()
	stack, err := maintenance.OpenStack(ctx, s.engine.Builder, *app, spec)
	if err != nil {
		return err
	}
	added, err := stack.Apply(ctx, patch, subject, actor+" <"+actor+"@fog>")
	if err != nil {
		return err
	}
	subjects := []string{}
	for _, p := range added {
		subjects = append(subjects, p.Subject)
	}
	s.auditAs(actor, "maintenance.patch.add", app.Name, map[string]any{"patches": subjects})
	return nil
}

// patchStack is the app's stack for a change to one of its patches.
func (s *Server) patchStack(w http.ResponseWriter, r *http.Request) (*store.App, *apps.AppSpec, *downstream.Repo, func(), bool) {
	app, spec, ok := s.gitApp(w, r)
	if !ok {
		return nil, nil, nil, nil, false
	}
	unlock := s.engine.Builder.Downstream.Lock(app.Name)
	d := s.engine.Builder.Downstream.Get(app.Name)
	if d == nil {
		unlock()
		notFound(w, app.Name+" has no patches")
		return nil, nil, nil, nil, false
	}
	return app, spec, d, unlock, true
}

// withPatchStack runs fn on the named app's stack, holding its lock.
func (s *Server) withPatchStack(ctx context.Context, name string, fn func(*store.App, *apps.AppSpec, *downstream.Repo) error) error {
	if s.engine == nil {
		return errMCPNoEngine
	}
	app, spec, err := s.gitAppNamed(ctx, name)
	if err != nil {
		return err
	}
	defer s.engine.Builder.Downstream.Lock(app.Name)()
	d := s.engine.Builder.Downstream.Get(app.Name)
	if d == nil {
		return errors.New(app.Name + " has no patches")
	}
	return fn(app, spec, d)
}

func (s *Server) handleDropPatch(w http.ResponseWriter, r *http.Request) {
	app, spec, d, unlock, ok := s.patchStack(w, r)
	if !ok {
		return
	}
	defer unlock()
	sha := r.PathValue("sha")
	if err := d.Drop(r.Context(), sha); err != nil {
		badRequest(w, err.Error())
		return
	}
	s.audit(r, "maintenance.patch.drop", app.Name, map[string]any{"patch": sha})
	writeJSON(w, http.StatusOK, s.driftOf(r.Context(), app, spec))
}

func (s *Server) handlePatchStatus(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Status string `json:"status"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	app, spec, d, unlock, ok := s.patchStack(w, r)
	if !ok {
		return
	}
	defer unlock()
	sha := r.PathValue("sha")
	if err := d.SetStatus(r.Context(), sha, req.Status); err != nil {
		badRequest(w, err.Error())
		return
	}
	s.audit(r, "maintenance.patch.status", app.Name, map[string]any{"patch": sha, "status": req.Status})
	writeJSON(w, http.StatusOK, s.driftOf(r.Context(), app, spec))
}

// handleFormatPatch is one patch as a .patch file: the form it leaves fog in
// for upstream.
func (s *Server) handleFormatPatch(w http.ResponseWriter, r *http.Request) {
	app, _, d, unlock, ok := s.patchStack(w, r)
	if !ok {
		return
	}
	defer unlock()
	sha := r.PathValue("sha")
	body, err := d.FormatPatch(r.Context(), sha)
	if err != nil {
		notFound(w, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/x-patch; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+app.Name+"-"+sha[:min(12, len(sha))]+`.patch"`)
	w.Write([]byte(body))
}

// handleRestack replays the app's patches onto upstream's head: a dry run
// says what would happen, an apply moves the stack (a deploy puts it in).
func (s *Server) handleRestack(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Apply bool `json:"apply"`
	}
	if !readOptionalJSON(w, r, &req) {
		return
	}
	app, spec, ok := s.gitApp(w, r)
	if !ok {
		return
	}
	res, err := s.restack(r.Context(), app, spec, s.actor(r), req.Apply)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": res,
		"drift": s.driftOf(r.Context(), app, spec)})
}

// restack is a restack of an app's stack, or fog's. A conflict is an
// answer, not an error: the result says where it stopped.
func (s *Server) restack(ctx context.Context, app *store.App, spec *apps.AppSpec, actor string, apply bool) (*downstream.RestackResult, error) {
	var res *downstream.RestackResult
	var err error
	if maintenance.IsFog(app.Name) {
		res, err = s.self.Restack(ctx, apply)
	} else {
		res, err = maintenance.Restack(ctx, s.engine, app, spec, actor, apply)
	}
	if err != nil && !errors.Is(err, maintenance.ErrRestackConflict) {
		return nil, err
	}
	return res, nil
}

// ---- cases ----

type caseView struct {
	store.Case
	Running bool `json:"running"`
}

func (s *Server) caseView(c store.Case) caseView {
	return caseView{Case: c, Running: s.mechanic.Running(c.ID)}
}

func (s *Server) handleListCases(w http.ResponseWriter, r *http.Request) {
	cases, err := s.store.ListCases(r.URL.Query().Get("open") == "1", 200)
	if err != nil {
		writeError(w, err)
		return
	}
	out := make([]caseView, 0, len(cases))
	for _, c := range cases {
		out = append(out, s.caseView(c))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleOpenCase(w http.ResponseWriter, r *http.Request) {
	var req maintenance.OpenCase
	if !readJSON(w, r, &req) {
		return
	}
	if !s.mechanic.LoadSettings().Enabled {
		conflict(w, "Maintenance is turned off (Settings › Server › Maintenance)")
		return
	}
	c, err := s.mechanic.Open(r.Context(), req, s.actor(r))
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.caseView(*c))
}

// caseDetail is one case with its readable conversation and, once the
// mechanic has proposed one, its patch.
type caseDetail struct {
	Case       caseView            `json:"case"`
	Transcript []maintenance.Entry `json:"transcript"`
	Proposal   string              `json:"proposal,omitempty"`
	// ProposalMod is the mod the proposal belongs to; without one it is
	// a plain patch.
	ProposalMod *downstream.Mod `json:"proposalMod,omitempty"`
	// ConfigProposal is a proposed config change, in place of a patch.
	ConfigProposal *maintenance.ConfigProposal `json:"configProposal,omitempty"`
	// Probation is an applied config change's record: what it wrote, what
	// it is held to, and how it ended.
	Probation *maintenance.Probation `json:"probation,omitempty"`
	Plan      *maintenance.Plan      `json:"plan,omitempty"`
}

func (s *Server) caseFromPath(w http.ResponseWriter, r *http.Request) (*store.Case, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		notFound(w, "no such case")
		return nil, false
	}
	c, err := s.store.CaseByID(id)
	if err != nil {
		notFound(w, "no such case")
		return nil, false
	}
	return c, true
}

func (s *Server) handleGetCase(w http.ResponseWriter, r *http.Request) {
	c, ok := s.caseFromPath(w, r)
	if !ok {
		return
	}
	out, err := s.caseDetailOf(r.Context(), c)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// caseDetailOf is one case as the Maintenance page and the MCP tools show it.
func (s *Server) caseDetailOf(ctx context.Context, c *store.Case) (*caseDetail, error) {
	msgs, err := s.store.CaseMessages(c.ID)
	if err != nil {
		return nil, err
	}
	out := caseDetail{Case: s.caseView(*c), Transcript: maintenance.Transcript(msgs)}
	if c.Proposal != "" {
		out.Proposal, _ = s.mechanic.Proposal(ctx, c)
		out.ProposalMod = s.mechanic.ProposalMod(ctx, c)
	}
	if c.ConfigProposal != "" {
		var cp maintenance.ConfigProposal
		if json.Unmarshal([]byte(c.ConfigProposal), &cp) == nil {
			out.ConfigProposal = &cp
		}
	}
	if c.Probation != "" {
		var pr maintenance.Probation
		if json.Unmarshal([]byte(c.Probation), &pr) == nil {
			out.Probation = &pr
		}
	}
	if c.Plan != "" {
		var p maintenance.Plan
		if json.Unmarshal([]byte(c.Plan), &p) == nil {
			out.Plan = &p
		}
	}
	return &out, nil
}

func (s *Server) handleCaseMessage(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Text string `json:"text"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	c, ok := s.caseFromPath(w, r)
	if !ok {
		return
	}
	if err := s.mechanic.Say(r.Context(), c.ID, req.Text, s.actor(r)); err != nil {
		if errors.Is(err, maintenance.ErrBusy) {
			conflict(w, err.Error())
			return
		}
		badRequest(w, err.Error())
		return
	}
	s.handleGetCase(w, r)
}

func (s *Server) handleCloseCase(w http.ResponseWriter, r *http.Request) {
	c, ok := s.caseFromPath(w, r)
	if !ok {
		return
	}
	if err := s.mechanic.Close(c.ID, s.actor(r)); err != nil {
		conflict(w, err.Error())
		return
	}
	s.handleGetCase(w, r)
}

func (s *Server) handleReopenCase(w http.ResponseWriter, r *http.Request) {
	c, ok := s.caseFromPath(w, r)
	if !ok {
		return
	}
	if err := s.mechanic.Reopen(c.ID, s.actor(r)); err != nil {
		conflict(w, err.Error())
		return
	}
	s.handleGetCase(w, r)
}

func (s *Server) handleMakePlan(w http.ResponseWriter, r *http.Request) {
	c, ok := s.caseFromPath(w, r)
	if !ok {
		return
	}
	if _, err := s.mechanic.MakePlan(r.Context(), c.ID); err != nil {
		badRequest(w, err.Error())
		return
	}
	s.handleGetCase(w, r)
}

func (s *Server) handleApprovePlan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Hash string `json:"hash"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	c, ok := s.caseFromPath(w, r)
	if !ok {
		return
	}
	if err := s.mechanic.Approve(r.Context(), c.ID, req.Hash, s.actor(r)); err != nil {
		if errors.Is(err, maintenance.ErrStalePlan) {
			conflict(w, err.Error())
			return
		}
		badRequest(w, err.Error())
		return
	}
	s.handleGetCase(w, r)
}

// handleRevertConfig puts a config change on probation back now.
func (s *Server) handleRevertConfig(w http.ResponseWriter, r *http.Request) {
	c, ok := s.caseFromPath(w, r)
	if !ok {
		return
	}
	if err := s.mechanic.RevertConfig(r.Context(), c.ID, s.actor(r)); err != nil {
		conflict(w, err.Error())
		return
	}
	s.handleGetCase(w, r)
}

// handleKeepConfig ends a config change's probation early, keeping it.
func (s *Server) handleKeepConfig(w http.ResponseWriter, r *http.Request) {
	c, ok := s.caseFromPath(w, r)
	if !ok {
		return
	}
	if err := s.mechanic.KeepConfig(c.ID, s.actor(r)); err != nil {
		conflict(w, err.Error())
		return
	}
	s.handleGetCase(w, r)
}

func (s *Server) handleGetMaintenanceSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.mechanic.LoadSettings())
}

// handlePutMaintenanceSettings changes the fields the body names and keeps
// the rest, so the on/off switch, auto-investigate and handing over can't
// undo each other.
func (s *Server) handlePutMaintenanceSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled         *bool `json:"enabled"`
		AutoInvestigate *bool `json:"autoInvestigate"`
		HandOff         *bool `json:"handOff"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	next, err := s.setMaintenanceSettings(req.Enabled, req.AutoInvestigate, req.HandOff, s.actor(r))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, next)
}

// setMaintenanceSettings changes the settings given and keeps the rest.
func (s *Server) setMaintenanceSettings(enabled, autoInvestigate, handOff *bool, actor string) (maintenance.Settings, error) {
	next := s.mechanic.LoadSettings()
	if enabled != nil {
		next.Enabled = *enabled
	}
	if autoInvestigate != nil {
		next.AutoInvestigate = *autoInvestigate
	}
	if handOff != nil {
		next.HandOff = *handOff
	}
	if err := s.mechanic.SaveSettings(next); err != nil {
		return next, err
	}
	s.auditAs(actor, "maintenance.settings", "mechanic", map[string]any{"enabled": next.Enabled, "autoInvestigate": next.AutoInvestigate, "handOff": next.HandOff})
	return next, nil
}

// MaintenanceLoop watches deployed fixes until they hold or roll back.
func (s *Server) MaintenanceLoop(ctx context.Context) {
	s.mechanic.WatchLoop(ctx, 30*time.Second)
}

// handleDetach takes an app off upstream, or puts it back.
func (s *Server) handleDetach(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Detached bool `json:"detached"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	app, spec, ok := s.gitApp(w, r)
	if !ok {
		return
	}
	if err := s.setDetached(r.Context(), app, spec, req.Detached, s.actor(r)); err != nil {
		badRequest(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.driftOf(r.Context(), app, spec))
}

// setDetached takes an app off upstream, or puts it back.
func (s *Server) setDetached(ctx context.Context, app *store.App, spec *apps.AppSpec, detached bool, actor string) error {
	defer s.engine.Builder.Downstream.Lock(app.Name)()
	stack, err := maintenance.OpenStack(ctx, s.engine.Builder, *app, spec)
	if err != nil {
		return err
	}
	if err := stack.SetDetached(detached); err != nil {
		return err
	}
	s.auditAs(actor, "maintenance.detach", app.Name, map[string]any{"detached": detached})
	return nil
}

// ---- upstream ----

func (s *Server) handleGetContrib(w http.ResponseWriter, r *http.Request) {
	app, spec, ok := s.gitApp(w, r)
	if !ok {
		return
	}
	c, err := s.maintConfig().LoadContrib(app.ID, spec.Source.Repo)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) handlePutContrib(w http.ResponseWriter, r *http.Request) {
	var u maintenance.ContribUpdate
	if !readJSON(w, r, &u) {
		return
	}
	app, spec, ok := s.gitApp(w, r)
	if !ok {
		return
	}
	c, err := s.maintConfig().SaveContrib(app.ID, spec.Source.Repo, u)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	s.audit(r, "maintenance.upstream.settings", app.Name, map[string]any{"forge": c.Forge, "fork": c.Fork, "token": u.Token != nil})
	writeJSON(w, http.StatusOK, c)
}

// handleProposeUpstream sends one patch upstream as a pull request.
func (s *Server) handleProposeUpstream(w http.ResponseWriter, r *http.Request) {
	app, spec, ok := s.gitApp(w, r)
	if !ok {
		return
	}
	p, err := maintenance.Upstreamer{Config: s.maintConfig()}.Propose(r.Context(), s.engine.Builder, app, spec, r.PathValue("sha"), s.actor(r))
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"proposal": p, "drift": s.driftOf(r.Context(), app, spec)})
}

// driftOf is an app's drift, or fog's own.
func (s *Server) driftOf(ctx context.Context, app *store.App, spec *apps.AppSpec) maintenance.AppDrift {
	if maintenance.IsFog(app.Name) {
		return s.self.Drift(ctx)
	}
	return maintenance.Drift(ctx, s.engine.Builder, *app, spec)
}

// handleBuildFog builds fog's stack into a new fogd and installs it — on
// the release it runs, or with latest, moved onto the newest one. Fog
// restarts when the install is done.
func (s *Server) handleBuildFog(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Latest bool `json:"latest"`
	}
	if !readOptionalJSON(w, r, &req) {
		return
	}
	if s.self == nil {
		notFound(w, "fog's own source isn't available here")
		return
	}
	if err := s.self.BuildAndInstall(r.Context(), req.Latest, s.actor(r), nil); err != nil {
		badRequest(w, err.Error())
		return
	}
	s.audit(r, "maintenance.fog.build", "fog", map[string]any{"latest": req.Latest})
	writeJSON(w, http.StatusAccepted, s.self.Drift(r.Context()))
}

// ---- known fixes across paired households ----

// handleFedFixes answers a paired household that holds a fixes.share grant
// here: this box's local patches that fix the errors it names.
func (s *Server) handleFedFixes(w http.ResponseWriter, r *http.Request) {
	peer, body, ok := s.fedAuthed(w, r, 64<<10)
	if !ok {
		return
	}
	if _, granted, _ := s.store.FedCapabilityConfig(peer.ID, store.CapFixesShare, store.DirGrant); !granted {
		forbidden(w, "this peer is not granted fixes.share here")
		return
	}
	var req struct {
		Fingerprints []string `json:"fingerprints"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		badRequest(w, "invalid JSON body")
		return
	}
	var fixes []maintenance.KnownFix
	if s.engine != nil {
		fixes = maintenance.LocalFixes(r.Context(), s.engine.Builder.Downstream, req.Fingerprints)
	}
	if fixes == nil {
		fixes = []maintenance.KnownFix{}
	}
	s.store.TouchFedPeerSeen(peer.ID)
	s.writeFedSignedJSON(w, r, map[string]any{"fixes": fixes})
}

// askPeersForFixes asks every paired household that says it shares its
// fixes with this one. A peer that is away or refuses is skipped: this is a
// shortcut, never something a case waits on.
func (s *Server) askPeersForFixes(ctx context.Context, fingerprints []string) []maintenance.KnownFix {
	peers, err := s.store.ListFedPeers()
	if err != nil {
		return nil
	}
	body, _ := json.Marshal(map[string]any{"fingerprints": fingerprints})
	out := []maintenance.KnownFix{}
	for _, p := range peers {
		var grants []string
		json.Unmarshal(p.RemoteGrants, &grants)
		if !slices.Contains(grants, store.CapFixesShare) || p.URL == "" {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		raw, err := s.fed.SignedPost(cctx, &p, "/fed/v1/fixes", "application/json", body)
		cancel()
		if err != nil {
			s.log.Info("asking a peer for known fixes", "peer", p.Name, "err", err)
			continue
		}
		var resp struct {
			Fixes []maintenance.KnownFix `json:"fixes"`
		}
		if json.Unmarshal(raw, &resp) != nil {
			continue
		}
		for _, f := range resp.Fixes {
			f.Peer = p.DisplayName()
			out = append(out, f)
		}
	}
	// Patch, the public registry, after the households this one knows.
	pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	out = append(out, s.maintConfig().AskPatch(pctx, fingerprints)...)
	cancel()
	return out
}
