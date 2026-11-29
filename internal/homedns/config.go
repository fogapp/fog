// Package homedns is the DNS server fog runs for the house: every device
// asks it, and it answers the household's own names itself — fog's
// wildcard, and whatever rewrites the household adds — blocks what the
// chosen blocklists name, and forwards the rest to an upstream resolver.
//
// It exists because the household's names are records in a public zone.
// A device can only find its apps while it can reach a resolver that
// reaches that zone, so an Internet outage used to take every app's name
// with it, and passkeys, which are bound to those names, as well. With the
// home's DNS server answering them from what fog already knows, they need
// nothing outside the house.
//
// The filtering engine is AdGuard's own library (urlfilter), so fog reads
// the same blocklists and rule syntax AdGuard Home does. The wire protocol
// is miekg/dns, in both directions.
package homedns

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strings"

	"gitea.lan/matthew/fog/internal/store"
)

// Setting is the store key the Config is kept under, as JSON.
const Setting = "home_dns"

// Config is everything Settings › Network › DNS holds.
type Config struct {
	// Enabled turns the server on. Off, nothing listens on port 53.
	Enabled bool `json:"enabled"`
	// Upstreams are the resolvers everything else is forwarded to, tried
	// in order: plain addresses, or tls:// and https:// URLs.
	Upstreams []string `json:"upstreams"`
	// LocalUpstream, when set, answers names only a home resolver knows
	// (.lan, .local, single labels) and reverse lookups of private
	// addresses: usually the router. Unset, those are answered "no such
	// name" rather than leaked to a public resolver.
	LocalUpstream string `json:"localUpstream"`
	// Rewrites are names answered here, ahead of everything but fog's own.
	Rewrites []Rewrite `json:"rewrites"`
	// Blocklists are the lists whose names are answered 0.0.0.0.
	Blocklists []Blocklist `json:"blocklists"`
	// Rules are the household's own filtering rules, in the lists' syntax:
	// "||ads.example^" blocks, "@@||ok.example^" allows through a list.
	Rules []string `json:"rules"`
	// PausedUntil (RFC 3339) switches blocking off until then.
	PausedUntil string `json:"pausedUntil,omitempty"`
}

// Rewrite answers Name with Answer. Name may begin "*." to cover every
// name beneath it; Answer is an IPv4 or IPv6 address.
type Rewrite struct {
	Name   string `json:"name"`
	Answer string `json:"answer"`
}

// Blocklist is one subscribed list.
type Blocklist struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	URL     string `json:"url"`
	Enabled bool   `json:"enabled"`
}

// DefaultUpstreams are Cloudflare's resolvers over HTTPS, by address: no
// name has to resolve before names can, and the queries are not readable
// on the way.
var DefaultUpstreams = []string{"https://1.1.1.1/dns-query", "https://1.0.0.1/dns-query"}

// DefaultBlocklist is the list a fresh config subscribes to: AdGuard's own
// DNS filter, the one AdGuard Home ships enabled.
var DefaultBlocklist = Blocklist{
	ID: "adguard-dns", Name: "AdGuard DNS filter", Enabled: true,
	URL: "https://adguardteam.github.io/AdGuardSDNSFilter/Filters/filter.txt",
}

// Default is the config before anyone has saved one.
// It is normalized like a saved one, so its empty lists are [] and not
// null to whoever reads it as JSON.
func Default() Config {
	return Config{Blocklists: []Blocklist{DefaultBlocklist}}.normalized()
}

// Load reads the config, Default when none is saved or it does not parse.
func Load(st *store.Store) Config {
	raw, _ := st.GetSetting(Setting)
	c := Default()
	if raw == "" {
		return c
	}
	var saved Config
	if json.Unmarshal([]byte(raw), &saved) != nil {
		return c
	}
	return saved.normalized()
}

// Save validates and stores the config.
func Save(st *store.Store, c Config) (Config, error) {
	c = c.normalized()
	if err := c.Validate(); err != nil {
		return c, err
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return c, err
	}
	return c, st.SetSetting(Setting, string(raw))
}

