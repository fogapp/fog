package issues

// A build step that runs on every deploy, slowly. Layer caching only helps
// a step whose inputs didn't change, and a Dockerfile that copies the code
// in before a step makes that step run again with every commit: a chown -R
// of bootsnap's cache took a minute and more of every deploy of six apps
// before anyone looked at the logs. This reads the app's recent build logs
// and names the step, with what usually fixes it.

import (
	"context"
	"fmt"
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
	slowStepLook = 10
)

func (sc *Scanner) checkBuildStepSlow(_ context.Context, sn *snapshot) report {
	var rep report
	seen := map[int64][]build.Step{}
	for _, a := range sn.apps {
		if a.spec == nil || a.spec.Source.Type != "git" || a.deploying {
			continue
		}
		builds, err := sc.recentBuilds(a.app.ID, seen)
		if err != nil {
			continue
		}
		rep.evaluated = append(rep.evaluated, a.app.ID)
		slow := slowEveryBuild(builds)
		if len(slow) == 0 {
			continue
		}
		title := "A slow build step runs on every deploy"
		if len(slow) > 1 {
			title = fmt.Sprintf("%d slow build steps run on every deploy", len(slow))
		}
		var code []string
		for _, s := range slow {
			code = append(code, dockerfileLines(clip(s.Instruction(), 600)))
		}
		subject, each := "this step", "took"
		if len(slow) > 1 {
			subject, each = "these steps", "each took"
		}
		it := "it"
		if len(slow) > 1 {
			it = "them"
		}
		// Markdown: the Inbox and ntfy both render it, and a step is a
		// line of Dockerfile, which reads as one only in a code block.
		rep.findings = append(rep.findings, store.IssueFinding{
			Kind: "build-step-slow", AppID: a.app.ID, AppName: a.app.Name, Severity: "info",
			Title: title,
			Detail: fmt.Sprintf("In each of %s's last %d builds, %s ran again rather than coming from the cache, and %s %d seconds or more:\n\n%s\n\nEvery deploy waits for %s.",
				a.app.Name, slowStepBuilds, subject, each, int(slowStepMin.Seconds()), fence("dockerfile", strings.Join(code, "\n\n")), it),
			Fix:    slowStepFix(slow),
			FixURL: "/apps/" + a.app.Name + "/history",
		})
	}
	sc.buildSteps = seen
	return rep
}

// recentBuilds reads the steps of the app's last slowStepBuilds builds that
// ran anything, newest first. A deploy's log never changes once it has
// finished, so each is parsed once and kept (in seen) for the next sweep.
func (sc *Scanner) recentBuilds(appID int64, seen map[int64][]build.Step) ([][]build.Step, error) {
	ids, err := sc.Store.SucceededDeployIDs(appID, slowStepLook)
	if err != nil {
		return nil, err
	}
	var out [][]build.Step
	for _, id := range ids {
		steps, ok := sc.buildSteps[id]
		if !ok {
			log, err := sc.Store.DeployLog(id)
			if err != nil {
				return nil, err
			}
			steps = build.Steps(log)
		}
		seen[id] = steps
		if !build.Ran(steps) {
			continue
		}
		if out = append(out, steps); len(out) == slowStepBuilds {
			break
		}
	}
	return out, nil
}

// slowEveryBuild is the steps that ran, and took slowStepMin or more, in
// every one of slowStepBuilds builds — in the newest build's order.
func slowEveryBuild(builds [][]build.Step) []build.Step {
	if len(builds) < slowStepBuilds {
		return nil
	}
	var out []build.Step
	for _, s := range builds[0] {
		if s.Cached || s.Took < slowStepMin {
			continue
		}
		every := true
		for _, older := range builds[1:] {
			if !slowIn(older, s.Name) {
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

func slowIn(steps []build.Step, name string) bool {
	for _, s := range steps {
		if s.Name == name {
			return !s.Cached && s.Took >= slowStepMin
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
