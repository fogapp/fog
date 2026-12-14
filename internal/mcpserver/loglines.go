package mcpserver

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"strconv"
	"time"
)

// jsonLine is one structured line an app wrote — Thruster's request log,
// a Go service's slog — with Docker's stamp of when it was written.
type jsonLine struct {
	Time   string         `json:"time"`
	Fields map[string]any `json:"fields"`
}

// logLineMaxBytes is the longest line jsonLines reads.
const logLineMaxBytes = 1024 * 1024

// jsonLines reads Docker's stamped log text ("<RFC3339Nano> <payload>" per
// line), keeping the lines whose payload is a JSON object and written after
// `after`: an app's plain-text lines (a Rails log) are its own agent's to
// ship, and the line `after` names was had already. `last` is the stamp of
// the newest line read — JSON or not — so the next read starts past
// everything this one saw. It stops at maxLines kept or maxBytes read and
// says so: the caller carries on from `last`.
func jsonLines(r io.Reader, after time.Time, maxLines, maxBytes int) (lines []jsonLine, last time.Time, truncated bool) {
	lines = []jsonLine{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), logLineMaxBytes)
	read := 0
	for sc.Scan() {
		raw := sc.Bytes()
		read += len(raw) + 1
		stamp, payload, ok := bytes.Cut(raw, []byte(" "))
		if !ok {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, string(stamp))
		if err != nil || !at.After(after) {
			continue
		}
		last = at
		payload = bytes.TrimSpace(payload)
		if len(payload) > 0 && payload[0] == '{' {
			var fields map[string]any
			if json.Unmarshal(payload, &fields) == nil {
				lines = append(lines, jsonLine{Time: at.UTC().Format(time.RFC3339Nano), Fields: fields})
			}
		}
		if len(lines) >= maxLines || read >= maxBytes {
			return lines, last, true
		}
	}
	return lines, last, false
}

// reachesBack reports whether text, what Docker answered for the newest
// tail lines from since on, holds everything written since: Docker drops
// the tail's lines from before since, so fewer lines than were asked for
// means the tail began before it; and its since is inclusive, so a first
// line stamped since itself (a cursor is the stamp of a line) means the
// tail began there. Otherwise lines between since and the tail may be
// missing. A tail of 0 judges by the first line alone.
func reachesBack(text []byte, since time.Time, tail int) bool {
	if bytes.Count(text, []byte("\n")) < tail {
		return true
	}
	stamp, _, _ := bytes.Cut(text, []byte(" "))
	at, err := time.Parse(time.RFC3339Nano, string(stamp))
	return err == nil && !at.After(since)
}

// dockerSince is a time as Docker's `since` takes it: Unix seconds with
// nanoseconds.
func dockerSince(t time.Time) string {
	return strconv.FormatInt(t.Unix(), 10) + "." + strconv.FormatInt(int64(t.Nanosecond())+1e9, 10)[1:]
}
