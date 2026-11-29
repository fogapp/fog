package homedns

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/miekg/dns"
)

// AdGuardImport is what an AdGuard Home on the network holds that fog's
// DNS can take over: its rewrites, the lists it subscribes to, its own
// rules and its upstreams. Skipped says, in words, what could not be
// brought across and why.
type AdGuardImport struct {
	Rewrites   []Rewrite   `json:"rewrites"`
	Blocklists []Blocklist `json:"blocklists"`
	Rules      []string    `json:"rules"`
	Upstreams  []string    `json:"upstreams"`
	Skipped    []string    `json:"skipped"`
}

// adguardClient reads another DNS server's settings on the home network:
// short of patience, and never led elsewhere by a redirect with the
// household's AdGuard password in hand.
var adguardClient = &http.Client{
	Timeout:       15 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// FetchAdGuard reads an AdGuard Home's configuration through its API.
// base is its web address, e.g. http://192.168.1.11.
func FetchAdGuard(ctx context.Context, base, username, password string) (*AdGuardImport, error) {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("give AdGuard Home's address as you open it in a browser, like http://192.168.1.11")
	}
	get := func(path string, into any) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.JoinPath(path).String(), nil)
		if err != nil {
			return err
		}
		if username != "" {
			req.SetBasicAuth(username, password)
		}
		res, err := adguardClient.Do(req)
		if err != nil {
			return fmt.Errorf("AdGuard Home at %s could not be reached: %w", u.Host, err)
		}
		defer res.Body.Close()
		switch {
		case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
			return errors.New("AdGuard Home refused that username and password")
		case res.StatusCode != http.StatusOK:
			return fmt.Errorf("AdGuard Home answered HTTP %d for %s — is that address its web interface?", res.StatusCode, path)
		}
		body, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
		if err != nil {
			return err
		}
		if err := json.Unmarshal(body, into); err != nil {
			return fmt.Errorf("what %s answered for %s is not AdGuard Home's API", u.Host, path)
		}
		return nil
	}

	var rewrites []struct{ Domain, Answer string }
	if err := get("/control/rewrite/list", &rewrites); err != nil {
		return nil, err
	}
	var filtering struct {
		Filters []struct {
			URL     string `json:"url"`
			Name    string `json:"name"`
			Enabled bool   `json:"enabled"`
		} `json:"filters"`
		UserRules []string `json:"user_rules"`
	}
	if err := get("/control/filtering/status", &filtering); err != nil {
		return nil, err
	}
	var info struct {
		Upstreams []string `json:"upstream_dns"`
	}
	// Older versions lack the field; the upstreams are then left alone.
	_ = get("/control/dns_info", &info)

	imp := &AdGuardImport{Rewrites: []Rewrite{}, Blocklists: []Blocklist{}, Rules: []string{}, Upstreams: []string{}, Skipped: []string{}}
	for _, r := range rewrites {
		rw := Rewrite{Name: strings.ToLower(strings.TrimSuffix(strings.TrimSpace(r.Domain), ".")), Answer: strings.TrimSpace(r.Answer)}
		switch {
		case net.ParseIP(rw.Answer) == nil:
			imp.Skipped = append(imp.Skipped, fmt.Sprintf("The rewrite %s → %s points at a name, not an address. Fog's rewrites answer with addresses; add it with the address that name has.", rw.Name, rw.Answer))
		case !validName(strings.TrimPrefix(rw.Name, "*.")):
			imp.Skipped = append(imp.Skipped, fmt.Sprintf("The rewrite for %q is not a name fog can answer.", r.Domain))
		default:
			imp.Rewrites = append(imp.Rewrites, rw)
		}
	}
	for _, f := range filtering.Filters {
		fu, err := url.Parse(f.URL)
		if err != nil || (fu.Scheme != "http" && fu.Scheme != "https") {
			imp.Skipped = append(imp.Skipped, fmt.Sprintf("The list %q is a file on the AdGuard Home machine (%s), which fog cannot fetch.", f.Name, f.URL))
			continue
		}
		imp.Blocklists = append(imp.Blocklists, Blocklist{ID: listID(f.URL), Name: f.Name, URL: f.URL, Enabled: f.Enabled})
	}
	for _, r := range filtering.UserRules {
		if r = strings.TrimSpace(r); r != "" && !strings.HasPrefix(r, "!") && !strings.HasPrefix(r, "#") {
			imp.Rules = append(imp.Rules, r)
		}
	}
	for _, up := range info.Upstreams {
		up = strings.TrimSpace(up)
		switch {
		case up == "" || strings.HasPrefix(up, "#"):
		case strings.HasPrefix(up, "[/"):
			imp.Skipped = append(imp.Skipped, fmt.Sprintf("The upstream rule %s sends some domains to their own resolver. Fog has one setting for that, the local upstream, for home-only names.", up))
		case validUpstream(up) != nil:
			imp.Skipped = append(imp.Skipped, fmt.Sprintf("The upstream %s is of a kind fog does not speak (it speaks plain DNS, tls:// and https://).", up))
		default:
			imp.Upstreams = append(imp.Upstreams, up)
		}
	}
	return imp, nil
}

