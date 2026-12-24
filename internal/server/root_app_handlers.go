// The base domain's own address: <domain> sends people to one app, the one
// the operator chose. It redirects to the app's own address rather than
// serving the app there, so every app keeps exactly one address — its
// links, sign-in, passkeys and connections stay put — and the domain can
// be pointed at another app, or at none, at any time without breaking any
// of them.
package server

import (
	"net/http"
	"sort"
	"strings"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/proxy"
	"gitea.lan/matthew/fog/internal/store"
)

// rootAppCandidate is an app the domain could send people to, at the
// address it would send them to.
type rootAppCandidate struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type rootAppResponse struct {
	Domain string `json:"domain"`
	// App is the app chosen, "" for none.
	App string `json:"app"`
	// Target is where the domain redirects now, as the proxy serves it;
	// Problem says why it redirects nowhere although an app is chosen.
	Target  string `json:"target,omitempty"`
	Problem string `json:"problem,omitempty"`
	// Candidates are the apps that have an address to send people to.
	Candidates []rootAppCandidate `json:"candidates"`
	// The domain's own DNS record, as the keeper last found it.
	RecordIP     string `json:"recordIp,omitempty"`
	RecordError  string `json:"recordError,omitempty"`
	RecordTunnel bool   `json:"recordTunnel,omitempty"`
	DesiredIP    string `json:"desiredIp,omitempty"`
	// DNSManaged: fog holds a Cloudflare token and keeps the records.
	DNSManaged bool `json:"dnsManaged"`
}

type rootAppReq struct {
	App string `json:"app"`
}

func (s *Server) rootAppState() (rootAppResponse, error) {
	domain, _ := s.store.GetSetting(store.SettingBaseDomain)
	app, _ := s.store.GetSetting(store.SettingRootApp)
	res := rootAppResponse{Domain: domain, App: app, Candidates: []rootAppCandidate{}}
	if domain == "" {
		return res, nil
	}
	list, err := apps.WithSpecs(s.store)
	if err != nil {
		return res, err
	}
	held, _ := s.store.HeldApps()
	for _, a := range list {
		if held[a.Name] || a.Spec == nil || len(a.Spec.Routes) == 0 {
			continue
		}
		if u := apps.PublicURL(a.Name, a.Spec, domain); u != "" {
			res.Candidates = append(res.Candidates, rootAppCandidate{Name: a.Name, URL: u})
		}
	}
	sort.Slice(res.Candidates, func(i, j int) bool { return res.Candidates[i].Name < res.Candidates[j].Name })
	if app != "" && s.proxy != nil {
		to, why, err := s.proxy.RootRedirect()
		if err != nil {
			return res, err
		}
		res.Target, res.Problem = to, why
	}
	if _, err := s.store.GetSecret(0, proxy.SettingDNSToken); err == nil {
		res.DNSManaged = true
		st := s.keeper().Status()
		res.RecordIP, res.RecordError, res.RecordTunnel, res.DesiredIP = st.RootRecordIP, st.RootRecordError, st.RootRecordTunnel, st.DesiredIP
	}
	return res, nil
}

func (s *Server) handleRootAppGet(w http.ResponseWriter, r *http.Request) {
	res, err := s.rootAppState()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handleRootAppPut chooses the app the domain sends people to ("" for
// none), then has the proxy and the DNS record follow.
func (s *Server) handleRootAppPut(w http.ResponseWriter, r *http.Request) {
	var req rootAppReq
	if !readJSON(w, r, &req) {
		return
	}
	req.App = strings.TrimSpace(req.App)
	domain, _ := s.store.GetSetting(store.SettingBaseDomain)
	if domain == "" {
		badRequest(w, "set up a domain first")
		return
	}
	if req.App != "" {
		state, err := s.rootAppState()
		if err != nil {
			writeError(w, err)
			return
		}
		ok := false
		for _, c := range state.Candidates {
			ok = ok || c.Name == req.App
		}
		if !ok {
			badRequest(w, req.App+" has no address to send people to: it needs a route, and not to be held for review")
			return
		}
		if owner := s.domainOwner(domain); owner != "" {
			conflict(w, domain+" is already "+owner+"'s own address")
			return
		}
	}
	if err := s.store.SetSetting(store.SettingRootApp, req.App); err != nil {
		writeError(w, err)
		return
	}
	s.audit(r, "domain.root_app", req.App, map[string]any{"domain": domain})
	if s.proxy != nil {
		if err := s.proxy.Apply(r.Context()); err != nil {
			writeError(w, err)
			return
		}
	}
	// The domain's own record: kept while an app is chosen.
	s.keeper().Kick()
	res, err := s.rootAppState()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// domainOwner is the app whose route names the base domain itself, "" for
// none: a real address, which a redirect must not stand in front of.
func (s *Server) domainOwner(domain string) string {
	list, err := apps.WithSpecs(s.store)
	if err != nil {
		return ""
	}
	for _, a := range list {
		if a.Spec == nil {
			continue
		}
		for _, rt := range a.Spec.Routes {
			if strings.EqualFold(apps.RouteHost(a.Name, rt, domain), domain) {
				return a.Name
			}
		}
	}
	return ""
}
