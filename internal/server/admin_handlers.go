// fog-admin/1: fog driven from outside a browser (docs/admin-contract.md).
// /admin/v1 sits outside /api, like /mcp and /app/v1, so session auth and
// the Origin guard never apply. The credential is an admin token: one per
// client, named, minted in Settings or on the box's own shell
// (`fogd token create`), stored as a digest. A token opens this surface and
// nothing else — never /api, which stays fog's own frontend's to change.
//
// The central call is apply: PUT /admin/v1/apps/{name} lays a manifest over
// the app as it stands (apps.ApplyManifest), writes a revision only when
// something changed, and remembers the manifest so the next apply can tell
// what the declaration stopped naming from what fog or its operator added.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/auth"
	"gitea.lan/matthew/fog/internal/catalog"
	"gitea.lan/matthew/fog/internal/config"
	"gitea.lan/matthew/fog/internal/hostcpu"
	"gitea.lan/matthew/fog/internal/randx"
	"gitea.lan/matthew/fog/internal/store"
	"gitea.lan/matthew/fog/internal/vault"
)

// AdminContract is the contract /admin/v1 answers to.
const AdminContract = "fog-admin/1"

// AdminTokenPrefix starts every admin token, so one found in a log or a
// repository is recognisable for what it is, and can never be taken for a
// session by the code that reads bearers.
const AdminTokenPrefix = "fogadm_"

// AdminActorPrefix marks every change made with an admin token in the audit
// log, as api:<token name>.
const AdminActorPrefix = "api"

const ctxAdminToken ctxKey = 3

// adminTokenOf is the admin token behind a request to /admin/v1, or nil.
func adminTokenOf(r *http.Request) *store.AdminToken {
	t, _ := r.Context().Value(ctxAdminToken).(*store.AdminToken)
	return t
}

// NewAdminToken mints a token's plaintext and the digest to keep.
func NewAdminToken() (token, digest string) {
	token = AdminTokenPrefix + randx.Token()
	return token, auth.DigestToken(token)
}

// adminAuthed gates /admin/v1 on a live admin token. A request without one
// is charged to its address, so guessing pays for itself in 429s; one with
// a good token is charged nothing, so an apply across many apps is never
// throttled. Unlike a session (resolveSession), a token is good from an app
// container's network too: an operator who hands one to an app, a CI runner
// say, means that app to drive this server. write asks for a token that may
// change things.
func (s *Server) adminAuthed(write bool, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		refund, ok := s.reserveStranger(w, r, "admin", "rate limited")
		if !ok {
			return
		}
		header := r.Header.Get("Authorization")
		token := strings.TrimPrefix(header, "Bearer ")
		if token == header || !strings.HasPrefix(token, AdminTokenPrefix) {
			writeErr(w, http.StatusUnauthorized, "admin token required")
			return
		}
		tok, err := s.store.AdminTokenByDigest(auth.DigestToken(token))
		if err != nil {
			writeErr(w, http.StatusUnauthorized, "unrecognized token")
			return
		}
		refund()
		if write && !tok.CanWrite() {
			forbidden(w, "the token "+tok.Name+" is read-only")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxAdminToken, tok)))
	})
}

func (s *Server) adminRoutes(mux *http.ServeMux) {
	read := func(pattern string, h http.HandlerFunc) { mux.Handle(pattern, s.adminAuthed(false, h)) }
	write := func(pattern string, h http.HandlerFunc) { mux.Handle(pattern, s.adminAuthed(true, h)) }
	read("GET /admin/v1", s.handleAdminInfo)
	read("GET /admin/v1/apps", s.handleAdminApps)
	read("GET /admin/v1/apps/{name}", s.handleAdminApp)
	// A dry run changes nothing, so a read-only token may ask for one: the
	// handler asks for the write scope itself.
	read("PUT /admin/v1/apps/{name}", s.handleAdminApply)
	write("DELETE /admin/v1/apps/{name}", s.handleDeleteApp)
	read("GET /admin/v1/apps/{name}/deploy", s.handleDeployStatus)
	// Docker is what a deploy needs and a new server may not have: the
	// wizard's install step, for a server set up without the wizard.
	read("GET /admin/v1/docker", s.handleAdminDocker)
	write("POST /admin/v1/docker/install", s.handleDockerInstallStart)
	read("GET /admin/v1/settings", s.handleGetSettings)
	// Manuals (docs/docs-contract.md), as the operator reads them.
	read("GET /admin/v1/docs", s.handleAdminDocsIndex)
	read("GET /admin/v1/docs/search", s.handleAdminDocsSearch)
	read("GET /admin/v1/docs/{source}/{path...}", s.handleAdminDocsPage)
	write("PUT /admin/v1/settings", s.handlePutSettings)
}

