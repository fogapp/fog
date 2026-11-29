package homedns

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/AdguardTeam/urlfilter"
	"github.com/AdguardTeam/urlfilter/filterlist"
	"github.com/AdguardTeam/urlfilter/rules"
)

const (
	// listMaxBytes bounds one list: the largest in common use are a few
	// tens of megabytes.
	listMaxBytes = 64 << 20
	// RefreshEvery is how often subscribed lists are fetched again.
	RefreshEvery = 24 * time.Hour
	// rulesListID is the id the household's own rules are loaded under.
	rulesListID = 1
)

// ListStatus is one subscribed list as the settings page shows it.
type ListStatus struct {
	Blocklist
	Rules     int    `json:"rules"`
	FetchedAt string `json:"fetchedAt,omitempty"`
	Error     string `json:"error,omitempty"`
}

func (s *Server) listsDir() string { return filepath.Join(s.DataDir, "dns", "lists") }

func (s *Server) listPath(id string) string { return filepath.Join(s.listsDir(), id+".txt") }

// filter is one built engine and what it was built from. The storage holds
// the list files open, so a filter replaced by a newer one is closed.
type filter struct {
	engine  *urlfilter.DNSEngine
	storage *filterlist.RuleStorage
	names   map[rules.ListID]string // list id → the name the log shows
}

func (f *filter) close() {
	if f != nil && f.storage != nil {
		f.storage.Close()
	}
}

// match reports the rule that blocks host, if one does.
func (f *filter) match(host string) (rule, list string, blocked bool) {
	if f == nil || f.engine == nil {
		return "", "", false
	}
	res, ok := f.engine.Match(host)
	if !ok {
		return "", "", false
	}
	switch {
	case res.NetworkRule != nil && res.NetworkRule.Whitelist:
		return "", "", false
	case res.NetworkRule != nil:
		return res.NetworkRule.Text(), f.names[res.NetworkRule.GetFilterListID()], true
	case len(res.HostRulesV4) > 0:
		return res.HostRulesV4[0].Text(), f.names[res.HostRulesV4[0].GetFilterListID()], true
	case len(res.HostRulesV6) > 0:
		return res.HostRulesV6[0].Text(), f.names[res.HostRulesV6[0].GetFilterListID()], true
	}
	return "", "", false
}

// buildFilter loads the household's rules and every enabled list that has
// been fetched. A list not on disk yet is simply not in the filter; the
// next refresh brings it.
func (s *Server) buildFilter(c Config) (*filter, error) {
	f := &filter{names: map[rules.ListID]string{rulesListID: "Your rules"}}
	lists := []filterlist.Interface{filterlist.NewString(&filterlist.StringConfig{
		RulesText: strings.Join(c.Rules, "\n"), ID: rulesListID, IgnoreCosmetic: true,
	})}
	next := rules.ListID(rulesListID + 1)
	for _, b := range c.Blocklists {
		if !b.Enabled {
			continue
		}
		file, err := filterlist.NewFile(&filterlist.FileConfig{Path: s.listPath(b.ID), ID: next, IgnoreCosmetic: true})
		if err != nil {
			continue
		}
		lists = append(lists, file)
		f.names[next] = b.Name
		next++
	}
	storage, err := filterlist.NewRuleStorage(lists)
	if err != nil {
		for _, l := range lists {
			l.Close()
		}
		return nil, fmt.Errorf("loading the blocklists: %w", err)
	}
	f.storage, f.engine = storage, urlfilter.NewDNSEngine(storage)
	return f, nil
}

// listClient fetches blocklists: bounded in time, and never redirected off
// http(s).
var listClient = &http.Client{Timeout: 2 * time.Minute}

// fetchList downloads one list to disk, atomically: a failed or truncated
// download leaves the list as it was.
func (s *Server) fetchList(ctx context.Context, b Blocklist) error {
	if err := os.MkdirAll(s.listsDir(), 0o755); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.URL, nil)
	if err != nil {
		return err
	}
	res, err := listClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("the list's server answered HTTP %d", res.StatusCode)
	}
	tmp, err := os.CreateTemp(s.listsDir(), b.ID+".*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	n, err := io.Copy(tmp, io.LimitReader(res.Body, listMaxBytes+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	switch {
	case err != nil:
		return err
	case n > listMaxBytes:
		return fmt.Errorf("the list is larger than %d MB, which fog takes as a mistake", listMaxBytes>>20)
	case n == 0:
		return errors.New("the list came back empty")
	}
	return os.Rename(tmp.Name(), s.listPath(b.ID))
}

// countRules counts the lines of a list that are rules, not comments.
func countRules(path string) int {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	n := 0
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "!") && !strings.HasPrefix(line, "#") {
			n++
		}
	}
	return n
}
