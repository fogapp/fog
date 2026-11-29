// fog-shell/1 (docs/shell-contract.md): what a signed-in person may open
// from fog's own pages. Every app that signs them in with fog, or sits
// behind fog's gate, and that lets this person in is listed; an app that
// declares the contract also gets an entry beside fog's own pages, a count
// on it that fog asks the app for, and an action on a person.
package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/build"
	"gitea.lan/matthew/fog/internal/identity"
	"gitea.lan/matthew/fog/internal/oidc"
	"gitea.lan/matthew/fog/internal/store"
)

// shellBadgeTimeout is how long every app together has to answer with its
// count: the page is waiting, and a count is only a count.
const shellBadgeTimeout = 1500 * time.Millisecond

// shellView is GET /api/shell.
type shellView struct {
	Apps []shellApp `json:"apps"`
}

// shellApp is one app the person may open.
type shellApp struct {
	App string `json:"app"`
	// URL is the app's front door.
	URL string `json:"url"`
	// Nav is the entry the app asked for beside fog's own pages.
	Nav *shellNav `json:"nav,omitempty"`
	// Person is what the app does with a person.
	Person *shellPerson `json:"person,omitempty"`
}

type shellNav struct {
	Label string `json:"label"`
	Icon  string `json:"icon"`
	URL   string `json:"url"`
	// Badge is the app's count for this person; 0 shows nothing.
	Badge int `json:"badge"`
}

// shellPerson is an action on a person: URL carries {address} where the
// person's address, percent-encoded, goes.
type shellPerson struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

func (s *Server) handleShell(w http.ResponseWriter, r *http.Request) {
	pc := s.currentPerson(r)
	list, err := s.shellApps(pc.Person, pc.Session)
	if err != nil {
		writeError(w, err)
		return
	}
	s.fillShellBadges(r.Context(), pc.Person, list)
	out := make([]shellApp, len(list))
	for i, e := range list {
		out[i] = e.shellApp
	}
	writeJSON(w, http.StatusOK, shellView{Apps: out})
}

// shellEntry is a shellApp with what filling its badge takes.
type shellEntry struct {
	shellApp
	app   store.App
	badge bool
}

// shellApps lists the apps p may open, by name: those with a front door on
// the household's domain that fog decides sign-in for — its own sign-in or
// its gate — and whose policy lets p in. An app fog does not guard is not
// fog's to offer anyone.
func (s *Server) shellApps(p *store.Person, sess *store.PersonSession) ([]shellEntry, error) {
	all, err := s.store.ListApps()
	if err != nil {
		return nil, err
	}
	declared, err := s.store.AllAppShell()
	if err != nil {
		return nil, err
	}
	domain, _ := s.store.GetSetting(store.SettingBaseDomain)
	out := []shellEntry{}
	for _, app := range all {
		spec, err := apps.LatestSpec(s.store, app.ID)
		if err != nil {
			continue
		}
		host, gated := "", false
		for _, rt := range spec.Routes {
			if h := apps.RouteHost(app.Name, rt, domain); h != "" {
				if host == "" {
					host = h
				}
				gated = gated || rt.Auth
			}
		}
		if host == "" {
			continue
		}
		var client *oidc.Client
		if sc, err := s.store.OIDCClientForApp(app.ID); err == nil {
			client = toOIDCClient(sc)
		} else if !gated {
			continue
		}
		d, err := s.decideFor(app.ID, p, sess, identity.Request{}, client)
		if err != nil {
			return nil, err
		}
		if d.Outcome == identity.Deny {
			continue
		}
		e := shellEntry{shellApp: shellApp{App: app.Name, URL: "https://" + host}, app: app}
		if raw, ok := declared[app.ID]; ok {
			m := build.ParseShell(raw)
			if m.Nav != nil {
				e.Nav = &shellNav{Label: m.Nav.Label, Icon: m.Nav.Icon, URL: e.URL + m.Nav.Path}
				e.badge = m.Nav.Badge
			}
			if m.Person != nil {
				e.Person = &shellPerson{Label: m.Person.Label, URL: e.URL + m.Person.Path}
			}
		}
		out = append(out, e)
	}
	return out, nil
}

// fillShellBadges asks each app that keeps a count for p's, all at once. An
// app that is slow, down or answers nonsense shows no count: never an error
// on fog's own page.
func (s *Server) fillShellBadges(ctx context.Context, p *store.Person, list []shellEntry) {
	instance := s.fed.InstanceID()
	if instance == "" || p.UID == "" {
		return
	}
	path := "/fog/shell?" + url.Values{"person": {identity.Address(instance, p.UID)}}.Encode()
	ctx, cancel := context.WithTimeout(ctx, shellBadgeTimeout)
	defer cancel()
	var wg sync.WaitGroup
	for i := range list {
		if !list[i].badge || list[i].Nav == nil {
			continue
		}
		wg.Add(1)
		go func(e *shellEntry) {
			defer wg.Done()
			e.Nav.Badge = s.shellBadge(ctx, &e.app, path)
		}(&list[i])
	}
	wg.Wait()
}

// maxShellBadge is the largest count fog passes on.
const maxShellBadge = 9999

func (s *Server) shellBadge(ctx context.Context, app *store.App, path string) int {
	resp, err := s.appCaller().Open(ctx, app, path, http.Header{"Accept": {"application/json"}})
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0
	}
	var answer struct {
		Badge int `json:"badge"`
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	if err != nil || json.Unmarshal(body, &answer) != nil || answer.Badge < 0 {
		return 0
	}
	return min(answer.Badge, maxShellBadge)
}
