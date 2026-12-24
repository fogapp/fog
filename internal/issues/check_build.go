package issues

// A build step that runs on every deploy, slowly. Layer caching only helps
// a step whose inputs didn't change, and a Dockerfile that copies the code
// in before a step makes that step run again with every commit: a chown -R
// of bootsnap's cache took a minute and more of every deploy of six apps
// before anyone looked at the logs. This reads the app's recent build logs
// and names the step, with what usually fixes it.
//
// Two things make a step look like that when the Dockerfile is fine. Another
// app building at the same time makes any step slow, so only builds that had
// the server to themselves are timed. And a step runs again when fog lost
// the cache it was in: seven apps were once told to reorder Dockerfiles that
// were in order, while every builder was emptying itself. A step that comes
// before anything is copied in tells the two apart, and what is then filed
// is one issue about fog's caches, not one about each app.

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"gitea.lan/matthew/fog/internal/build"
	"gitea.lan/matthew/fog/internal/store"
)

const (
	// slowStepMin is how long a step must take, in every one of the builds,
	// to be named.
	slowStepMin = 30 * time.Second
	// slowStepBuilds is how many builds in a row it must take that long in:
	// enough that a lockfile change or a new base image isn't mistaken for
	// a habit.
	slowStepBuilds = 3
	// slowStepLook is how many recent succeeded deploys are read to find
	// them. A deploy that rebuilt nothing (a changed setting) is passed
	// over rather than ending the run.
	slowStepLook = 20
	// cacheLostWithin is how recent all of slowStepBuilds builds must be for
	// a cache missing from each to be news. An app that builds less often
	// may have given its cache up to one that builds more: the janitor's
	// choice, and the right one.
	cacheLostWithin = 7 * 24 * time.Hour
)

// pastBuild is what a finished deploy's build did.
type pastBuild struct {
	steps    []build.Step
	alone    bool // no other app was building
	finished time.Time
}

func (sc *Scanner) checkBuildStepSlow(_ context.Context, sn *snapshot) report {
	rep := report{evaluated: []int64{0}}
	seen := map[int64]pastBuild{}
	var lost []string
	for _, a := range sn.apps {
		if a.spec == nil || a.spec.Source.Type != "git" {
			continue
		}
		builds, err := sc.recentBuilds(a.app.ID, seen)
		if err != nil {
			continue
		}
		cacheLost := lostCache(builds, time.Now())
		if cacheLost {
			lost = append(lost, a.app.Name)
		}
		if a.deploying {
			continue
		}
		rep.evaluated = append(rep.evaluated, a.app.ID)
		slow := slowEveryBuild(builds)
		if len(slow) == 0 || cacheLost {
			continue
		}
		title := "A slow build step runs on every deploy"
		subject, each, it := "this step", "took", "it"
		if len(slow) > 1 {
			title = fmt.Sprintf("%d slow build steps run on every deploy", len(slow))
			subject, each, it = "these steps", "each took", "them"
		}
		var code []string
		for _, s := range slow {
			code = append(code, dockerfileLines(clip(s.Instruction(), 600)))
		}
		// Markdown: the Inbox and ntfy both render it, and a step is a
		// line of Dockerfile, which reads as one only in a code block.
		rep.findings = append(rep.findings, store.IssueFinding{
			Kind: "build-step-slow", AppID: a.app.ID, AppName: a.app.Name, Severity: "info",
			Title: title,
			Detail: fmt.Sprintf("In each of %s's last %d builds with nothing else building, %s ran again rather than coming from the cache, and %s %d seconds or more:\n\n%s\n\nEvery deploy waits for %s.",
				a.app.Name, slowStepBuilds, subject, each, int(slowStepMin.Seconds()), fence("dockerfile", strings.Join(code, "\n\n")), it),
			Fix:    slowStepFix(slow),
			FixURL: "/apps/" + a.app.Name + "/history",
		})
	}
	if len(lost) > 0 {
		sort.Strings(lost)
		rep.findings = append(rep.findings, store.IssueFinding{
			Kind: "build-cache-lost", Subject: "builders", Severity: "info",
			Title: "Builds aren't finding their cache",
			Detail: fmt.Sprintf("Each of the last %d builds of %s began again from nothing: steps that come before any of the app's code ran every time. Nothing in the code can cause that. Fog no longer had what the build before had left, so these deploys take longer than they need to.",
				slowStepBuilds, strings.Join(lost, ", ")),
			Fix: "Fog shares out what the disk can spare between the apps' build caches, the most recently built first. Free some disk space, and the caches can be kept. If there is plenty, this is a fault in fog.",
		})
	}
	sc.buildSteps = seen
	return rep
}

