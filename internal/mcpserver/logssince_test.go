package mcpserver

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gitea.lan/matthew/fog/internal/dockerx"
)

// logsEngine is a Docker engine on a unix socket that answers every logs
// request with text, framed as Docker frames stdout, and counts the ones
// that asked for no tail: Docker's plain since, which decodes a
// container's whole log.
func logsEngine(t *testing.T, text string, plain *atomic.Int32) *dockerx.Client {
	t.Helper()
	// os.MkdirTemp keeps the socket path under the ~104-byte sun_path limit.
	dir, err := os.MkdirTemp("", "fogmcp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("tail") == "" {
			plain.Add(1)
		}
		hdr := make([]byte, 8)
		hdr[0] = 1
		binary.BigEndian.PutUint32(hdr[4:], uint32(len(text)))
		w.Write(hdr)
		io.WriteString(w, text)
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	t.Setenv("DOCKER_SOCK", sock)
	return dockerx.New()
}

// stampedLines is n lines a second apart, the first a second after from.
func stampedLines(from time.Time, n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "%s {\"n\":%d}\n", from.Add(time.Duration(i)*time.Second).Format(time.RFC3339Nano), i)
	}
	return b.String()
}

// A collector that fell more than a tail behind is answered from the tail,
// at the cost of one tail read, and told it missed lines — never by
// Docker's plain since, which decodes the whole log and outlasted Glass's
// timeout, so the cursor never moved and the slow call came every minute.
func TestLogsSinceBehindTheTailAnswersFromItAndSaysSo(t *testing.T) {
	since := time.Date(2026, 11, 28, 3, 0, 0, 0, time.UTC)
	var plain atomic.Int32
	// A full tail whose oldest line is a minute after the cursor.
	s := &server{Deps{Docker: logsEngine(t, stampedLines(since.Add(time.Minute), logLinesTail), &plain)}}
	text, skipped, err := s.logsSince(context.Background(), "abc", since)
	if err != nil {
		t.Fatal(err)
	}
	if plain.Load() != 0 {
		t.Errorf("%d plain since reads: a call must cost one tail read", plain.Load())
	}
	if !skipped {
		t.Error("skipped = false for a tail that starts after the cursor")
	}
	lines, last, _ := jsonLines(strings.NewReader(string(text)), since, defaultLogLines, logLinesBytes)
	if len(lines) != logLinesTail || lines[0].Fields["n"] != float64(1) {
		t.Fatalf("%d lines: want the whole tail, oldest first", len(lines))
	}
	if want := since.Add(time.Minute + logLinesTail*time.Second); !last.Equal(want) {
		t.Errorf("last = %v, want %v: the next call carries on from the newest line", last, want)
	}
}

// A tail that reaches back to the cursor is the whole answer, as before.
func TestLogsSinceWithinTheTailSkipsNothing(t *testing.T) {
	since := time.Date(2026, 11, 28, 3, 0, 0, 0, time.UTC)
	var plain atomic.Int32
	s := &server{Deps{Docker: logsEngine(t, stampedLines(since, 30), &plain)}}
	text, skipped, err := s.logsSince(context.Background(), "abc", since)
	if err != nil {
		t.Fatal(err)
	}
	if skipped || plain.Load() != 0 {
		t.Errorf("skipped = %v, plain reads = %d", skipped, plain.Load())
	}
	if n := strings.Count(string(text), "\n"); n != 30 {
		t.Errorf("%d lines, want 30", n)
	}
}
