package server

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/miekg/dns"

	"gitea.lan/matthew/fog/internal/homedns"
)

// Settings › Network › DNS: the DNS server fog runs for the house
// (internal/homedns).

// dnsView is GET /api/dns: the saved config and the server's state.
type dnsView struct {
	Config homedns.Config `json:"config"`
	Status homedns.Status `json:"status"`
}

func (s *Server) dnsView() dnsView {
	return dnsView{Config: homedns.Load(s.store), Status: s.homeDNS.Status()}
}

func (s *Server) handleDNSGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.dnsView())
}

// handleDNSPut saves the config and applies it before answering, so the
// page shows whether the server came up — a port already taken is said
// here, not discovered later.
func (s *Server) handleDNSPut(w http.ResponseWriter, r *http.Request) {
	var req homedns.Config
	if !readJSON(w, r, &req) {
		return
	}
	saved, err := homedns.Save(s.store, req)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	s.audit(r, "dns.update", "", map[string]any{
		"enabled": saved.Enabled, "rewrites": len(saved.Rewrites), "blocklists": len(saved.Blocklists), "rules": len(saved.Rules),
	})
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Second)
	defer cancel()
	s.homeDNS.Apply(ctx)
	// Lists just subscribed to are fetched behind the answer.
	s.homeDNS.Kick()
	writeJSON(w, http.StatusOK, s.dnsView())
}

// handleDNSRefresh fetches every enabled list now.
func (s *Server) handleDNSRefresh(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Minute)
	defer cancel()
	s.homeDNS.RefreshLists(ctx, true)
	writeJSON(w, http.StatusOK, s.dnsView())
}

// dnsQueries is GET /api/dns/queries.
type dnsQueries struct {
	Queries []homedns.Query `json:"queries"`
}

func (s *Server) handleDNSQueries(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 200
	}
	qs := s.homeDNS.Recent(limit, r.URL.Query().Get("blocked") == "1")
	if qs == nil {
		qs = []homedns.Query{}
	}
	writeJSON(w, http.StatusOK, dnsQueries{Queries: qs})
}

// dnsLookup is POST /api/dns/lookup's answer: what fog would say for a
// name, and — when another server is named — what that one says, side by
// side. It is how the move from another DNS server is checked before the
// router is changed.
type dnsLookup struct {
	Name  string                `json:"name"`
	Fog   homedns.LookupResult  `json:"fog"`
	Other *homedns.LookupResult `json:"other,omitempty"`
}

func (s *Server) handleDNSLookup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
		// Other is another DNS server's address to ask the same question.
		Other string `json:"other"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	name := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(req.Name)), ".")
	if !homedns.ValidName(name) {
		badRequest(w, "enter a name to look up, like photos.example.com")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	out := dnsLookup{Name: name, Fog: s.homeDNS.Lookup(ctx, name, dns.TypeA)}
	if other := strings.TrimSpace(req.Other); other != "" {
		res := homedns.LookupAt(ctx, other, name, dns.TypeA)
		out.Other = &res
	}
	writeJSON(w, http.StatusOK, out)
}

// dnsImport is POST /api/dns/import/adguard's answer: what was found, and
// with apply, the config after it was merged in.
type dnsImport struct {
	Found   *homedns.AdGuardImport `json:"found"`
	Applied bool                   `json:"applied"`
	View    *dnsView               `json:"view,omitempty"`
}

// handleDNSImportAdGuard reads an AdGuard Home's rewrites, lists, rules and
// upstreams through its API. Without apply it only reports what it found.
// The password is used for these requests and kept nowhere.
func (s *Server) handleDNSImportAdGuard(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL      string `json:"url"`
		Username string `json:"username"`
		Password string `json:"password"`
		Apply    bool   `json:"apply"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	found, err := homedns.FetchAdGuard(ctx, req.URL, req.Username, req.Password)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	out := dnsImport{Found: found}
	if req.Apply {
		if _, err := homedns.Save(s.store, homedns.Load(s.store).Merge(found)); err != nil {
			badRequest(w, err.Error())
			return
		}
		s.audit(r, "dns.import", "adguard", map[string]any{
			"rewrites": len(found.Rewrites), "blocklists": len(found.Blocklists), "rules": len(found.Rules),
		})
		s.homeDNS.Apply(ctx)
		s.homeDNS.Kick()
		view := s.dnsView()
		out.Applied, out.View = true, &view
	}
	writeJSON(w, http.StatusOK, out)
}
