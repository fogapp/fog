package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"gitea.lan/matthew/fog/internal/appcall"
	"gitea.lan/matthew/fog/internal/maintenance"
	"gitea.lan/matthew/fog/internal/store"
)

// devopRefused is Devop answering no to a hand-over call: its own first
// sentence when it gave one ({"errors": [...]}), else the status.
type devopRefused struct {
	status int
	msg    string
}

func (e *devopRefused) Error() string  { return e.msg }
func (e *devopRefused) NotFound() bool { return e.status == http.StatusNotFound }

func devopRefusal(resp *http.Response, raw []byte) error {
	var body struct {
		Errors []string `json:"errors"`
	}
	msg := fmt.Sprintf("Devop answered %s", resp.Status)
	if json.Unmarshal(raw, &body) == nil && len(body.Errors) > 0 {
		msg = "Devop: " + body.Errors[0]
	}
	return &devopRefused{status: resp.StatusCode, msg: msg}
}

// devopCallTimeout bounds one call to Devop. A submission reconciles its
// issues before it answers, so it is given longer than a read would need.
const devopCallTimeout = 20 * time.Second

// newDevop is the hand-over to Devop, calling it as fog calls any app.
func (s *Server) newDevop() *maintenance.Devop {
	return &maintenance.Devop{
		Store: s.store,
		Log:   s.log,
		Call: func(ctx context.Context, app *store.App, method, path string, body any) ([]byte, error) {
			ctx, cancel := context.WithTimeout(ctx, devopCallTimeout)
			defer cancel()
			return appcall.New(s.resolveApps).Refusing(devopRefusal).Call(ctx, app, method, path, body)
		},
		Link: func(*store.ErrorGroup) string {
			if u := s.fogURL(); u != "" {
				return u + "/inbox?tab=errors"
			}
			return ""
		},
	}
}

// HandoffLoop keeps handed-over problems up to date with Devop, and
// withdraws them when their error is gone.
func (s *Server) HandoffLoop(ctx context.Context) {
	s.mechanic.Devop.Loop(ctx, time.Minute)
}

// handleListHandoffs lists what fog has handed to Devop, newest first;
// ?standing=1 leaves out the withdrawn.
func (s *Server) handleListHandoffs(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListHandoffs(r.URL.Query().Get("standing") == "1", 200)
	if err != nil {
		writeError(w, err)
		return
	}
	out := make([]maintenance.HandoffView, 0, len(list))
	for _, h := range list {
		out = append(out, maintenance.View(h))
	}
	writeJSON(w, http.StatusOK, out)
}

// handleHandOff hands a source ("error:12") to Devop, or says it again.
func (s *Server) handleHandOff(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Source string `json:"source"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	h, err := s.mechanic.Devop.Submit(r.Context(), req.Source, s.actor(r))
	switch {
	case errors.Is(err, maintenance.ErrNoDevop):
		conflict(w, err.Error())
	case err != nil:
		badRequest(w, err.Error())
	default:
		writeJSON(w, http.StatusOK, maintenance.View(*h))
	}
}

// handleTakeBack withdraws a handoff: the problem is fog's again.
func (s *Server) handleTakeBack(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		notFound(w, "no such handoff")
		return
	}
	h, err := s.store.HandoffByID(id)
	if err != nil {
		notFound(w, "no such handoff")
		return
	}
	if err := s.mechanic.Devop.Withdraw(r.Context(), h, s.actor(r), "taken back"); err != nil {
		conflict(w, err.Error())
		return
	}
	h, _ = s.store.HandoffByID(id)
	writeJSON(w, http.StatusOK, maintenance.View(*h))
}
