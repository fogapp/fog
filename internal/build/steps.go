package build

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Step is one step of a build as BuildKit's plain progress output, which a
// deploy log holds, tells it.
type Step struct {
	// Name is BuildKit's: the stage and the instruction, "[stage-3 3/3] RUN
	// groupadd …".
	Name   string
	Cached bool
	// Took is how long the step ran, 0 for a cached one or one the log
	// never saw finish.
	Took time.Duration
}

// Instruction is the step's Dockerfile instruction, without its stage.
func (s Step) Instruction() string {
	if i := strings.Index(s.Name, "] "); i >= 0 {
		return s.Name[i+2:]
	}
	return s.Name
}

var (
	stepNameRE   = regexp.MustCompile(`^#(\d+) (\[[^\]]+\] (?:RUN|COPY|ADD) .*)$`)
	stepDoneRE   = regexp.MustCompile(`^#(\d+) DONE (\d+(?:\.\d+)?)s$`)
	stepCachedRE = regexp.MustCompile(`^#(\d+) CACHED$`)
)

// Steps reads a build log's RUN, COPY and ADD steps, in the order the log
// first names them. BuildKit's own work (loading the Dockerfile, the
// context, exporting) and pulling base images are not steps here.
func Steps(log string) []Step {
	byID := map[string]int{}
	var out []Step
	done := map[string]time.Duration{}
	cached := map[string]bool{}
	for _, line := range strings.Split(log, "\n") {
		line = strings.TrimRight(line, "\r")
		if m := stepNameRE.FindStringSubmatch(line); m != nil {
			if _, seen := byID[m[1]]; !seen {
				byID[m[1]] = len(out)
				out = append(out, Step{Name: strings.Join(strings.Fields(m[2]), " ")})
			}
		} else if m := stepDoneRE.FindStringSubmatch(line); m != nil {
			secs, _ := strconv.ParseFloat(m[2], 64)
			done[m[1]] = time.Duration(secs * float64(time.Second))
		} else if m := stepCachedRE.FindStringSubmatch(line); m != nil {
			cached[m[1]] = true
		}
	}
	for id, i := range byID {
		out[i].Cached = cached[id]
		if !out[i].Cached {
			out[i].Took = done[id]
		}
	}
	return out
}

// Ran reports whether any step ran rather than coming from the cache: a
// build of a commit fog had built before, with nothing changed, runs none.
func Ran(steps []Step) bool {
	for _, s := range steps {
		if !s.Cached {
			return true
		}
	}
	return false
}