// ---- tokens, from Settings ----

func (s *Server) handleListAdminTokens(w http.ResponseWriter, r *http.Request) {
	tokens, err := s.store.ListAdminTokens()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": tokens})
}

// handleCreateAdminToken mints a token and returns the plaintext this once.
// Only a signed-in operator reaches it: no token mints another.
func (s *Server) handleCreateAdminToken(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name  string `json:"name"`
		Scope string `json:"scope"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	name := strings.TrimSpace(body.Name)
	if msg := validateMCPTokenName(name); msg != "" {
		badRequest(w, msg)
		return
	}
	if body.Scope != store.AdminScopeRead && body.Scope != store.AdminScopeWrite {
		badRequest(w, `scope must be "read" or "write"`)
		return
	}
	token, digest := NewAdminToken()
	tok, err := s.store.CreateAdminToken(name, digest, body.Scope)
	if errors.Is(err, store.ErrNameTaken) {
		conflict(w, "a token named "+name+" already exists")
		return
	}
	if err != nil {
		writeError(w, err)
		return
	}
	s.audit(r, "admin.token.create", name, map[string]any{"scope": tok.Scope})
	writeJSON(w, http.StatusOK, map[string]any{
		"id":        tok.ID,
		"name":      tok.Name,
		"scope":     tok.Scope,
		"createdAt": tok.CreatedAt,
		"token":     token,
	})
}

func (s *Server) handleDeleteAdminToken(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt64(w, r, "id")
	if !ok {
		return
	}
	name := ""
	if tok, err := s.store.AdminTokenByID(id); err == nil {
		name = tok.Name
	}
	if err := s.store.DeleteAdminToken(id); errors.Is(err, store.ErrNotFound) {
		notFound(w, "no such token")
		return
	} else if err != nil {
		writeError(w, err)
		return
	}
	s.audit(r, "admin.token.revoke", name, nil)
	writeOK(w)
}

// ---- /admin/v1 ----

func (s *Server) handleAdminInfo(w http.ResponseWriter, r *http.Request) {
	tok := adminTokenOf(r)
	name, _ := s.store.GetSetting(store.SettingServerName)
	writeJSON(w, http.StatusOK, map[string]any{
		"contract": AdminContract,
		"version":  config.Version,
		"server":   name,
		"token":    map[string]string{"name": tok.Name, "scope": tok.Scope},
		// Without Docker nothing deploys: a client says so before it applies.
		"docker": s.docker != nil && s.docker.Available(r.Context()),
	})
}

// handleAdminDocker answers whether Docker runs here and how fog's own
// install of it is going (dockerx.InstallStatus, as the wizard polls it).
func (s *Server) handleAdminDocker(w http.ResponseWriter, r *http.Request) {
	st := s.installer.Status()
	if st.Done && !s.dockerInstallInvalidated.Swap(true) {
		s.invalidateDockerStatus() // see handleDockerInstallStatus
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"available": s.docker != nil && s.docker.Available(r.Context()),
		"install":   st,
	})
}

// adminAppView is an app as /admin/v1 lists it.
type adminAppView struct {
	Name         string `json:"name"`
	State        string `json:"state"`
	DesiredState string `json:"desiredState"`
	Healthy      *bool  `json:"healthy,omitempty"`
	// Rev is the app's newest revision; DeployedRev the one that last
	// deployed, 0 for an app that never has.
	Rev         int64 `json:"rev"`
	DeployedRev int64 `json:"deployedRev"`
	Deploying   bool  `json:"deploying,omitempty"`
	// Declared says a manifest has been applied to the app from outside;
	// AppliedBy and AppliedAt say by whom and when.
	Declared  bool   `json:"declared"`
	AppliedBy string `json:"appliedBy,omitempty"`
	AppliedAt string `json:"appliedAt,omitempty"`
	// Drifted says applying that manifest again would change the app:
	// something it names was changed here since.
	Drifted bool `json:"drifted,omitempty"`
}

// adminAppDetail is one app in full.
type adminAppDetail struct {
	adminAppView
	// Spec is the app as it stands; Declared, the manifest last applied.
	Spec         *apps.AppSpec `json:"spec"`
	DeclaredSpec *apps.AppSpec `json:"declaredSpec,omitempty"`
	// Drift is what applying DeclaredSpec again would change.
	Drift []apps.ManifestChange `json:"drift"`
	// SecretKeys names the secrets the app holds. Values are never read.
	SecretKeys    []string `json:"secretKeys"`
	ReviewPending bool     `json:"reviewPending,omitempty"`
}

// declarationOf is the manifest last applied to an app, or nil.
func declarationOf(d *store.AppDeclaration) *apps.AppSpec {
	if d == nil {
		return nil
	}
	spec, err := apps.ParseSpec(d.Manifest)
	if err != nil {
		return nil
	}
	return spec
}

// driftOf is what applying declared to current again would change.
func driftOf(current, declared *apps.AppSpec) []apps.ManifestChange {
	out := []apps.ManifestChange{}
	if current == nil || declared == nil {
		return out
	}
	_, changes, err := apps.ApplyManifest(*current, *declared, *declared)
	if err != nil {
		return out
	}
	for _, c := range changes {
		if c.What != "kept" {
			out = append(out, c)
		}
	}
	return out
}

func (s *Server) adminView(st apps.AppStatus, app *store.App, rev int64, current *apps.AppSpec, d *store.AppDeclaration) adminAppView {
	v := adminAppView{
		Name: st.Name, State: st.State, DesiredState: st.DesiredState, Healthy: st.Healthy,
		Rev: rev, DeployedRev: app.CurrentRev, Deploying: s.engine.Deploying(st.Name),
	}
	if d != nil {
		v.Declared, v.AppliedBy, v.AppliedAt = true, d.Actor, d.AppliedAt
		v.Drifted = len(driftOf(current, declarationOf(d))) > 0
	}
	return v
}

func (s *Server) handleAdminApps(w http.ResponseWriter, r *http.Request) {
	statuses, err := s.engine.Statuses(r.Context(), false)
	if err != nil {
		writeError(w, err)
		return
	}
	specs, _ := apps.LatestSpecs(s.store)
	declared, err := s.store.AppDeclarations()
	if err != nil {
		writeError(w, err)
		return
	}
	out := []adminAppView{}
	for _, st := range statuses {
		app, err := s.store.AppByID(st.ID)
		if err != nil {
			continue // deleted between the two reads
		}
		rev, _, err := apps.SpecAt(s.store, app.ID, 0)
		if err != nil {
			continue
		}
		var d *store.AppDeclaration
		if got, ok := declared[st.ID]; ok {
			d = &got
		}
		out = append(out, s.adminView(st, app, rev.Rev, specs[st.ID], d))
	}
	writeJSON(w, http.StatusOK, map[string]any{"apps": out})
}

func (s *Server) handleAdminApp(w http.ResponseWriter, r *http.Request) {
	app, ok := s.appFromPath(w, r)
	if !ok {
		return
	}
	rev, spec, err := apps.SpecAt(s.store, app.ID, 0)
	if err != nil {
		writeError(w, fmt.Errorf("app %s: %w", app.Name, err))
		return
	}
	d, err := s.store.AppDeclaration(app.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		writeError(w, err)
		return
	}
	st := apps.AppStatus{ID: app.ID, Name: app.Name, DesiredState: app.DesiredState, State: "missing"}
	if all, err := s.engine.Statuses(r.Context(), false); err == nil {
		for _, one := range all {
			if one.ID == app.ID {
				st = one
			}
		}
	}
	out := adminAppDetail{
		adminAppView: s.adminView(st, app, rev.Rev, spec, d),
		Spec:         spec,
		DeclaredSpec: declarationOf(d),
		SecretKeys:   s.visibleSecretKeys(app.ID),
	}
	out.Drift = driftOf(spec, out.DeclaredSpec)
	out.ReviewPending, _ = s.store.AppReviewHold(app.ID)
	writeJSON(w, http.StatusOK, out)
}

// visibleSecretKeys names an app's secrets, less fog's own ("_"-prefixed:
// deploy keys, database passwords).
func (s *Server) visibleSecretKeys(appID int64) []string {
	all, _ := s.store.SecretKeys(appID)
	out := []string{}
	for _, k := range all {
		if !strings.HasPrefix(k, "_") {
			out = append(out, k)
		}
	}
	return out
}

// adminAcknowledge is what an apply acknowledges on the operator's behalf:
// the four things a spec may not grant itself (apps.AppSpec's Acknowledge
// fields). A manifest's own are never read. Given, it is the whole of what
// the app is acknowledged for; left out, the app keeps what it has.
type adminAcknowledge struct {
	HostAccess []string `json:"hostAccess,omitempty"`
	RawSockets bool     `json:"rawSockets,omitempty"`
	LanAccess  []string `json:"lanAccess,omitempty"`
	Devices    []string `json:"devices,omitempty"`
}

func (a *adminAcknowledge) lay(spec *apps.AppSpec) {
	spec.AcknowledgeHostAccess = a.HostAccess
	spec.AcknowledgeRawSockets = a.RawSockets
	spec.AcknowledgeLanAccess = a.LanAccess
	spec.AcknowledgeDevices = a.Devices
}

func acknowledged(spec apps.AppSpec) adminAcknowledge {
	return adminAcknowledge{spec.AcknowledgeHostAccess, spec.AcknowledgeRawSockets, spec.AcknowledgeLanAccess, spec.AcknowledgeDevices}
}

type adminApplyReq struct {
	// Manifest is the document fog exports: the app's name and its spec.
	// The name may be left out; given, it must be the one in the path.
	Manifest apps.Manifest `json:"manifest"`
	// Secrets are values to set. A name left out keeps its value; an empty
	// value deletes it.
	Secrets     map[string]string `json:"secrets,omitempty"`
	Acknowledge *adminAcknowledge `json:"acknowledge,omitempty"`
	// Deploy starts a deploy when the apply changed something, or when the
	// app's newest revision has never deployed.
	Deploy  bool   `json:"deploy,omitempty"`
	Comment string `json:"comment,omitempty"`
}

type adminApplyResp struct {
	Name   string `json:"name"`
	DryRun bool   `json:"dryRun,omitempty"`
	// Created says the app did not exist. Changed says the apply wrote (or,
	// on a dry run, would write) a revision or a secret.
	Created bool `json:"created,omitempty"`
	Changed bool `json:"changed"`
	// Changes are the spec's, "kept" lines included; SecretsChanged names
	// the secrets whose value was set or deleted.
	Changes        []apps.ManifestChange `json:"changes"`
	SecretsChanged []string              `json:"secretsChanged"`
	// Problem is why this spec would be refused, on a dry run.
	Problem string `json:"problem,omitempty"`
	Rev     int64  `json:"rev,omitempty"`
	// Deploying says a deploy was started. Waiting says why one was not,
	// though asked for: "deployKey" for an app built from a repository
	// whose key (DeployPublicKey) has yet to be given to the git host.
	Deploying       bool   `json:"deploying,omitempty"`
	Waiting         string `json:"waiting,omitempty"`
	DeployPublicKey string `json:"deployPublicKey,omitempty"`
}

func (s *Server) handleAdminApply(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	dryRun := r.URL.Query().Get("dryRun") == "1"
	tok := adminTokenOf(r)
	if !dryRun && !tok.CanWrite() {
		forbidden(w, "the token "+tok.Name+" is read-only: it may only ask what an apply would do (?dryRun=1)")
		return
	}
	var req adminApplyReq
	if !readJSON(w, r, &req) {
		return
	}
	if req.Manifest.Name != "" && req.Manifest.Name != name {
		badRequest(w, fmt.Sprintf("this manifest is for %q, not %q", req.Manifest.Name, name))
		return
	}
	if err := apps.ValidateName(name); err != nil {
		badRequest(w, err.Error())
		return
	}
	actor := s.actor(r)
	manifest := req.Manifest.Spec
	// A manifest never acknowledges anything for itself (MergeManifest).
	(&adminAcknowledge{}).lay(&manifest)
	res := adminApplyResp{Name: name, DryRun: dryRun, Changes: []apps.ManifestChange{}, SecretsChanged: []string{}}

	app, err := s.store.AppByName(name)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		writeError(w, err)
		return
	}
	if app == nil {
		s.adminCreate(w, r, name, manifest, &req, &res, actor)
		return
	}

	current, err := apps.LatestSpec(s.store, app.ID)
	if err != nil {
		writeError(w, fmt.Errorf("app %s: %w", name, err))
		return
	}
	d, err := s.store.AppDeclaration(app.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		writeError(w, err)
		return
	}
	previous := apps.AppSpec{}
	if p := declarationOf(d); p != nil {
		previous = *p
	}
	merged, changes, err := apps.ApplyManifest(*current, previous, manifest)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	if req.Acknowledge != nil {
		req.Acknowledge.lay(&merged)
		if !acksSame(acknowledged(*current), acknowledged(merged)) {
			changes = append(changes, apps.ManifestChange{Section: "acknowledgements", What: "changed"})
		}
	}
	res.Changes = append(res.Changes, changes...)
	secrets := s.changedSecrets(app.ID, req.Secrets)
	res.SecretsChanged = sortedNames(secrets)
	specChanged := !apps.SameSpec(*current, merged)
	res.Changed = specChanged || len(secrets) > 0

	if dryRun {
		if err := s.engine.CheckSpec(name, &merged); err != nil {
			res.Problem = err.Error()
		}
		writeJSON(w, http.StatusOK, res)
		return
	}
	latest, _, err := apps.SpecAt(s.store, app.ID, 0)
	if err != nil {
		writeError(w, err)
		return
	}
	res.Rev = latest.Rev
	deploy := req.Deploy && (res.Changed || app.CurrentRev != latest.Rev)
	if deploy {
		// The same two refusals a save-and-deploy in the UI meets, made
		// before anything is written.
		if held, _ := s.engine.ReviewPending(name); held {
			conflict(w, (&apps.ErrReviewPending{App: name}).Error())
			return
		}
		if s.engine.Deploying(name) {
			conflict(w, name+" is deploying: apply again when it has finished")
			return
		}
	}
	if res.Changed {
		comment := req.Comment
		if comment == "" {
			comment = "applied by " + actor
		}
		rev, err := s.engine.UpdateSpecRev(r.Context(), name, &merged, secrets, comment, actor)
		if err != nil {
			badRequest(w, err.Error())
			return
		}
		res.Rev = rev
		// An apply is the operator's own act, as a save in the UI is: what
		// it acknowledges, they approve (apps/approvals.go).
		if err := s.engine.ApproveSpec(name, &merged, actor); err != nil {
			writeError(w, err)
			return
		}
	}
	if err := s.declare(app.ID, manifest, actor); err != nil {
		writeError(w, err)
		return
	}
	if deploy {
		s.adminDeploy(app.ID, name, &merged, actor, &res)
	}
	writeJSON(w, http.StatusOK, res)
}

// adminCreate is an apply to a name no app has: the manifest becomes the
// app, as an install in the UI does.
func (s *Server) adminCreate(w http.ResponseWriter, r *http.Request, name string, manifest apps.AppSpec, req *adminApplyReq, res *adminApplyResp, actor string) {
	spec := manifest
	if req.Acknowledge != nil {
		req.Acknowledge.lay(&spec)
	}
	_, changes, err := apps.ApplyManifest(apps.AppSpec{}, apps.AppSpec{}, manifest)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	res.Created, res.Changed = true, true
	res.Changes = append(res.Changes, changes...)
	for k, v := range req.Secrets {
		if v != "" {
			res.SecretsChanged = append(res.SecretsChanged, k)
		}
	}
	sort.Strings(res.SecretsChanged)

	problem := catalog.PreflightSpec(s.catalogs.Entries(), spec, hostcpu.Detect())
	if res.DryRun {
		if problem == "" {
			if err := s.engine.CheckSpec(name, &spec); err != nil {
				problem = err.Error()
			}
		}
		res.Problem = problem
		writeJSON(w, http.StatusOK, res)
		return
	}
	if problem != "" {
		writeErr(w, http.StatusUnprocessableEntity, problem)
		return
	}
	// Mount what it needs of the apps it uses before the first revision
	// (handleCreateApp).
	spec.GrantRequired()
	s.wireSpec(name, &spec)
	if err := s.engine.Create(r.Context(), name, &spec, req.Secrets, actor); err != nil {
		badRequest(w, err.Error())
		return
	}
	s.recordOrigin(name, store.AppOrigin{Kind: "manifest"}, manifest)
	if err := s.engine.ApproveSpec(name, &spec, actor); err != nil {
		writeError(w, err)
		return
	}
	app, err := s.store.AppByName(name)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.declare(app.ID, manifest, actor); err != nil {
		writeError(w, err)
		return
	}
	s.auditAs(actor, "app.apply", name, map[string]any{"created": true})
	s.goSafe("wiring", func() { s.wireConsumersOf(s.bgContext(), name, actor) })
	if rev, _, err := apps.SpecAt(s.store, app.ID, 0); err == nil {
		res.Rev = rev.Rev
	}
	if req.Deploy {
		s.adminDeploy(app.ID, name, &spec, actor, res)
	}
	writeJSON(w, http.StatusCreated, res)
}

// adminDeploy starts the deploy an apply asked for. An app built from a
// repository that has never deployed is waiting for its deploy key to
// reach the git host, as it does in the UI's setup flow: the answer hands
// the key over, and a deploy is started all the same — it succeeds once
// the key is in place, and the next apply tries again if it was not.
func (s *Server) adminDeploy(appID int64, name string, spec *apps.AppSpec, actor string, res *adminApplyResp) {
	if spec.Source.Type == "git" {
		if app, err := s.store.AppByID(appID); err == nil && app.CurrentRev == 0 {
			if gi, err := s.engine.GitInfo(appID, name); err == nil {
				res.Waiting, res.DeployPublicKey = "deployKey", gi.DeployPublicKey
			}
		}
	}
	s.deployAsync("deploy after apply", name, 0, actor)
	res.Deploying = true
}

// declare keeps manifest as the one last applied to the app.
func (s *Server) declare(appID int64, manifest apps.AppSpec, actor string) error {
	raw, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	return s.store.SetAppDeclaration(store.AppDeclaration{AppID: appID, Manifest: string(raw), Actor: actor})
}

// changedSecrets are the secrets of given whose value differs from the one
// the app holds: a value to set, or "" to delete one it has. Comparing here
// is what lets an apply carrying the same secrets every time change nothing,
// without a secret ever being read back to the caller.
func (s *Server) changedSecrets(appID int64, given map[string]string) map[string]string {
	out := map[string]string{}
	held := vault.Secrets{Store: s.store, Vault: s.vault}
	for k, v := range given {
		cur, err := held.Get(appID, k)
		switch {
		case err != nil && v == "": // nothing to delete
		case err != nil || cur != v:
			out[k] = v
		}
	}
	return out
}

func sortedNames(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func acksSame(a, b adminAcknowledge) bool {
	return a.RawSockets == b.RawSockets && slices.Equal(a.HostAccess, b.HostAccess) &&
		slices.Equal(a.LanAccess, b.LanAccess) && slices.Equal(a.Devices, b.Devices)
}
