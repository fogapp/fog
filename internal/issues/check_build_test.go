package issues

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/store"
)

// buildLog is a deploy log whose build ran the chown step for secs
// seconds, or took it from the cache (secs < 0). npm ci takes 40s in
// every build but the newest, where a lockfile changed only once.
func buildLog(chownSecs int, npmCached bool) string {
	var b strings.Builder
	b.WriteString("$ docker buildx build --builder fog-build-web --load -t fog/web:abc .\n")
	b.WriteString("#9 [console_build 4/6] RUN cd frontend && npm ci\n")
	if npmCached {
		b.WriteString("#9 CACHED\n")
	} else {
		b.WriteString("#9 DONE 40.0s\n")
	}
	b.WriteString("#22 [build 5/8] COPY . .\n#22 DONE 0.9s\n")
	b.WriteString("#28 [stage-3 3/3] RUN groupadd rails && chown -R rails:rails /rails/tmp\n")
	if chownSecs < 0 {
		b.WriteString("#28 CACHED\n")
	} else {
		fmt.Fprintf(&b, "#28 DONE %d.4s\n", chownSecs)
	}
	return b.String()
}

// A step that ran slowly in each of the last three builds is named, with
// what fixes it; one slow only some of the time is not, and a deploy that
// rebuilt nothing doesn't end the run.
func TestBuildStepSlow(t *testing.T) {
	sc, st, _ := testScanner(t, nil)
	app, err := st.CreateApp("web")
	if err != nil {
		t.Fatal(err)
	}
	rev, err := st.CreateRevision(app.ID, `{"source":{"type":"git","repo":"https://example.com/web.git"}}`, "", "t")
	if err != nil {
		t.Fatal(err)
	}
	deploy := func(log, status string) {
		t.Helper()
		id, err := st.CreateDeploy(app.ID, rev.ID, "t")
		if err != nil {
			t.Fatal(err)
		}
		if err := st.FinishDeploy(id, status, log); err != nil {
			t.Fatal(err)
		}
	}
	sn := &snapshot{apps: []appInfo{appWith(app.ID, "web", &apps.AppSpec{Source: apps.Source{Type: "git"}})}}
	run := func() report {
		t.Helper()
		return sc.checkBuildStepSlow(context.Background(), sn)
	}

	deploy(buildLog(55, false), "succeeded")
	deploy(buildLog(120, false), "succeeded")
	if rep := run(); len(rep.findings) != 0 || len(rep.evaluated) != 2 {
		t.Fatalf("two builds are not yet a habit: %+v", rep)
	}

	// A changed setting: the same commit again, every step from the cache.
	deploy("#9 [console_build 4/6] RUN cd frontend && npm ci\n#9 CACHED\n#22 [build 5/8] COPY . .\n#22 CACHED\n", "succeeded")
	deploy("the build failed", "failed")
	deploy(buildLog(48, true), "succeeded")
	rep := run()
	if len(rep.findings) != 1 {
		t.Fatalf("findings = %+v", rep.findings)
	}
	f := rep.findings[0]
	if f.Kind != "build-step-slow" || f.Severity != "info" || f.AppName != "web" || f.Title != "A slow build step runs on every deploy" {
		t.Errorf("finding = %+v", f)
	}
	if !strings.Contains(f.Detail, "```dockerfile\nRUN groupadd rails \\\n    && chown -R rails:rails /rails/tmp\n```") || strings.Contains(f.Detail, "npm") {
		t.Errorf("detail names the wrong steps: %s", f.Detail)
	}
	if !strings.Contains(f.Fix, "COPY --chown") {
		t.Errorf("fix = %s", f.Fix)
	}
	if len(sc.buildSteps) != 4 {
		t.Errorf("kept the steps of %d deploys, want the 4 succeeded ones", len(sc.buildSteps))
	}

	// The same finding however long the step took this time: the numbers
	// must not reopen an acknowledged issue.
	deploy(buildLog(200, true), "succeeded")
	if again := run(); len(again.findings) != 1 || again.findings[0].Detail != f.Detail {
		t.Errorf("the finding changed with the step's time: %+v", again.findings)
	}

	// Fixed: the newest build took it from the cache.
	deploy(buildLog(-1, false), "succeeded")
	if rep := run(); len(rep.findings) != 0 {
		t.Errorf("still filed after the fix: %+v", rep.findings)
	}
}

// onServer sets when a deploy ran, in minutes before now.
func onServer(t *testing.T, st *store.Store, id int64, from, to int) {
	t.Helper()
	at := func(m int) string { return time.Now().UTC().Add(-time.Duration(m) * time.Minute).Format(time.RFC3339) }
	if _, err := st.DB().Exec(`UPDATE deploys SET started_at = ?, finished_at = ? WHERE id = ?`, at(from), at(to), id); err != nil {
		t.Fatal(err)
	}
}

