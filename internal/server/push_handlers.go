// How a person is notified (docs/notify-contract.md): the browsers they
// subscribed to Web Push, their own ntfy topic, and their quiet hours. These
// are the person's, not any one feature's — fog's account notices and
// every app that notifies them (/app/v1/notify) go where these say.
package server

import (
	"net/http"
	"strings"

	"gitea.lan/matthew/fog/internal/ipguard"
	"gitea.lan/matthew/fog/internal/notify"
	"gitea.lan/matthew/fog/internal/push"
)

func (s *Server) handleNotifyPrefs(w http.ResponseWriter, r *http.Request) {
	pc := s.currentPerson(r)
	raw, err := s.store.PersonPrefs(pc.Person.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, push.ParsePrefs(raw))
}

func (s *Server) handlePutNotifyPrefs(w http.ResponseWriter, r *http.Request) {
	pc := s.currentPerson(r)
	var prefs push.Prefs
	if !readJSON(w, r, &prefs) {
		return
	}
	prefs.NtfyTopic = strings.TrimSpace(prefs.NtfyTopic)
	if prefs.NtfyTopic != "" && !notify.ValidTopic(prefs.NtfyTopic) {
		badRequest(w, "ntfy topic may hold only letters, digits, - and _ (at most 64)")
		return
	}
	// Where the person's alerts go — sign-ins and credential changes among
	// them — is the browser's own, freshly proven (signin_handlers_device.go):
	// moving the ntfy topic, or turning push off. Turning push on only adds
	// a channel, and a device may.
	if raw, err := s.store.PersonPrefs(pc.Person.ID); err == nil {
		if was := push.ParsePrefs(raw); (was.NtfyTopic != prefs.NtfyTopic || (was.PushEnabled && !prefs.PushEnabled)) && !s.freshBrowser(w, r) {
			return
		}
	}
	if _, err := s.store.MergePersonPrefs(pc.Person.ID, prefs.JSON()); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, prefs)
}

func (s *Server) handlePushVAPID(w http.ResponseWriter, r *http.Request) {
	if s.push == nil {
		writeErr(w, http.StatusServiceUnavailable, "push is not available on this fog")
		return
	}
	pub, err := s.push.VAPIDPublicKey()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"publicKey": pub})
}

// handlePushSubscribe files this browser's subscription for the person
// signed in to it. Filing one again is how a browser says it is still
// there: the page does it on every load, so a subscription that went with
// an ended session comes back when the person signs in again.
func (s *Server) handlePushSubscribe(w http.ResponseWriter, r *http.Request) {
	pc := s.currentPerson(r)
	var req struct {
		Endpoint string `json:"endpoint"`
		Keys     struct {
			P256dh string `json:"p256dh"`
			Auth   string `json:"auth"`
		} `json:"keys"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if !strings.HasPrefix(req.Endpoint, "https://") || req.Keys.P256dh == "" || req.Keys.Auth == "" {
		badRequest(w, "a push subscription needs an https endpoint and keys")
		return
	}
	// Fog will dial the endpoint: never one on its own network.
	if err := ipguard.CheckPublicURL(req.Endpoint, true); err != nil {
		badRequest(w, "a push endpoint must be a public https address")
		return
	}
	if err := s.store.PutPushSub(pc.Person.ID, pc.Session.ID, req.Endpoint, req.Keys.P256dh, req.Keys.Auth); err != nil {
		writeError(w, err)
		return
	}
	writeOK(w)
}

// handlePushUnsubscribe removes one subscription, named by its endpoint —
// which only the browser that made it knows, so a stolen credential cannot
// silence the alerts the person's other browsers get.
func (s *Server) handlePushUnsubscribe(w http.ResponseWriter, r *http.Request) {
	pc := s.currentPerson(r)
	endpoint := r.URL.Query().Get("endpoint")
	if endpoint == "" {
		badRequest(w, "name the subscription by its endpoint")
		return
	}
	if _, err := s.store.DeletePersonPushSub(pc.Person.ID, endpoint); err != nil {
		writeError(w, err)
		return
	}
	writeOK(w)
}
