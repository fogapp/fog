package objstore

import (
	"errors"
	"net"
	"testing"
	"time"
)

// A connection is stalled when nothing moves in either direction. A read
// with nothing to read is not a stall while bytes are still going out —
// that is what a long upload looks like — and becomes one when they stop.
func TestStallConn(t *testing.T) {
	near, far := net.Pipe()
	defer near.Close()
	defer far.Close()
	const idle = 60 * time.Millisecond
	c := &stallConn{Conn: near, idle: idle}

	// The far end swallows what we send and never answers.
	go func() {
		buf := make([]byte, 64)
		for {
			if _, err := far.Read(buf); err != nil {
				return
			}
		}
	}()

	readDone := make(chan error, 1)
	began := time.Now()
	go func() {
		_, err := c.Read(make([]byte, 1))
		readDone <- err
	}()

	// Keep uploading for several idle periods: the read must not give up.
	stop := time.Now().Add(5 * idle)
	for time.Now().Before(stop) {
		if _, err := c.Write([]byte("part")); err != nil {
			t.Fatalf("write: %v", err)
		}
		select {
		case err := <-readDone:
			t.Fatalf("the read gave up after %s while the upload was moving: %v", time.Since(began), err)
		case <-time.After(idle / 4):
		}
	}
	// The upload stops; now the silence is a stall.
	select {
	case err := <-readDone:
		var ne net.Error
		if !errors.As(err, &ne) || !ne.Timeout() {
			t.Fatalf("a stalled read ended with %v, want a timeout", err)
		}
	case <-time.After(10 * idle):
		t.Fatal("a stalled connection was never given up")
	}
}
