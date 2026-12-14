package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/maintenance"
	"gitea.lan/matthew/fog/internal/patchreg"
	"gitea.lan/matthew/fog/internal/store"
)

// Patch, the public registry of recipes (maintenance/patch.go): the
// connection, browsing an app's patches, installing one, and publishing a
// local patch.

func (s *Server) handleGetPatchLink(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.maintConfig().LoadPatchLink())
}

func (s *Server) handlePutPatchLink(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL string `json:"url"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	l, err := s.maintConfig().SetPatchURL(req.URL)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	s.audit(r, "maintenance.patch.url", "patch", map[string]any{"url": l.URL})
	writeJSON(w, http.StatusOK, l)
}

func (s *Server) handleForgetPatch(w http.ResponseWriter, r *http.Request) {
	if err := s.maintConfig().ForgetPatch(); err != nil {
		writeError(w, err)
		return
	}
	s.audit(r, "maintenance.patch.forget", "patch", nil)
	writeJSON(w, http.StatusOK, s.maintConfig().LoadPatchLink())
}

// handleEnrollPatch starts the device flow; the answer is the code the
// operator approves on Patch.
func (s *Server) handleEnrollPatch(w http.ResponseWriter, r *http.Request) {
	name, _ := s.store.GetSetting(store.SettingServerName)
	if strings.TrimSpace(name) == "" {
		name = "fog"
	}
	e, err := s.maintConfig().StartPatchEnroll(r.Context(), name)
	if err != nil {
		patchError(w, err)
		return
	}
	s.audit(r, "maintenance.patch.enroll", "patch", nil)
	writeJSON(w, http.StatusOK, e)
}

func (s *Server) handlePollPatchEnroll(w http.ResponseWriter, r *http.Request) {
	l, err := s.maintConfig().PollPatchEnroll(r.Context())
	if err != nil {
		patchError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, l)
}

// handlePatchListings is an app's patches on Patch, searched by ?q=.
func (s *Server) handlePatchListings(w http.ResponseWriter, r *http.Request) {
	app, _, ok := s.gitApp(w, r)
	if !ok {
		return
	}
	cl, err := s.maintConfig().PatchClient()
	if err != nil {
		writeError(w, err)
		return
	}
	cards, err := cl.Listings(r.Context(), maintenance.PatchApp(app.Name), r.URL.Query().Get("q"))
	if err != nil {
		patchError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cards)
}

// patchInstallResult is an install: on the stack, or a case fitting it.
type patchInstallResult struct {
	Install maintenance.PatchInstall `json:"install"`
	Drift   maintenance.AppDrift     `json:"drift"`
}

// handleInstallFromPatch lays a patch from Patch onto the app's stack, or,
// when it doesn't apply to this version, opens a case to fit it.
func (s *Server) handleInstallFromPatch(w http.ResponseWriter, r *http.Request) {
	app, spec, ok := s.gitApp(w, r)
	if !ok {
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	res, err := s.installFromPatch(r.Context(), app, spec, strings.TrimSpace(req.ID), s.actor(r))
	var fe *fitError
	switch {
	case errors.As(err, &fe) && fe.off:
		conflict(w, err.Error())
	case errors.As(err, &fe):
		badRequest(w, err.Error())
	case err != nil:
		patchError(w, err)
	default:
		writeJSON(w, http.StatusOK, res)
	}
}

// fitError is an install whose diff didn't apply and whose fitting case
// couldn't be opened; off says Maintenance is turned off.
type fitError struct {
	msg string
	off bool
}

func (e *fitError) Error() string { return e.msg }

// installFromPatch lays a patch from Patch onto the app's stack, or opens a
// case to fit it.
func (s *Server) installFromPatch(ctx context.Context, app *store.App, spec *apps.AppSpec, id, actor string) (*patchInstallResult, error) {
	in, v, err := s.maintConfig().InstallFromPatch(ctx, s.engine.Builder, app, spec, id, actor)
	if err != nil {
		return nil, err
	}
	if !in.Applied {
		if !s.mechanic.LoadSettings().Enabled {
			return nil, &fitError{off: true, msg: "Patch's reference diff doesn't apply to this version (" + in.Reason + "), and fitting it needs the mechanic: turn Maintenance on in Settings › Server › Maintenance"}
		}
		c, err := s.mechanic.Open(ctx, maintenance.PatchCaseRequest(app.Name, v, in.Reason), actor)
		if err != nil {
			return nil, &fitError{msg: "Patch's reference diff doesn't apply to this version, and the mechanic couldn't take it on: " + err.Error()}
		}
		in.Case = c.ID
	}
	return &patchInstallResult{Install: *in, Drift: s.driftOf(ctx, app, spec)}, nil
}

// handleDraftPublish is what publishing a local patch would send: the
// recipe fog drafted, for the operator to read and edit, and the diff.
func (s *Server) handleDraftPublish(w http.ResponseWriter, r *http.Request) {
	app, spec, ok := s.gitApp(w, r)
	if !ok {
		return
	}
	defer s.engine.Builder.Downstream.Lock(app.Name)()
	d, _, err := maintenance.DraftPublish(r.Context(), s.engine.Builder, app, spec, r.PathValue("sha"))
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, d)
}

// handlePublishToPatch publishes a local patch with the recipe the
// operator approved.
func (s *Server) handlePublishToPatch(w http.ResponseWriter, r *http.Request) {
	app, spec, ok := s.gitApp(w, r)
	if !ok {
		return
	}
	var req struct {
		Recipe string `json:"recipe"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if !readJSON(w, r, &req) {
		return
	}
	out, err := s.maintConfig().PublishToPatch(r.Context(), s.engine.Builder, app, spec, r.PathValue("sha"), req.Recipe, s.actor(r))
	if err != nil {
		patchError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"published": out, "drift": s.driftOf(r.Context(), app, spec)})
}

// handleShareFit offers a patch case's fit to the patch's author on Patch.
func (s *Server) handleShareFit(w http.ResponseWriter, r *http.Request) {
	c, ok := s.caseFromPath(w, r)
	if !ok {
		return
	}
	rev, err := s.maintConfig().ShareFit(r.Context(), s.engine.Builder.Downstream, c, s.actor(r))
	if err != nil {
		patchError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"revision": rev})
}

// patchError answers a failed Patch call with what Patch said.
func patchError(w http.ResponseWriter, err error) {
	var pe *patchreg.Error
	switch {
	case errors.Is(err, patchreg.ErrNotEnrolled):
		conflict(w, err.Error())
	case errors.As(err, &pe) && pe.Status == http.StatusNotFound:
		notFound(w, err.Error())
	default:
		badRequest(w, err.Error())
	}
}

// PatchLoop checks Patch's revocation feed every hour, once this fog is
// enrolled, and raises a notice for each revoked patch an app runs.
func (s *Server) PatchLoop(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		if n, err := s.maintConfig().CheckRevocations(cctx, s.engine.Builder.Downstream); err != nil {
			s.log.Info("checking Patch's revocation feed", "err", err)
		} else if n > 0 {
			s.log.Warn("Patch revoked patches this box runs", "count", n)
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