// recentBuilds reads the app's recent builds that ran anything, newest
// first. A deploy never changes once it has finished, so each is read once
// and kept (in seen) for the next sweep.
func (sc *Scanner) recentBuilds(appID int64, seen map[int64]pastBuild) ([]pastBuild, error) {
	ids, err := sc.Store.SucceededDeployIDs(appID, slowStepLook)
	if err != nil {
		return nil, err
	}
	var out []pastBuild
	for _, id := range ids {
		b, ok := sc.buildSteps[id]
		if !ok {
			log, err := sc.Store.DeployLog(id)
			if err != nil {
				return nil, err
			}
			finished, alone, err := sc.Store.DeployRanAlone(id)
			if err != nil {
				return nil, err
			}
			b = pastBuild{steps: build.Steps(log), alone: alone}
			b.finished, _ = time.Parse(time.RFC3339, finished)
		}
		seen[id] = b
		if build.Ran(b.steps) {
			out = append(out, b)
		}
	}
	return out, nil
}

// slowEveryBuild is the steps that took slowStepMin or more in each of the
// last slowStepBuilds builds that ran alone, and that ran, however long they
// took, in every build since — in the newest build's order.
func slowEveryBuild(builds []pastBuild) []build.Step {
	n, alone := 0, 0
	for n < len(builds) && alone < slowStepBuilds {
		if builds[n].alone {
			alone++
		}
		n++
	}
	if alone < slowStepBuilds {
		return nil
	}
	var out []build.Step
	named := map[string]bool{}
	for _, s := range builds[0].steps {
		if named[s.Name] {
			continue
		}
		named[s.Name] = true
		every := true
		for _, b := range builds[:n] {
			took, ran := ranIn(b.steps, s.Name)
			if !ran || b.alone && took < slowStepMin {
				every = false
				break
			}
		}
		if every {
			out = append(out, s)
		}
	}
	return out
}

// ranIn is how long the step ran in a build, if it did. The log can name one
// step twice: once found in the cache, and once run.
func ranIn(steps []build.Step, name string) (took time.Duration, ran bool) {
	for _, s := range steps {
		if s.Name == name && !s.Cached {
			took, ran = max(took, s.Took), true
		}
	}
	return took, ran
}

// lostCache reports whether the last slowStepBuilds builds, all of them
// recent, each ran a step that only a lost cache makes run again.
func lostCache(builds []pastBuild, now time.Time) bool {
	if len(builds) < slowStepBuilds || now.Sub(builds[slowStepBuilds-1].finished) > cacheLostWithin {
		return false
	}
	for name := range build.BeforeCode(builds[0].steps) {
		every := true
		for _, b := range builds[:slowStepBuilds] {
			if _, ran := ranIn(b.steps, name); !ran {
				every = false
			}
		}
		if every {
			return true
		}
	}
	return false
}

// slowStepFix says what usually fixes each kind of step, once per kind.
func slowStepFix(slow []build.Step) string {
	var out []string
	add := func(s string) {
		for _, o := range out {
			if o == s {
				return
			}
		}
		out = append(out, s)
	}
	for _, s := range slow {
		in := s.Instruction()
		switch {
		case strings.Contains(in, "chown -R") || strings.Contains(in, "chmod -R"):
			add("A recursive `chown` or `chmod` after a `COPY` has every file copied again; `COPY --chown` (or `--chmod`) sets them as the files arrive, and a step that doesn't depend on the code can come before the `COPY` that brings it in.")
		case strings.Contains(in, "go build"):
			add("Go's build cache can stay on fog's builder between builds: `RUN --mount=type=cache,target=/root/.cache/go-build go build …`")
		case containsAny(in, "npm ci", "npm install", "yarn install", "pnpm install", "bundle install", "pip install", "go mod download", "apt-get install", "cargo build"):
			add("An install step should run again only when its lockfile changes. If that didn't, something else copied in before it did: copy in only what it reads (the lockfile) before it, and the rest of the code after.")
		default:
			add("If the step doesn't depend on the code, move it above the step that copies the code in; if it does, a cache mount (`RUN --mount=type=cache`) carries its work from one build to the next.")
		}
	}
	return strings.Join(out, " ")
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// dockerfileLines breaks a RUN's && chain onto continuation lines, the way
// it would be written by hand: one long line of commands is the hardest
// form to read it in.
func dockerfileLines(in string) string {
	return strings.ReplaceAll(in, " && ", " \\\n    && ")
}

// fence wraps code in a markdown code block whose fence is longer than any
// run of backticks inside it, so the code can't close it early.
func fence(lang, code string) string {
	longest, run := 0, 0
	for _, r := range code {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	f := strings.Repeat("`", max(3, longest+1))
	return f + lang + "\n" + code + "\n" + f
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
