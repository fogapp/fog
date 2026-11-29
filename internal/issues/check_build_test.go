package issues

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"gitea.lan/matthew/fog/internal/apps"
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
	if rep := run(); len(rep.findings) != 0 || len(rep.evaluated) != 1 {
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
