// An app notifying a person (docs/notify-contract.md): POST /app/v1/notify,
// for an app granted "notify" in its uses. The app says who and what; fog
// reaches them where they asked to be reached, and never says more than the
// app handed it.
package server

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/people"
	"gitea.lan/matthew/fog/internal/push"
	"gitea.lan/matthew/fog/internal/store"
)

// maxAppNotifications is how many one call may carry.
const maxAppNotifications = 100

type appNotification struct {
	// To is a person of this household: their person address
	// (person:<instance>/<id>) or their handle.
	To    string `json:"to"`
	Title string `json:"title"`
	Body  string `json:"body"`
	// URL is where a tap goes: a path on the app's first host, or an https
	// URL on one of its hosts. Empty opens the app.
	URL string `json:"url"`
	// Tag groups an app's notifications; fog scopes it to the app.
	Tag string `json:"tag"`
	// Urgent is not held back by quiet hours: for what names the person.
	Urgent bool `json:"urgent"`
}

func (s *Server) handleAppNotify(w http.ResponseWriter, r *http.Request) {
	app, ok := s.appAuthed(w, r)
	if !ok {
		return
	}
	spec, ok := s.appSpec(w, app)
	if !ok {
		return
	}
	if !spec.UsesGrant(apps.UsesNotify) {
		forbidden(w, `notifying people needs "notify" in this app's uses`)
		return
	}
	var req struct {
		Notifications []appNotification `json:"notifications"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if len(req.Notifications) == 0 || len(req.Notifications) > maxAppNotifications {
		badRequest(w, "send between 1 and 100 notifications")
		return
	}
	home := ""
	domain, _ := s.store.GetSetting(store.SettingBaseDomain)
	for _, rt := range spec.Routes {
		if h := apps.RouteHost(app.Name, rt, domain); h != "" {
			home = "https://" + h
			break
		}
	}
	instance := s.fed.InstanceID()
	notes := map[string]push.Notification{}
	var refs []string
	for i, n := range req.Notifications {
		title := strings.TrimSpace(n.Title)
		if title == "" || len(title) > 200 || len(n.Body) > 500 || len(n.Tag) > 100 {
			badRequest(w, "notification "+strconv.Itoa(i)+": a title (at most 200), a body of at most 500 and a tag of at most 100")
			return
		}
		ref, ok := personRef(instance, n.To)
		if !ok {
			badRequest(w, "notification "+strconv.Itoa(i)+": to must be a person of this household, by address or handle")
			return
		}
		link, ok := s.appNotifyURL(app, home, n.URL)
		if !ok {
			badRequest(w, "notification "+strconv.Itoa(i)+": url must be a path, or an https URL on one of "+app.Name+"'s own hosts")
			return
		}
		tag := "app-" + app.Name
		if n.Tag != "" {
			tag += "-" + n.Tag
		}
		if _, dup := notes[ref]; !dup {
			refs = append(refs, ref)
		}
		// One notice per person per call: a later one for the same person
		// replaces the earlier, as it would on their screen.
		notes[ref] = push.Notification{Title: title, Body: strings.TrimSpace(n.Body), URL: link, Tag: tag, Urgent: n.Urgent}
	}
	sent := 0
	if s.push != nil {
		sent = s.push.NotifyEach(refs, func(ref string) (push.Notification, bool) {
			n, ok := notes[ref]
			return n, ok
		})
	}
	// How many had a channel to try, never who: an app does not learn
	// which people turned notifications on.
	writeJSON(w, http.StatusAccepted, map[string]any{"accepted": len(refs), "sent": sent})
}

// personRef reads an app's "to" as a ref the push sender takes: the uid of
// a person address of this household, or a handle. Another household's
// people are not this fog's to notify.
func personRef(instance, to string) (string, bool) {
	to = strings.TrimSpace(to)
	if to == "" {
		return "", false
	}
	if strings.HasPrefix(to, "person:") {
		inst, uid, ok := strings.Cut(strings.TrimPrefix(to, "person:"), "/")
		if !ok || instance == "" || inst != instance || uid == "" || strings.Contains(uid, "/") {
			return "", false
		}
		return uid, true
	}
	h, err := people.LookupHandle(to)
	if err != nil {
		return "", false
	}
	return h, true
}

// appNotifyURL resolves where an app's notification leads: its own pages
// and nowhere else.
func (s *Server) appNotifyURL(app *store.App, home, raw string) (string, bool) {
	if home == "" {
		return "", raw == ""
	}
	if raw == "" {
		return home, true
	}
	if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") {
		return home + raw, true
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || !s.appServesHost(app, u.Host) {
		return "", false
	}
	return u.String(), true
}
