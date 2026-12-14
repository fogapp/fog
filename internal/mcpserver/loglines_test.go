package mcpserver

import (
	"strings"
	"testing"
	"time"
)

// Stream's container mixes Thruster's JSON request lines with Rails' plain
// text: only the JSON comes back, after the cursor, and `last` moves past
// everything read so the plain lines aren't read again either.
func TestJSONLinesKeepsStructuredLinesAfterTheCursor(t *testing.T) {
	text := strings.Join([]string{
		`2026-11-28T03:36:15.000000000Z {"msg":"Request","path":"/media/s/t/hls/seg-560.m4s","dur":120}`,
		`2026-11-28T03:36:16.000000000Z {"msg":"Request","path":"/media/s/t/hls/seg-561.m4s","dur":29100,"resp_content_length":15200000}`,
		`2026-11-28T03:36:16.100000000Z [abc] Started GET "/media/s/t/hls/seg-562.m4s" for 192.168.1.45`,
		`2026-11-28T03:36:17.000000000Z {"msg":"Request","path":"/media/s/t/hls/seg-562.m4s","dur":26900}`,
		`2026-11-28T03:36:18.000000000Z not json {"msg":1}`,
		`2026-11-28T03:36:19.000000000Z {broken`,
		`no stamp at all`,
		``,
	}, "\n")
	after := time.Date(2026, 11, 28, 3, 36, 15, 0, time.UTC)
	lines, last, truncated := jsonLines(strings.NewReader(text), after, 100, 1<<20)
	if truncated {
		t.Error("truncated")
	}
	if len(lines) != 2 {
		t.Fatalf("lines = %+v", lines)
	}
	if lines[0].Time != "2026-11-28T03:36:16Z" || lines[0].Fields["dur"] != float64(29100) {
		t.Errorf("first = %+v", lines[0])
	}
	if lines[1].Fields["path"] != "/media/s/t/hls/seg-562.m4s" {
		t.Errorf("second = %+v", lines[1])
	}
	if want := time.Date(2026, 11, 28, 3, 36, 19, 0, time.UTC); !last.Equal(want) {
		t.Errorf("last = %v, want %v (past the plain and broken lines too)", last, want)
	}
}

func TestJSONLinesStopsAtTheLimitAndSaysWhereItGot(t *testing.T) {
	text := "2026-11-28T03:00:01Z {\"n\":1}\n2026-11-28T03:00:02Z {\"n\":2}\n2026-11-28T03:00:03Z {\"n\":3}\n"
	lines, last, truncated := jsonLines(strings.NewReader(text), time.Time{}, 2, 1<<20)
	if !truncated || len(lines) != 2 {
		t.Fatalf("lines = %d, truncated = %v", len(lines), truncated)
	}
	if want := time.Date(2026, 11, 28, 3, 0, 2, 0, time.UTC); !last.Equal(want) {
		t.Errorf("last = %v, want %v: the next call starts after line 2", last, want)
	}
}

func TestJSONLinesWithNothingNewLeavesTheCursorAlone(t *testing.T) {
	lines, last, truncated := jsonLines(strings.NewReader(""), time.Now(), 10, 1<<20)
	if len(lines) != 0 || !last.IsZero() || truncated {
		t.Errorf("lines = %v, last = %v, truncated = %v", lines, last, truncated)
	}
}

// A tail read is the answer only when it is known to reach back to the
// cursor; a full tail that starts after it may have missed lines between.
func TestReachesBackOnlyWhenTheTailCoversTheCursor(t *testing.T) {
	since := time.Date(2026, 11, 28, 3, 0, 1, 0, time.UTC)
	three := "2026-11-28T03:00:01.000000000Z {\"n\":1}\n2026-11-28T03:00:02.000000000Z {\"n\":2}\n2026-11-28T03:00:03.000000000Z {\"n\":3}\n"
	later := "2026-11-28T03:00:02.000000000Z {\"n\":2}\n2026-11-28T03:00:03.000000000Z {\"n\":3}\n2026-11-28T03:00:04.000000000Z {\"n\":4}\n"
	cases := []struct {
		name string
		text string
		tail int
		want bool
	}{
		{"fewer lines than the tail", later, 4, true},
		{"nothing new", "", 4, true},
		{"a full tail starting at the cursor's own line", three, 3, true},
		{"a full tail starting after the cursor", later, 3, false},
		{"a full tail with no stamp to go by", "garbage\nmore\nstill\n", 3, false},
	}
	for _, c := range cases {
		if got := reachesBack([]byte(c.text), since, c.tail); got != c.want {
			t.Errorf("%s: reachesBack = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestDockerSinceKeepsNanoseconds(t *testing.T) {
	at := time.Date(2026, 11, 28, 3, 36, 16, 5, time.UTC)
	if got := dockerSince(at); got != "1795836976.000000005" {
		t.Errorf("dockerSince = %q", got)
	}
}
