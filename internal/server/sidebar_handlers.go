// A person's sidebar: the order of what is in it, what they took out of
// it, the folders they made and which app they put in which. It is theirs,
// kept with their other preferences, so it follows them from one browser
// to the next and two admins of one fog need not agree. Home lays its apps
// out the same way.
//
// An app starts where it prescribes (AppSpec.Folder, and out of the list
// while another app names it a dependency); everything here is what the
// person changed from that. Fog stores it and checks its shape, and the
// pages lay it out (frontend lib/arrangement.ts): an entry naming an app
// or a page that is gone is simply not shown, and comes back with it.
package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"gitea.lan/matthew/fog/internal/apps"
)

// sidebarPrefs is the person's "sidebar" preference.
type sidebarPrefs struct {
	// Order is the sidebar's entries below Home, top to bottom, by key:
	// one of fog's pages ("inbox", "drive", "docs", "connect",
	// "maintenance"), an app's own entry ("shell:<app>"), the Apps list
	// ("apps"), or a folder ("folder:<name>"). One not named keeps its
	// usual place among those that are.
	Order []string `json:"order"`
	// Hidden are the entries taken out, by the same keys, and the apps
	// taken out of the list ("app:<name>").
	Hidden []string `json:"hidden"`
	// Shown are the apps listed though they would not be: a dependency
	// the person wants in front of them.
	Shown []string `json:"shown"`
	// Folders are the folders the person made or kept, by name. A folder
	// an app prescribes needs no entry here to exist.
	Folders []string `json:"folders"`
	// Placed is where the person put an app: a folder's name, or "" for
	// the Apps list. An app not named is where it prescribes.
	Placed map[string]string `json:"placed"`
	// AppOrder is the apps in the person's order. Within the Apps list or
	// a folder, apps keep this order; one not named follows, by name.
	AppOrder []string `json:"appOrder"`
}

// The most entries one list of a sidebar may hold, and the longest key.
const (
	maxSidebarEntries = 1000
	maxSidebarKey     = 80
)

// parseSidebarPrefs reads the sidebar out of a preferences object. A
// person who chose under v0.15.23's App list and has not arranged anything
// since keeps the folders they hid then.
func parseSidebarPrefs(raw string) sidebarPrefs {
	var all struct {
		Sidebar *sidebarPrefs `json:"sidebar"`
		AppList struct {
			Folders map[string]string `json:"folders"`
		} `json:"appList"`
	}
	if raw != "" {
		json.Unmarshal([]byte(raw), &all)
	}
	p := sidebarPrefs{}
	if all.Sidebar != nil {
		p = *all.Sidebar
	} else {
		for name, mode := range all.AppList.Folders {
			if mode == "hidden" {
				p.Hidden = append(p.Hidden, "folder:"+name)
			}
		}
	}
	p.fill()
	return p
}

// fill gives every list a value, so the page reads arrays and never null.
func (p *sidebarPrefs) fill() {
	if p.Order == nil {
		p.Order = []string{}
	}
	if p.Hidden == nil {
		p.Hidden = []string{}
	}
	if p.Shown == nil {
		p.Shown = []string{}
	}
	if p.Folders == nil {
		p.Folders = []string{}
	}
	if p.AppOrder == nil {
		p.AppOrder = []string{}
	}
	if p.Placed == nil {
		p.Placed = map[string]string{}
	}
}

func (p sidebarPrefs) validate() error {
	for what, list := range map[string][]string{"order": p.Order, "hidden": p.Hidden, "shown": p.Shown, "appOrder": p.AppOrder} {
		if len(list) > maxSidebarEntries {
			return fmt.Errorf("%s holds more than %d entries", what, maxSidebarEntries)
		}
		for _, k := range list {
			if strings.TrimSpace(k) == "" || utf8.RuneCountInString(k) > maxSidebarKey {
				return fmt.Errorf("%s: %q is not an entry's key", what, k)
			}
		}
	}
	if len(p.Folders) > maxSidebarEntries || len(p.Placed) > maxSidebarEntries {
		return fmt.Errorf("more than %d folders or placed apps", maxSidebarEntries)
	}
	seen := map[string]bool{}
	for _, f := range p.Folders {
		if f == "" {
			return fmt.Errorf("a folder needs a name")
		}
		if err := apps.ValidateFolder(f); err != nil {
			return err
		}
		if seen[strings.ToLower(f)] {
			return fmt.Errorf("there are two folders named %q", f)
		}
		seen[strings.ToLower(f)] = true
	}
	for app, f := range p.Placed {
		if apps.ValidateName(app) != nil {
			return fmt.Errorf("placed: %q is not an app's name", app)
		}
		if err := apps.ValidateFolder(f); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) handleSidebarPrefs(w http.ResponseWriter, r *http.Request) {
	pc := s.currentPerson(r)
	raw, err := s.store.PersonPrefs(pc.Person.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, parseSidebarPrefs(raw))
}

func (s *Server) handlePutSidebarPrefs(w http.ResponseWriter, r *http.Request) {
	pc := s.currentPerson(r)
	var prefs sidebarPrefs
	if !readJSON(w, r, &prefs) {
		return
	}
	prefs.fill()
	if err := prefs.validate(); err != nil {
		badRequest(w, err.Error())
		return
	}
	patch, _ := json.Marshal(map[string]sidebarPrefs{"sidebar": prefs})
	if _, err := s.store.MergePersonPrefs(pc.Person.ID, string(patch)); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, prefs)
}