// normalized trims and lower-cases what is compared, and fills what a
// saved config may leave empty.
func (c Config) normalized() Config {
	var ups []string
	for _, u := range c.Upstreams {
		if u = strings.TrimSpace(u); u != "" {
			ups = append(ups, u)
		}
	}
	if len(ups) == 0 {
		ups = append(ups, DefaultUpstreams...)
	}
	c.Upstreams = ups
	c.LocalUpstream = strings.TrimSpace(c.LocalUpstream)
	rewrites := make([]Rewrite, 0, len(c.Rewrites))
	for _, r := range c.Rewrites {
		r.Name = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(r.Name), "."))
		r.Answer = strings.TrimSpace(r.Answer)
		if r.Name != "" || r.Answer != "" {
			rewrites = append(rewrites, r)
		}
	}
	c.Rewrites = rewrites
	lists := make([]Blocklist, 0, len(c.Blocklists))
	for _, b := range c.Blocklists {
		b.URL, b.Name = strings.TrimSpace(b.URL), strings.TrimSpace(b.Name)
		if b.URL == "" {
			continue
		}
		if b.ID == "" {
			b.ID = listID(b.URL)
		}
		if b.Name == "" {
			b.Name = b.URL
		}
		lists = append(lists, b)
	}
	c.Blocklists = lists
	rules := make([]string, 0, len(c.Rules))
	for _, r := range c.Rules {
		if r = strings.TrimSpace(r); r != "" {
			rules = append(rules, r)
		}
	}
	c.Rules = rules
	return c
}

// Validate reports the first thing wrong with the config, in words for
// the person who typed it.
func (c Config) Validate() error {
	for _, u := range c.Upstreams {
		if err := validUpstream(u); err != nil {
			return err
		}
	}
	if c.LocalUpstream != "" {
		if err := validUpstream(c.LocalUpstream); err != nil {
			return err
		}
	}
	seen := map[string]bool{}
	for _, r := range c.Rewrites {
		name := strings.TrimPrefix(r.Name, "*.")
		if !validName(name) {
			return fmt.Errorf("%q is not a name a rewrite can answer: use a hostname like nas.lan, or *.example.com for everything under it", r.Name)
		}
		if net.ParseIP(r.Answer) == nil {
			return fmt.Errorf("the rewrite for %s must answer with an IP address, not %q", r.Name, r.Answer)
		}
		if seen[r.Name+" "+ipFamily(r.Answer)] {
			return fmt.Errorf("%s has two rewrites of the same kind; keep one", r.Name)
		}
		seen[r.Name+" "+ipFamily(r.Answer)] = true
	}
	ids := map[string]bool{}
	for _, b := range c.Blocklists {
		u, err := url.Parse(b.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("the blocklist %q must be an http:// or https:// address of a list", b.URL)
		}
		if ids[b.ID] || ids[b.URL] {
			return fmt.Errorf("the blocklist %s is in the list twice", b.URL)
		}
		ids[b.ID], ids[b.URL] = true, true
	}
	return nil
}

func ipFamily(answer string) string {
	if ip := net.ParseIP(answer); ip != nil && ip.To4() == nil {
		return "AAAA"
	}
	return "A"
}

// validName reports whether s is a hostname: dot-separated labels of
// letters, digits, hyphens and underscores.
func validName(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
				return false
			}
		}
	}
	return true
}

// validUpstream accepts what newResolver dials: an address with an optional
// port, or a udp://, tcp://, tls:// or https:// URL.
func validUpstream(u string) error {
	bad := fmt.Errorf("%q is not a resolver fog can use: give an address like 9.9.9.9, or a URL like https://dns.quad9.net/dns-query or tls://1.1.1.1", u)
	if strings.Contains(u, "://") {
		p, err := url.Parse(u)
		if err != nil || p.Host == "" {
			return bad
		}
		switch p.Scheme {
		case "https", "tls", "udp", "tcp":
			return nil
		}
		return bad
	}
	host := u
	if h, _, err := net.SplitHostPort(u); err == nil {
		host = h
	}
	if net.ParseIP(strings.Trim(host, "[]")) == nil && !validName(strings.ToLower(host)) {
		return bad
	}
	return nil
}

// listID is a stable, filename-safe id for a list's URL.
func listID(rawURL string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(rawURL) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	id := strings.Trim(b.String(), "-")
	for strings.Contains(id, "--") {
		id = strings.ReplaceAll(id, "--", "-")
	}
	if len(id) > 80 {
		id = id[len(id)-80:]
	}
	return strings.Trim(id, "-")
}

// ValidName reports whether s is a hostname fog's DNS can be asked about.
func ValidName(s string) bool { return validName(strings.ToLower(strings.TrimSuffix(s, "."))) }
