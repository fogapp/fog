package server

import (
	"net/http"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/build"
	"gitea.lan/matthew/fog/internal/store"
)

// homeNetworkOffer is what an app's fog.yaml says it would do with a place
// on the home network; empty for an app that says nothing.
func (s *Server) homeNetworkOffer(app *store.App, spec *apps.AppSpec) build.HomeNetworkManifest {
	b := s.repoBuilder()
	if b == nil || spec.Source.Type != "git" {
		return build.HomeNetworkManifest{}
	}
	return b.ReadRepoManifest(app.Name).HomeNetwork
}

type homeNetworkReq struct {
	On bool `json:"on"`
}

// handleAppHomeNetwork is the switch on an app's page that gives the
// process its fog.yaml names a place on the home network, at an address
// leased from the router (apps/lanlease.go). Turning it on is the
// operator's approval, as saving the acknowledgement in the spec editor is;
// the app is deployed onto it.
func (s *Server) handleAppHomeNetwork(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var req homeNetworkReq
	if !readJSON(w, r, &req) {
		return
	}
	app, ok := s.appFromPath(w, r)
	if !ok {
		return
	}
	spec, err := apps.LatestSpec(s.store, app.ID)
	if err != nil {
		badRequest(w, "could not read this app's configuration")
		return
	}
	offer := s.homeNetworkOffer(app, spec)
	if offer.Process == "" {
		badRequest(w, name+" doesn't say it does anything on the home network")
		return
	}
	changed, err := apps.SetHomeNetwork(spec, offer.Process, req.On)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	if !changed {
		writeJSON(w, http.StatusOK, s.engine.HomeNetwork(app, spec, offer.Process, offer.Why))
		return
	}
	held, _ := s.engine.ReviewPending(name)
	comment := "home network: off"
	if req.On {
		comment = "home network: on, at an address from the router"
	}
	actor := s.actor(r)
	if err := s.engine.UpdateSpec(r.Context(), name, spec, nil, comment, actor); err != nil {
		badRequest(w, "couldn't change "+name+"'s place on the home network — its configuration was rejected: "+err.Error())
		return
	}
	// The operator's own act, as a save in the spec editor is.
	if err := s.engine.ApproveSpec(name, spec, actor); err != nil {
		writeError(w, err)
		return
	}
	if !held && app.DesiredState == "running" {
		s.deployAsync("deploy for the home network", name, 0, actor)
	}
	writeJSON(w, http.StatusOK, s.engine.HomeNetwork(app, spec, offer.Process, offer.Why))
}
