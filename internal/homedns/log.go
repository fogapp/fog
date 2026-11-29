package homedns

import (
	"sync"
	"time"
)

// How a query was answered.
const (
	ResultFog       = "fog"       // one of the household's own names
	ResultRewrite   = "rewrite"   // a rewrite from Settings
	ResultBlocked   = "blocked"   // a blocklist or rule
	ResultCached    = "cached"    // an upstream answer still within its TTL
	ResultForwarded = "forwarded" // asked upstream
	ResultStale     = "stale"     // upstream unreachable: an expired answer
	ResultLocal     = "local"     // a home-only name, by the local upstream or refused
	ResultFailed    = "failed"    // no answer could be had
)

// Query is one line of the recent-queries view.
type Query struct {
	At     time.Time `json:"at"`
	Client string    `json:"client"`
	Name   string    `json:"name"`
	Type   string    `json:"type"`
	Result string    `json:"result"`
	// Rule is what blocked it: the rule's text, and List the list it came
	// from ("Your rules" for the household's own).
	Rule string `json:"rule,omitempty"`
	List string `json:"list,omitempty"`
	// Ms is how long the answer took.
	Ms float64 `json:"ms"`
}

// logSize is how many queries the view keeps. In memory only, by design:
// what the household looks up is nobody's to find on a disk.
const logSize = 2000

type queryLog struct {
	mu     sync.Mutex
	ring   []Query
	next   int
	counts map[string]int64
	since  time.Time
}

func (l *queryLog) add(q Query) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.counts == nil {
		l.counts, l.since = map[string]int64{}, q.At
	}
	l.counts[q.Result]++
	if len(l.ring) < logSize {
		l.ring = append(l.ring, q)
		return
	}
	l.ring[l.next] = q
	l.next = (l.next + 1) % logSize
}

// recent returns up to limit queries, newest first; with onlyBlocked, only
// those a list or rule stopped.
func (l *queryLog) recent(limit int, onlyBlocked bool) []Query {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]Query, 0, min(limit, len(l.ring)))
	for i := range l.ring {
		q := l.ring[(l.next-1-i+2*len(l.ring))%len(l.ring)]
		if onlyBlocked && q.Result != ResultBlocked {
			continue
		}
		if out = append(out, q); len(out) >= limit {
			break
		}
	}
	return out
}

func (l *queryLog) totals() (map[string]int64, time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make(map[string]int64, len(l.counts))
	for k, v := range l.counts {
		out[k] = v
	}
	return out, l.since
}
