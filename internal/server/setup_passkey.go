package server

// Setup's passkey (docs/setup.md, "The passkey"). Setup starts at whatever
// address the machine has, over plain http, and a passkey can only be made at
// the address it is for: https://fog.<domain>. So once that answers, the
// browser moves there, signed in as it was, and makes it.

import (
	"net/http"
	"net/url"
	"time"

	"gitea.lan/matthew/fog/internal/auth"
	"gitea.lan/matthew/fog/internal/store"
)

// setupMove is a session on its way to fog's own address, under the digest
// of the token that takes it there.
type setupMove struct {
	person int64
	amr    []string
	proven time.Time
}

// setupMoveTTL is how long the browser has to follow the address it is
// given: it goes there at once.
const setupMoveTTL = 2 * time.Minute

// setupProofAge is how long the sign-in setup began with stands for the
// operator's first passkey. Elsewhere it is credentialProofAge, but setup
// asks for a password at its start and the passkey near its end.
const setupProofAge = 2 * time.Hour

// setupsFirstPasskey says whether this session may add a passkey on the
// proof setup began with: only while setup is unfinished, and only the first.
func (s *Server) setupsFirstPasskey(pc *personCtx) bool {
	if !pc.Operator || !s.guideOpen() || pc.Session.AuthTime.IsZero() || time.Since(pc.Session.AuthTime) > setupProofAge {
		return false
	}
	has, err := s.store.HasPasskey(pc.Person.ID)
	return err == nil && !has
}

// setupMoveView is where setup carries on.
type setupMoveView struct {
	URL string `json:"url"`
}

// handleSetupMove answers the address, good once, that carries this browser
// to https://fog.<domain> still signed in.
func (s *Server) handleSetupMove(w http.ResponseWriter, r *http.Request) {
	if !s.requireGuide(w) {
		return
	}
	pc := s.currentPerson(r)
	// A browser's own session, as for anything that ends in a new way in.
	if !s.credentialSession(w, r, pc, false) {
		return
	}
	domain := s.baseDomain()
	if domain == "" {
		conflict(w, "fog has no domain yet")
		return
	}
	token, digest := auth.NewToken()
	s.setupMoves.Put(digest, setupMove{person: pc.Person.ID, amr: pc.Session.AMR, proven: pc.Session.AuthTime})
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, setupMoveView{
		URL: "https://fog." + domain + "/api/setup/continue?" + url.Values{"token": {token}}.Encode(),
	})
}

// handleSetupContinue is that address: it trades the token for a session on
// this host and opens the guide. One that is no good just opens fog, which
// asks for a sign-in.
func (s *Server) handleSetupContinue(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	home := func() { http.Redirect(w, r, "/", http.StatusSeeOther) }
	if !s.strangerAllowed(r, "setup-continue") {
		home()
		return
	}
	move, ok := s.setupMoves.Take(auth.DigestToken(r.URL.Query().Get("token")))
	if !ok || !s.guideOpen() {
		home()
		return
	}
	p, err := s.store.PersonByID(move.person)
	if err != nil || p.Role != store.PersonRoleOperator || p.Status != store.PersonStatusActive {
		home()
		return
	}
	token, id, err := s.mintPersonSession(r, p.ID, 0, "web", move.amr...)
	if err != nil {
		writeError(w, err)
		return
	}
	// Moving proves nothing new.
	if err := s.store.SetSessionProof(id, move.proven); err != nil {
		writeError(w, err)
		return
	}
	s.setSessionCookie(w, r, token)
	s.auditAs(p.Handle, "auth.claim", "", map[string]any{"via": "setup"})
	// Straight to the guide: the front page would send the browser there
	// too, but lose what the address carries after its # (passkey.tsx).
	http.Redirect(w, r, "/setup", http.StatusSeeOther)
}
