package homedns

import (
	"sync"
	"time"

	"github.com/miekg/dns"
)

const (
	cacheMaxEntries = 20000
	cacheMaxTTL     = time.Hour
	cacheNegTTL     = time.Minute
	// staleFor is how long past its TTL an answer is kept for one purpose:
	// to be served when the upstream cannot be reached. A device that
	// looked a name up yesterday can still be told where it was, which
	// through an outage is nearly always where it still is.
	staleFor    = 24 * time.Hour
	staleAnswer = 30 * time.Second
)

type cacheKey struct {
	name  string
	qtype uint16
}

type cacheEntry struct {
	msg     *dns.Msg
	stored  time.Time
	expires time.Time
}

// cache holds upstream answers until their TTL runs out, and for a day
// beyond that as stale.
type cache struct {
	mu sync.Mutex
	m  map[cacheKey]cacheEntry
}

// get returns a copy of the cached answer for q with its TTLs counted
// down. fresh is false for an entry past its TTL, which the caller serves
// only when it has nothing better.
func (c *cache) get(q dns.Question, now time.Time) (msg *dns.Msg, fresh, ok bool) {
	c.mu.Lock()
	e, ok := c.m[cacheKey{q.Name, q.Qtype}]
	c.mu.Unlock()
	if !ok || now.After(e.expires.Add(staleFor)) {
		return nil, false, false
	}
	msg = e.msg.Copy()
	fresh = now.Before(e.expires)
	left := uint32(staleAnswer / time.Second)
	if fresh {
		left = uint32(e.expires.Sub(now) / time.Second)
	}
	for _, section := range [][]dns.RR{msg.Answer, msg.Ns} {
		for _, rr := range section {
			if h := rr.Header(); h.Ttl > left || !fresh {
				h.Ttl = left
			}
		}
	}
	return msg, fresh, true
}

// put stores a successful or negative answer.
func (c *cache) put(q dns.Question, msg *dns.Msg, now time.Time) {
	if msg == nil || msg.Truncated || (msg.Rcode != dns.RcodeSuccess && msg.Rcode != dns.RcodeNameError) {
		return
	}
	ttl := cacheNegTTL
	if len(msg.Answer) > 0 {
		ttl = cacheMaxTTL
		for _, rr := range msg.Answer {
			if t := time.Duration(rr.Header().Ttl) * time.Second; t < ttl {
				ttl = t
			}
		}
	}
	if ttl <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[cacheKey]cacheEntry{}
	}
	if len(c.m) >= cacheMaxEntries {
		// Room for a tenth more: the expired first, then whatever the map
		// hands over. Rough, bounded, and off the common path.
		drop := cacheMaxEntries / 10
		for k, e := range c.m {
			if now.After(e.expires) {
				delete(c.m, k)
				drop--
			}
			if drop <= 0 {
				break
			}
		}
		for k := range c.m {
			if drop <= 0 {
				break
			}
			delete(c.m, k)
			drop--
		}
	}
	c.m[cacheKey{q.Name, q.Qtype}] = cacheEntry{msg: msg.Copy(), stored: now, expires: now.Add(ttl)}
}

func (c *cache) clear() {
	c.mu.Lock()
	c.m = nil
	c.mu.Unlock()
}

func (c *cache) size() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.m)
}
