package server

import (
	"sync"
	"time"
)

// ttlCache keeps one computed value for a while. One caller computes at a
// time, outside the lock; while it does, the others are answered from the
// previous value instead of queueing behind it — a probe can spend ~30s of
// client timeouts behind a sick Docker daemon, and a slightly stale answer
// now beats a fresh one after that. With no previous value (the first
// request after startup or an invalidate) they wait for the computation:
// guessing would mean claiming a state nobody has observed.
//
// compute should detach from its caller's cancellation
// (context.WithoutCancel): its answer is shared state, and a caller hanging
// up mid-probe must not leave "unavailable" cached for the TTL.
type ttlCache[T any] struct {
	mu  sync.Mutex
	val T
	ok  bool
	at  time.Time
	// computing is non-nil while one goroutine is computing; it closes when
	// the value lands.
	computing chan struct{}
}

// get returns a value younger than ttl, computing a new one when there
// isn't.
func (c *ttlCache[T]) get(ttl time.Duration, compute func() T) T {
	return c.getErr(ttl, func() (T, error) { return compute(), nil })
}

// getErr is get for a computation that can fail. A failure is never cached:
// the previous value, however old, keeps being served and the next caller
// tries again, so one transient error can't stand as the answer for a whole
// TTL. With no previous value the failed computation's own result is
// returned, uncached.
func (c *ttlCache[T]) getErr(ttl time.Duration, compute func() (T, error)) T {
	for {
		c.mu.Lock()
		if c.ok && time.Since(c.at) < ttl {
			val := c.val
			c.mu.Unlock()
			return val
		}
		if wait := c.computing; wait != nil {
			val, ok := c.val, c.ok
			c.mu.Unlock()
			if ok {
				return val
			}
			<-wait
			continue
		}
		wait := make(chan struct{})
		c.computing = wait
		c.mu.Unlock()
		return c.compute(wait, compute)
	}
}

func (c *ttlCache[T]) compute(wait chan struct{}, compute func() (T, error)) T {
	var val T
	var err error
	done := false
	// Deferred so a panicking compute doesn't leave every later caller
	// waiting on a computation that will never land.
	defer func() {
		c.mu.Lock()
		if done && err == nil {
			c.val, c.ok, c.at = val, true, time.Now()
		}
		c.computing = nil
		c.mu.Unlock()
		close(wait)
	}()
	val, err = compute()
	done = true
	if err != nil {
		c.mu.Lock()
		prev, ok := c.val, c.ok
		c.mu.Unlock()
		if ok {
			return prev
		}
	}
	return val
}

// invalidate drops the value so the next get computes again.
func (c *ttlCache[T]) invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	var zero T
	c.val, c.ok = zero, false
}
