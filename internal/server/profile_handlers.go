// A person's profile: the name and picture every app that signs them in
// with fog shows (docs/signin-contract.md "Profile"). The person sets both
// here, once; apps learn them from the ID token's name and picture, from
// /app/v1/people, and over SCIM.
//
// The picture is served from fog's own origin at /avatar/<key>, a random
// key kept for the person's lifetime, so the address an app stored shows
// the new picture after a change. It is public by that address — an app's
// page draws it with a plain <img> — and never listable.
package server

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"gitea.lan/matthew/fog/internal/auth"
	"gitea.lan/matthew/fog/internal/people"
	"gitea.lan/matthew/fog/internal/store"
)

// avatarURL is the person's picture as an absolute address apps can draw,
// or "" when they have none or fog has no domain to serve it under.
func (s *Server) avatarURL(p *store.Person) string {
	if p.Avatar == "" {
		return ""
	}
	base := s.fogURL()
	if base == "" {
		return ""
	}
	return base + p.Avatar
}

// handleUpdateOwnProfile is a person renaming themselves. A name left
// blank falls back to the handle, as the operator's rename does.
func (s *Server) handleUpdateOwnProfile(w http.ResponseWriter, r *http.Request) {
	pc := s.currentPerson(r)
	var req struct {
		DisplayName *string `json:"displayName"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.DisplayName != nil {
		name := people.ValidDisplayName(*req.DisplayName)
		if name == "" {
			name = pc.Person.Handle
		}
		if name != pc.Person.DisplayName {
			if err := s.store.SetPersonDisplayName(pc.Person.ID, name); err != nil {
				writeError(w, err)
				return
			}
			s.audit(r, "people.profile", pc.Person.Handle, map[string]any{"displayName": name})
			s.kickProvisioning()
		}
	}
	s.writeOwnProfile(w, pc.Person.ID)
}

// handlePutOwnAvatar takes the picture as the request body, any image type
// people.NormalizeAvatar reads, and keeps fog's own re-encoding of it.
func (s *Server) handlePutOwnAvatar(w http.ResponseWriter, r *http.Request) {
	pc := s.currentPerson(r)
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, people.AvatarMaxBytes))
	if err != nil {
		writeErr(w, http.StatusRequestEntityTooLarge, "that picture is too big: pick one under 4 MB")
		return
	}
	img, err := people.NormalizeAvatar(body)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	if _, err := s.store.SetPersonAvatar(pc.Person.ID, img); err != nil {
		writeError(w, err)
		return
	}
	s.audit(r, "people.avatar", pc.Person.Handle, map[string]any{"set": true})
	s.kickProvisioning()
	s.writeOwnProfile(w, pc.Person.ID)
}

func (s *Server) handleDeleteOwnAvatar(w http.ResponseWriter, r *http.Request) {
	pc := s.currentPerson(r)
	if err := s.store.DeletePersonAvatar(pc.Person.ID); err != nil {
		writeError(w, err)
		return
	}
	s.audit(r, "people.avatar", pc.Person.Handle, map[string]any{"set": false})
	s.kickProvisioning()
	s.writeOwnProfile(w, pc.Person.ID)
}

// profileView is what the profile page edits: the person as apps see them.
type profileView struct {
	Avatar      string `json:"avatar,omitempty"`
	DisplayName string `json:"displayName"`
	Handle      string `json:"handle"`
}

func (s *Server) writeOwnProfile(w http.ResponseWriter, id int64) {
	p, err := s.store.PersonByID(id)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, profileView{Avatar: p.Avatar, DisplayName: displayOr(p), Handle: p.Handle})
}

// handleAvatar serves a picture by its key: public, cacheable for a few
// minutes (an app holding the address without the latest ?v= catches up
// within them), and drawable from the household's other hosts.
func (s *Server) handleAvatar(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	if key == "" || len(key) > 64 || strings.ContainsAny(key, "/.") {
		http.NotFound(w, r)
		return
	}
	img, version, err := s.store.AvatarByKey(key)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		writeError(w, err)
		return
	}
	etag := `"` + strconv.FormatInt(version, 36) + `"`
	h := w.Header()
	h.Set("Content-Type", "image/png")
	h.Set("Cache-Control", "public, max-age=300")
	h.Set("ETag", etag)
	// Apps draw it from their own hosts; the household's sites only.
	h.Set("Cross-Origin-Resource-Policy", "same-site")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(img)))
	w.Write(img)
}

// handleSigninContinue is the person saying, on fog's "Continue as" page,
// that this sign-in is theirs. It marks the held request with their
// session; authorize then issues the code for that session and nobody
// else's (oidc_handlers.go). From fog's own page only: a sibling app's
// page shares fog's site and would otherwise click it for them.
func (s *Server) handleSigninContinue(w http.ResponseWriter, r *http.Request) {
	pc := s.currentPerson(r)
	if !fromFogsPage(w, r) {
		return
	}
	var req struct {
		ClientID   string `json:"clientId"`
		RequestURI string `json:"requestUri"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	token, ok := strings.CutPrefix(req.RequestURI, parURNPrefix)
	if !ok || token == "" {
		badRequest(w, "that sign-in isn't valid")
		return
	}
	if err := s.store.ChooseOIDCRequest(auth.DigestToken(token), req.ClientID, pc.Session.ID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusGone, "this sign-in has expired: go back to the app and sign in again")
			return
		}
		writeError(w, err)
		return
	}
	writeOK(w)
}
