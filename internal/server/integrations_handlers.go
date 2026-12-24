package server

// Integrations (docs/integrations-contract.md): the HTTP face of
// internal/integrations. Each handler decodes, calls the service, and maps
// its refusals to statuses; the service holds the logic.

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/identity"
	"gitea.lan/matthew/fog/internal/integrations"
	"gitea.lan/matthew/fog/internal/store"
)

// integrations is the service over this server's store, engine and app
// caller. Built per call: tests swap the engine and the endpoint seam after
// the server is made.
func (s *Server) integrations() *integrations.Service {
	svc := &integrations.Service{
		Store:     s.store,
		Apps:      s.appCaller().Refusing(integrations.Refusal),
		PublicURL: s.appPublicURL,
		Wire:      func(name string, spec *apps.AppSpec) { s.wireSpec(name, spec) },
		Log:       s.log,
	}
	// Left nil, not a nil *apps.Engine, so the service sees no engine.
	if s.engine != nil {
		svc.Specs = s.engine
	}
	return svc
}

// WantedApps names the installed apps that app can be connected to, or is,
// from its Integrations tab.
func (s *Server) WantedApps(app *store.App) ([]string, error) {
	near, err := s.integrations().Neighbours(app)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, n := range near {
		if n.Role == integrations.RoleProvider && n.Installed {
			out = append(out, n.App)
		}
	}
	return out, nil
}

// writeIntegrationError answers a service refusal with its own words and
// the status its kind means.
func writeIntegrationError(w http.ResponseWriter, err error) {
	var ie *integrations.Error
	if !errors.As(err, &ie) {
		writeError(w, err)
		return
	}
	status := http.StatusBadGateway
	switch {
	case errors.Is(ie, integrations.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(ie, integrations.ErrConflict):
		status = http.StatusConflict
	}
	writeErr(w, status, ie.Msg)
}

func (s *Server) handleListIntegrations(w http.ResponseWriter, r *http.Request) {
	consumer, ok := s.appFromPath(w, r)
	if !ok {
		return
	}
	out, err := s.integrations().List(r.Context(), consumer)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleConnectIntegration(w http.ResponseWriter, r *http.Request) {
	consumer, ok := s.appFromPath(w, r)
	if !ok {
		return
	}
	var req integrations.ConnectRequest
	if !readJSON(w, r, &req) {
		return
	}
	actor := s.actor(r)
	if len(req.Providers) > 0 {
		s.connectIntegrations(w, r, consumer, req, actor)
		return
	}
	consent, err := s.integrations().Connect(r.Context(), consumer, req, returnBase(r), actor)
	if err != nil {
		writeIntegrationError(w, err)
		return
	}
	if consent != "" {
		writeJSON(w, http.StatusAccepted, map[string]any{"consentUrl": consent})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"deploying": s.deployAfterIntegration(consumer, req.Deploy, actor)})
}

// connectIntegrations connects each provider in turn and redeploys once
// after them all, so connecting several doesn't queue a redeploy per
// provider behind the app's lock. Each connect stands alone: one refused
// leaves the others connected, and the answer says how each went.
func (s *Server) connectIntegrations(w http.ResponseWriter, r *http.Request, consumer *store.App, req integrations.ConnectRequest, actor string) {
	svc := s.integrations()
	list, err := svc.List(r.Context(), consumer)
	if err != nil {
		writeError(w, err)
		return
	}
	consent := map[string]bool{}
	for _, e := range append(list.Connected, list.Available...) {
		if e.Consent {
			consent[e.Provider] = true
		}
	}
	seen := map[string]bool{}
	for _, p := range req.Providers {
		if consent[p] {
			writeErr(w, http.StatusConflict, p+" asks for approval in "+p+" first — connect it on its own")
			return
		}
		if seen[p] {
			writeErr(w, http.StatusBadRequest, p+" is named twice")
			return
		}
		seen[p] = true
	}
	results := make([]integrations.ConnectResult, 0, len(req.Providers))
	connected := false
	for _, p := range req.Providers {
		res := integrations.ConnectResult{Provider: p}
		// No consent offer was asked of, so no consent URL comes back.
		if _, err := svc.Connect(r.Context(), consumer, integrations.ConnectRequest{Provider: p}, returnBase(r), actor); err != nil {
			var ie *integrations.Error
			if errors.As(err, &ie) {
				res.Error = ie.Msg
			} else {
				s.log.Error("integration: connect", "app", consumer.Name, "provider", p, "err", err)
				res.Error = "Couldn't connect to " + p
			}
		} else {
			connected = true
		}
		results = append(results, res)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"results":   results,
		"deploying": s.deployAfterIntegration(consumer, req.Deploy && connected, actor),
	})
}

// returnBase is fog's own address as the browser reaches it: the request's
// Origin (protect has already checked it is this host), else its Host.
func returnBase(r *http.Request) string {
	if o := r.Header.Get("Origin"); strings.HasPrefix(o, "https://") || strings.HasPrefix(o, "http://") {
		return o
	}
	return "https://" + r.Host
}

