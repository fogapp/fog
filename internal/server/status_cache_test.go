package server

import (
	"errors"
	"testing"
	"time"
)

// A failed computation is never the cached answer: the last good value
// keeps being served, and the next caller tries again.
func TestTTLCacheKeepsTheLastValueOnError(t *testing.T) {
	var c ttlCache[string]
	fail := errors.New("store busy")
	if got := c.getErr(time.Hour, func() (string, error) { return "empty", fail }); got != "empty" {
		t.Fatalf("with nothing cached, a failure answers %q, want its own result", got)
	}
	calls := 0
	good := func() (string, error) { calls++; return "hosts", nil }
	if got := c.getErr(time.Hour, good); got != "hosts" || calls != 1 {
		t.Fatalf("the failure was cached: %q after %d computations", got, calls)
	}
	// Past its TTL, a failing read still answers with what was last read.
	c.mu.Lock()
	c.at = time.Now().Add(-2 * time.Hour)
	c.mu.Unlock()
	if got := c.getErr(time.Hour, func() (string, error) { return "empty", fail }); got != "hosts" {
		t.Fatalf("a failed refresh answered %q, want the last good value", got)
	}
	if got := c.getErr(time.Hour, good); got != "hosts" || calls != 2 {
		t.Fatalf("after a failed refresh: %q after %d computations, want a retry", got, calls)
	}
}

// While one caller computes, the others get the previous value at once
// instead of queueing behind it; with no previous value they wait.
func TestTTLCacheServesStaleWhileComputing(t *testing.T) {
	var c ttlCache[int]
	c.get(time.Hour, func() int { return 1 })
	c.mu.Lock()
	c.at = time.Now().Add(-2 * time.Hour)
	c.mu.Unlock()

	inside, release := make(chan struct{}), make(chan struct{})
	leader := make(chan int, 1)
	go func() {
		leader <- c.get(time.Hour, func() int { close(inside); <-release; return 2 })
	}()
	<-inside
	if got := c.get(time.Hour, func() int { t.Error("a second computation ran"); return 3 }); got != 1 {
		t.Fatalf("follower got %d, want the stale 1", got)
	}
	close(release)
	if got := <-leader; got != 2 {
		t.Fatalf("leader got %d, want 2", got)
	}

	c.invalidate()
	inside, release = make(chan struct{}), make(chan struct{})
	go func() { c.get(time.Hour, func() int { close(inside); <-release; return 4 }) }()
	<-inside
	waited := make(chan int, 1)
	go func() { waited <- c.get(time.Hour, func() int { return 5 }) }()
	select {
	case got := <-waited:
		t.Fatalf("with nothing cached, a follower answered %d without waiting", got)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	if got := <-waited; got != 4 {
		t.Fatalf("the waiting follower got %d, want 4", got)
	}
}