// Merge adds an import to a config: what is already there stays, by name
// for rewrites and by address for lists, and the imported upstreams
// replace the defaults only when the config still holds exactly those.
func (c Config) Merge(imp *AdGuardImport) Config {
	have := map[string]bool{}
	for _, r := range c.Rewrites {
		have[r.Name+" "+ipFamily(r.Answer)] = true
	}
	for _, r := range imp.Rewrites {
		if key := r.Name + " " + ipFamily(r.Answer); !have[key] {
			have[key] = true
			c.Rewrites = append(c.Rewrites, r)
		}
	}
	lists := map[string]bool{}
	for _, b := range c.Blocklists {
		lists[b.URL] = true
	}
	for _, b := range imp.Blocklists {
		if !lists[b.URL] {
			lists[b.URL] = true
			c.Blocklists = append(c.Blocklists, b)
		}
	}
	rules := map[string]bool{}
	for _, r := range c.Rules {
		rules[r] = true
	}
	for _, r := range imp.Rules {
		if !rules[r] {
			rules[r] = true
			c.Rules = append(c.Rules, r)
		}
	}
	if len(imp.Upstreams) > 0 && strings.Join(c.Upstreams, " ") == strings.Join(DefaultUpstreams, " ") {
		c.Upstreams = append([]string{}, imp.Upstreams...)
	}
	return c.normalized()
}

// LookupResult is one server's answer to one question, for the settings
// page's side-by-side check.
type LookupResult struct {
	Answers []string `json:"answers"`
	// Status is the response code in words: "ok", "no such name", …
	Status string `json:"status"`
	// How fog answered ("fog", "rewrite", "blocked", …); empty for another
	// server, which does not say.
	Result string  `json:"result,omitempty"`
	Rule   string  `json:"rule,omitempty"`
	Error  string  `json:"error,omitempty"`
	Ms     float64 `json:"ms"`
}

// Lookup answers name through fog's own pipeline, saved config and all,
// whether or not the server is switched on: it is how the page shows what
// fog would say before the router is pointed at it.
func (s *Server) Lookup(ctx context.Context, name string, qtype uint16) LookupResult {
	req := new(dns.Msg)
	req.SetQuestion(dns.Fqdn(strings.TrimSpace(name)), qtype)
	resp, q := s.Answer(ctx, req, "")
	out := describe(resp)
	out.Result, out.Rule, out.Ms = q.Result, q.Rule, q.Ms
	return out
}

// LookupAt asks another DNS server the same question.
func LookupAt(ctx context.Context, server, name string, qtype uint16) LookupResult {
	server = strings.TrimSpace(server)
	if _, _, err := net.SplitHostPort(server); err != nil {
		server = net.JoinHostPort(strings.Trim(server, "[]"), "53")
	}
	req := new(dns.Msg)
	req.SetQuestion(dns.Fqdn(strings.TrimSpace(name)), qtype)
	began := time.Now()
	resp, _, err := (&dns.Client{Timeout: 3 * time.Second}).ExchangeContext(ctx, req, server)
	if err != nil {
		return LookupResult{Answers: []string{}, Status: "no answer", Error: err.Error(), Ms: float64(time.Since(began).Microseconds()) / 1000}
	}
	out := describe(resp)
	out.Ms = float64(time.Since(began).Microseconds()) / 1000
	return out
}

func describe(resp *dns.Msg) LookupResult {
	out := LookupResult{Answers: []string{}}
	if resp == nil {
		out.Status = "no answer"
		return out
	}
	for _, rr := range resp.Answer {
		switch v := rr.(type) {
		case *dns.A:
			out.Answers = append(out.Answers, v.A.String())
		case *dns.AAAA:
			out.Answers = append(out.Answers, v.AAAA.String())
		case *dns.CNAME:
			out.Answers = append(out.Answers, "→ "+strings.TrimSuffix(v.Target, "."))
		}
	}
	switch resp.Rcode {
	case dns.RcodeSuccess:
		out.Status = "ok"
		if len(out.Answers) == 0 {
			out.Status = "no address of this kind"
		}
	case dns.RcodeNameError:
		out.Status = "no such name"
	case dns.RcodeServerFailure:
		out.Status = "could not be resolved"
	case dns.RcodeRefused:
		out.Status = "refused"
	default:
		out.Status = strings.ToLower(dns.RcodeToString[resp.Rcode])
	}
	return out
}