// buildFixture has git apps to deploy, each deploy with its log and times.
func buildFixture(t *testing.T, names ...string) (run func() report, deploy func(app, log string, from, to int)) {
	sc, st, _ := testScanner(t, nil)
	sn := &snapshot{}
	revs, ids := map[string]int64{}, map[string]int64{}
	for _, name := range names {
		app, err := st.CreateApp(name)
		if err != nil {
			t.Fatal(err)
		}
		rev, err := st.CreateRevision(app.ID, `{"source":{"type":"git","repo":"https://example.com/x.git"}}`, "", "t")
		if err != nil {
			t.Fatal(err)
		}
		revs[name], ids[name] = rev.ID, app.ID
		sn.apps = append(sn.apps, appWith(app.ID, name, &apps.AppSpec{Source: apps.Source{Type: "git"}}))
	}
	return func() report { return sc.checkBuildStepSlow(context.Background(), sn) },
		func(app, log string, from, to int) {
			t.Helper()
			id, err := st.CreateDeploy(ids[app], revs[app], "t")
			if err != nil {
				t.Fatal(err)
			}
			if err := st.FinishDeploy(id, "succeeded", log); err != nil {
				t.Fatal(err)
			}
			onServer(t, st, id, from, to)
		}
}

// A step made slow by another app's build is not timed; three builds with
// the server to themselves are what names it. One found in the cache since
// clears it whether or not that build ran alone.
func TestBuildStepSlowTimesOnlyBuildsThatRanAlone(t *testing.T) {
	run, deploy := buildFixture(t, "web", "other")
	for i := range 4 {
		deploy("web", buildLog(90, true), 1000-100*i, 990-100*i)
		deploy("other", "$ docker buildx build\n", 995-100*i, 985-100*i)
	}
	if rep := run(); len(rep.findings) != 0 {
		t.Fatalf("filed from builds that overlapped another's: %+v", rep.findings)
	}
	for i := range 3 {
		deploy("web", buildLog(50, true), 500-100*i, 490-100*i)
	}
	if rep := run(); len(rep.findings) != 1 || rep.findings[0].Kind != "build-step-slow" {
		t.Fatalf("findings = %+v", rep.findings)
	}
	deploy("web", buildLog(-1, false), 20, 10)
	deploy("other", "$ docker buildx build\n", 15, 5)
	if rep := run(); len(rep.findings) != 0 {
		t.Fatalf("still filed after a build found it in the cache: %+v", rep.findings)
	}
}

// When a step no code comes before runs in every build, fog lost the cache:
// one issue says so for every app, and no app is told to fix its Dockerfile.
// Builds a week and more apart say nothing, for the cache of an app that
// seldom builds is the first to go.
func TestBuildCacheLost(t *testing.T) {
	const log = "$ docker buildx build\n#5 [base 1/3] FROM docker.io/library/ruby:3.4\n#5 CACHED\n" +
		"#6 [base 2/3] RUN apt-get update\n#6 CACHED\n#7 [base 2/3] RUN apt-get update\n#7 DONE 40.0s\n" +
		"#8 [base 3/3] COPY . .\n#8 DONE 0.1s\n"
	const day = 24 * 60
	run, deploy := buildFixture(t, "web", "api", "seldom")
	for i := range 3 {
		deploy("web", log, 900-100*i, 890-100*i)
		deploy("api", log, 850-100*i, 840-100*i)
		deploy("seldom", log, (30-10*i)*day, (30-10*i)*day-5)
	}
	rep := run()
	var lost, slow []string
	for _, f := range rep.findings {
		if f.Kind == "build-cache-lost" {
			lost = append(lost, f.Detail)
		} else {
			slow = append(slow, f.AppName)
		}
	}
	if len(lost) != 1 || !strings.Contains(lost[0], "builds of api, web began") {
		t.Errorf("lost = %q", lost)
	}
	if len(slow) != 1 || slow[0] != "seldom" {
		t.Errorf("told %v to fix a Dockerfile", slow)
	}
	deploy("web", strings.ReplaceAll(log, "#7 DONE 40.0s", "#7 CACHED"), 9, 8)
	deploy("api", strings.ReplaceAll(log, "#7 DONE 40.0s", "#7 CACHED"), 7, 6)
	for _, f := range run().findings {
		if f.Kind == "build-cache-lost" {
			t.Errorf("still filed once the builds found their cache: %+v", f)
		}
	}
}

func TestBuildCachesFailing(t *testing.T) {
	sc := &Scanner{}
	if rep := sc.checkBuildCachesFailing(context.Background(), nil); len(rep.evaluated) != 0 {
		t.Error("evaluated without anyone to ask")
	}
	for _, c := range []struct {
		since time.Time
		want  int
	}{{time.Time{}, 0}, {time.Now().Add(-time.Hour), 0}, {time.Now().Add(-48 * time.Hour), 1}} {
		sc.BuildCachesFailing = func() time.Time { return c.since }
		if rep := sc.checkBuildCachesFailing(context.Background(), nil); len(rep.findings) != c.want || len(rep.evaluated) != 1 {
			t.Errorf("since %v: %+v", c.since, rep)
		}
	}
}
