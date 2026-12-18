// Reading a link to another app's page (docs/pages-contract.md): an app
// granted "pages" says who gave it the link — a session of theirs that
// signed in to it — and who else will see what it makes of the page; fog
// finds the app the link is to, and asks it what the page says, as that
// person sees it, and which of the others may see it too.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/build"
	"gitea.lan/matthew/fog/internal/identity"
	"gitea.lan/matthew/fog/internal/oidc"
	"gitea.lan/matthew/fog/internal/store"
)

const (
	// pagesCallTimeout is how long fog waits for a provider: it is asked to
	// answer within 5 seconds.
	pagesCallTimeout = 8 * time.Second
	// pagesKeep is how long an answer, or a refusal, is kept: agents reading
	// one link at once make one call.
	pagesKeep = 10 * time.Second
	// pagesMaxWith is how many people besides the poster one read may name.
	pagesMaxWith = 200
	// pagesMaxText is the most of a page's text handed on.
	pagesMaxText = 64 << 10
)

// pagesReader is one person a page is read for, as fog vouches for them.
type pagesReader struct {
	Address string   `json:"address"`
	Sub     string   `json:"sub"`
	Roles   []string `json:"roles"`
	Poster  bool     `json:"poster,omitempty"`
}

// pagesAsk is what fog asks a provider (POST /fog/pages).
type pagesAsk struct {
	Path  string        `json:"path"`
	Query string        `json:"query,omitempty"`
	For   []pagesReader `json:"for"`
}

// pagesPage is what a provider answers, and what fog hands the consumer with
// app, public_url and reach added.
type pagesPage struct {
	Title     string   `json:"title"`
	Kind      string   `json:"kind,omitempty"`
	Text      string   `json:"text"`
	UpdatedAt string   `json:"updated_at,omitempty"`
	SeenBy    []string `json:"seen_by"`
	App       string   `json:"app"`
	PublicURL string   `json:"public_url"`
	Reach     string   `json:"reach" ts:"\"house\" | \"anywhere\""`
}

// pagesKept is one answer or refusal, kept for pagesKeep.
type pagesKept struct {
	at     time.Time
	status int
	page   *pagesPage
	err    string
}

// pagesCache keeps answers by provider, path, query and who they were read for.
type pagesCache struct {
	mu   sync.Mutex
	kept map[string]pagesKept
}

func (c *pagesCache) get(key string) (pagesKept, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	k, ok := c.kept[key]
	if !ok || time.Since(k.at) > pagesKeep {
		return pagesKept{}, false
	}
	return k, true
}

func (c *pagesCache) put(key string, k pagesKept) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.kept == nil {
		c.kept = map[string]pagesKept{}
	}
	for old, v := range c.kept {
		if time.Since(v.at) > pagesKeep {
			delete(c.kept, old)
		}
	}
	k.at = time.Now()
	c.kept[key] = k
}

// pagesRefusal is a provider's answer outside 2xx, its sentence kept.
type pagesRefusal struct {
	status int
	say    string
}

func (p *pagesRefusal) Error() string { return p.say }

func readPagesRefusal(resp *http.Response, raw []byte) error {
	var body struct {
		Errors []string `json:"errors"`
	}
	if (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusForbidden) &&
		json.Unmarshal(raw, &body) == nil && len(body.Errors) > 0 && strings.TrimSpace(body.Errors[0]) != "" {
		return &pagesRefusal{status: resp.StatusCode, say: body.Errors[0]}
	}
	return fmt.Errorf("app answered %s", resp.Status)
}