func (s *Server) handleDisconnectIntegration(w http.ResponseWriter, r *http.Request) {
	consumer, ok := s.appFromPath(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	actor := s.actor(r)
	changed, err := s.integrations().Disconnect(r.Context(), consumer, r.PathValue("provider"), q.Get("force") == "1", actor)
	if err != nil {
		writeIntegrationError(w, err)
		return
	}
	// A cancelled request set nothing, so there is nothing to redeploy.
	deploy := q.Get("deploy") == "1" && changed
	writeJSON(w, http.StatusOK, map[string]any{"deploying": s.deployAfterIntegration(consumer, deploy, actor)})
}

// deployAfterIntegration redeploys a running consumer when asked: its env
// is read only at deploy. A stopped app picks it up when it next starts.
func (s *Server) deployAfterIntegration(consumer *store.App, deploy bool, actor string) bool {
	if !deploy || !integrations.Running(consumer) {
		return false
	}
	s.deployAsync("deploy after integration", consumer.Name, 0, actor)
	return true
}

// handleIntegrationReturn is where the provider sends the person back
// after they answered a consent offer. Either way they land on the app's
// Integrations tab, which says how it went.
//
// Approved, the credential is claimed here, and then set in the consumer's
// spec off the request: setting it waits for the consumer's lock, which a
// deploy of it holds until it finishes, minutes on a cold build. The
// person waits for it at most integrationReturnWait; past that they land
// on the tab with ?connecting=, and fog finishes and redeploys on its own.
func (s *Server) handleIntegrationReturn(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	actor := s.actor(r)
	svc := s.integrations()
	ret := svc.Return(r.Context(), q.Get("state"), q.Get("result") == "approved", actor)
	if ret.Consumer == nil {
		http.Redirect(w, r, "/apps", http.StatusSeeOther)
		return
	}
	tab := "/apps/" + url.PathEscape(ret.Consumer.Name) + "/integrations?"
	if !ret.Claimed() {
		http.Redirect(w, r, tab+ret.Outcome, http.StatusSeeOther)
		return
	}
	type finished struct {
		ret       integrations.Returned
		deploying bool
	}
	done := make(chan finished, 1)
	claimed := ret
	s.goSafe("integration connect", func() {
		got := svc.Finish(s.bgContext(), claimed, actor)
		deploying := got.Connected && s.deployAfterIntegration(got.Consumer, got.Deploy, actor)
		done <- finished{got, deploying}
	})
	if s.integrationReturnWait > 0 {
		select {
		case f := <-done:
			next := tab + f.ret.Outcome
			if f.deploying {
				next += "&deploying=1"
			}
			http.Redirect(w, r, next, http.StatusSeeOther)
			return
		case <-time.After(s.integrationReturnWait):
		case <-r.Context().Done():
		}
	}
	http.Redirect(w, r, tab+"connecting="+url.QueryEscape(ret.Provider()), http.StatusSeeOther)
}

// handleAppIntegrations tells an app about the apps on the other end of a
// want with it — those it wants, and those that want it — so its own pages
// can offer to connect them (docs/integrations-contract.md, "From an app's
// own pages"). Connecting stays fog's: an entry an operator could connect
// now carries the page in fog where they do. With ?person=<address> that
// link is left out unless the person is an operator here, so the app shows
// nobody a button they can't use.
func (s *Server) handleAppIntegrations(w http.ResponseWriter, r *http.Request) {
	app, ok := s.appAuthed(w, r)
	if !ok {
		return
	}
	list, err := s.integrations().Neighbours(app)
	if err != nil {
		writeError(w, err)
		return
	}
	q := r.URL.Query()
	// Without a domain fog has no one address every browser reaches it at.
	base := s.fogURL()
	may := base != "" && (!q.Has("person") || s.operatorAddress(q.Get("person")))
	titles := map[string]string{}
	for _, e := range s.catalogEntries() {
		titles[e.ID] = e.Title
	}
	for i, n := range list {
		list[i].Title = titles[n.App]
		if !may || !n.Connectable() {
			continue
		}
		provider := n.App
		if n.Role == integrations.RoleConsumer {
			provider = app.Name
		}
		list[i].ConnectURL = base + "/apps/" + url.PathEscape(n.Consumer) + "/integrations?" +
			url.Values{"connect": {provider}}.Encode()
	}
	writeJSON(w, http.StatusOK, map[string]any{"integrations": list})
}

// operatorAddress is whether address (person:<instance>/<id>) names an
// operator of this household.
func (s *Server) operatorAddress(address string) bool {
	inst, err := s.fed.Identity()
	if err != nil {
		return false
	}
	uid, ok := strings.CutPrefix(address, identity.Address(inst.InstanceID, ""))
	if !ok || uid == "" {
		return false
	}
	p, err := s.store.PersonByUID(uid)
	return err == nil && p.Role == store.PersonRoleOperator
}

// handleIntegrationReturnAddress checks where an app asked the operator to
// be sent back to after connecting ({name} to {provider}, ?to=): an https
// page on a host of one of the two apps, and nowhere else, so a link into
// fog can never be made to end at a stranger's address. It answers the
// address and the app it belongs to.
func (s *Server) handleIntegrationReturnAddress(w http.ResponseWriter, r *http.Request) {
	consumer, ok := s.appFromPath(w, r)
	if !ok {
		return
	}
	u, err := url.Parse(r.URL.Query().Get("to"))
	if err != nil || u.Scheme != "https" || u.User != nil || u.Host == "" {
		badRequest(w, "the way back must be an https address")
		return
	}
	pair := []*store.App{consumer}
	if prov, err := s.store.AppByName(r.PathValue("provider")); err == nil {
		pair = append(pair, prov)
	}
	for _, a := range pair {
		if s.appServesHost(a, u.Host) {
			writeJSON(w, http.StatusOK, map[string]any{"url": u.String(), "app": a.Name})
			return
		}
	}
	badRequest(w, "the way back must be a page of one of the two apps")
}
