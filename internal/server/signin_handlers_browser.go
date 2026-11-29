// The browser's own session (docs/signin-contract.md "Sessions and logout").
// Only the genuine sign-in endpoints — password, passkey, joining, setup —
// mint a session, and it is a cookie. Some things are the browser's own to
// change and no bearer's: where a person's alerts go, how they sign in.
//
// Older releases minted two further kinds, for devices: a browser's device
// credential (issued as `chat`) and a native client's token (`device`).
// fog mints neither now, and a session of either kind left in its table is
// no one (pickSession).
package server

import (
	"net/http"

	"gitea.lan/matthew/fog/internal/store"
)

// freshBrowser answers for a request that changes where the person's
// alerts go unless the browser's own session, proven within minutes, is
// making it.
func (s *Server) freshBrowser(w http.ResponseWriter, r *http.Request) bool {
	own, _, ok := s.browserSession(r)
	if !ok {
		forbidden(w, "only your browser's own sign-in can change where your alerts go; use fog in your browser")
		return false
	}
	return s.credentialSession(w, r, own, true)
}

// browserSession is the browser's own session on r — a cookie, never a
// bearer or what was once a device's — or false.
func (s *Server) browserSession(r *http.Request) (*personCtx, string, bool) {
	pc, tok, ok := s.resolveSession(r)
	if !ok || retiredSession(pc.Session) {
		return nil, "", false
	}
	for _, name := range s.sessionCookieNames(r) {
		for _, v := range cookieValues(r, name) {
			if v == tok {
				return pc, tok, true
			}
		}
	}
	return nil, "", false
}

// retiredSession says a session is one of the kinds older releases minted
// for devices: tied to a device, or issued as a device's token or a device
// credential. They are no one now, whatever presents them.
func retiredSession(sess *store.PersonSession) bool {
	return sess.DeviceID != 0 || sess.IssuedAs == store.SessionDevice || store.IsChatCredential(sess.IssuedAs)
}