func (s *Server) handleAppPages(w http.ResponseWriter, r *http.Request) {
	consumer, ok := s.appAuthed(w, r)
	if !ok {
		return
	}
	spec, ok := s.appSpec(w, consumer)
	if !ok {
		return
	}
	if !spec.UsesGrant(apps.UsesPages) {
		forbidden(w, `reading other apps' pages needs "pages" in this app's uses`)
		return
	}
	var req struct {
		URL    string `json:"url"`
		Poster struct {
			SID string `json:"sid"`
		} `json:"poster"`
		With []string `json:"with"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if len(req.With) > pagesMaxWith {
		badRequest(w, "name at most 200 people in with")
		return
	}

	// The poster: a live session of theirs that signed in to this app.
	poster, posterSess, ok := s.pagesPoster(consumer, req.Poster.SID)
	if !ok {
		forbidden(w, "Whoever posted that link isn't signed in here any more.")
		return
	}

	link, err := url.Parse(strings.TrimSpace(req.URL))
	if err != nil || (link.Scheme != "https" && link.Scheme != "http") || link.Host == "" {
		badRequest(w, "url must be an http or https address")
		return
	}
	provider, providerSpec, ok := s.pagesProvider(link.Hostname())
	if !ok {
		writeErr(w, http.StatusNotFound, "That address isn't one of this household's apps.")
		return
	}
	contracts, err := s.store.AppContracts(provider.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	if !slices.Contains(contracts, build.PagesContract) {
		writeErr(w, http.StatusNotFound, pagesAppName(provider)+" doesn't let other apps read its pages.")
		return
	}

	// Who it is read for: the poster, whom the provider's policy must let in,
	// and everyone else named whom it lets in; whoever it doesn't is left out,
	// and so is never among those who may see it.
	var client *oidc.Client
	if sc, err := s.store.OIDCClientForApp(provider.ID); err == nil {
		client = toOIDCClient(sc)
	}
	inst := s.fed.InstanceID()
	d, err := s.decideFor(provider.ID, poster, posterSess, identity.Request{}, client)
	if err != nil {
		writeError(w, err)
		return
	}
	if d.Outcome == identity.Deny {
		forbidden(w, "You can't open "+pagesAppName(provider)+".")
		return
	}
	posterAddr := identity.Address(inst, poster.UID)
	readers := []pagesReader{{Address: posterAddr, Sub: posterAddr, Roles: []string{d.Role}, Poster: true}}
	seen := map[string]bool{posterAddr: true}
	for _, addr := range req.With {
		if seen[addr] {
			continue
		}
		seen[addr] = true
		uid, ok := strings.CutPrefix(addr, identity.Address(inst, ""))
		if !ok || uid == "" {
			continue // another household's: no app here knows them
		}
		p, err := s.store.PersonByUID(uid)
		if err != nil {
			continue
		}
		d, err := s.decideFor(provider.ID, p, &store.PersonSession{}, identity.Request{}, client)
		if err != nil {
			writeError(w, err)
			return
		}
		if d.Outcome == identity.Deny {
			continue
		}
		readers = append(readers, pagesReader{Address: addr, Sub: addr, Roles: []string{d.Role}})
	}

	ask := pagesAsk{Path: link.EscapedPath(), Query: link.RawQuery, For: readers}
	if ask.Path == "" {
		ask.Path = "/"
	}
	key := pagesKey(provider.ID, ask)
	kept, hit := s.pages.get(key)
	if !hit {
		kept = s.askPages(r.Context(), provider, ask)
		if kept.status != http.StatusBadGateway {
			s.pages.put(key, kept)
		}
	}
	if kept.page == nil {
		writeErr(w, kept.status, kept.err)
		return
	}
	out := *kept.page
	out.App = pagesAppName(provider)
	out.PublicURL = link.Scheme + "://" + link.Host
	out.Reach = "house"
	if providerSpec.PagesLeaveHouse {
		out.Reach = "anywhere"
	}
	writeJSON(w, http.StatusOK, out)
}

// pagesPoster is the person behind sid, when it is a live session of theirs
// that signed in to consumer and they are active.
func (s *Server) pagesPoster(consumer *store.App, sid string) (*store.Person, *store.PersonSession, bool) {
	if strings.TrimSpace(sid) == "" {
		return nil, nil, false
	}
	client, err := s.store.OIDCClientForApp(consumer.ID)
	if err != nil {
		return nil, nil, false
	}
	sess, p, err := s.store.SessionSignedInTo(sid, client.ClientID)
	if err != nil || p.Status != store.PersonStatusActive {
		return nil, nil, false
	}
	return p, sess, true
}

// pagesProvider is the app one of whose routes serves host.
func (s *Server) pagesProvider(host string) (*store.App, *apps.AppSpec, bool) {
	host = strings.ToLower(host)
	domain, _ := s.store.GetSetting(store.SettingBaseDomain)
	list, err := apps.WithSpecs(s.store)
	if err != nil {
		return nil, nil, false
	}
	for _, a := range list {
		if a.Spec == nil {
			continue
		}
		for _, rt := range a.Spec.Routes {
			if h := apps.RouteHost(a.Name, rt, domain); h != "" && strings.ToLower(h) == host {
				app := a.App
				return &app, a.Spec, true
			}
		}
	}
	return nil, nil, false
}

// askPages calls the provider, and reads its answer into what is kept.
func (s *Server) askPages(ctx context.Context, provider *store.App, ask pagesAsk) pagesKept {
	ctx, cancel := context.WithTimeout(ctx, pagesCallTimeout)
	defer cancel()
	raw, err := s.appCaller().Refusing(readPagesRefusal).Call(ctx, provider, http.MethodPost, "/fog/pages", ask)
	var refused *pagesRefusal
	switch {
	case errors.As(err, &refused):
		return pagesKept{status: refused.status, err: refused.say}
	case err != nil:
		return pagesKept{status: http.StatusBadGateway, err: pagesAppName(provider) + " couldn't say what that page says just now."}
	}
	var page pagesPage
	if json.Unmarshal(raw, &page) != nil || strings.TrimSpace(page.Text) == "" && strings.TrimSpace(page.Title) == "" {
		return pagesKept{status: http.StatusBadGateway, err: pagesAppName(provider) + " couldn't say what that page says just now."}
	}
	if len(page.Text) > pagesMaxText {
		page.Text = strings.ToValidUTF8(page.Text[:pagesMaxText], "") + "…"
	}
	// Only the people it was asked for, and always the poster, who was read
	// for: an address the provider made up is nobody's.
	asked := map[string]bool{}
	for _, one := range ask.For {
		asked[one.Address] = true
	}
	seenBy := []string{ask.For[0].Address}
	for _, addr := range page.SeenBy {
		if asked[addr] && !slices.Contains(seenBy, addr) {
			seenBy = append(seenBy, addr)
		}
	}
	page.SeenBy = seenBy
	page.App, page.PublicURL, page.Reach = "", "", ""
	return pagesKept{status: http.StatusOK, page: &page}
}

// pagesKey names one read: the provider, the page and who it was read for,
// in any order.
func pagesKey(providerID int64, ask pagesAsk) string {
	who := make([]string, 0, len(ask.For))
	for _, one := range ask.For {
		mark := ""
		if one.Poster {
			mark = "*"
		}
		who = append(who, mark+one.Address+"="+strings.Join(one.Roles, ","))
	}
	slices.Sort(who)
	return fmt.Sprintf("%d\x00%s\x00%s\x00%s", providerID, ask.Path, ask.Query, strings.Join(who, "\x00"))
}

// pagesAppName is how an app is named to a person: its name, capitalised.
func pagesAppName(app *store.App) string {
	if app.Name == "" {
		return "That app"
	}
	return strings.ToUpper(app.Name[:1]) + app.Name[1:]
}
