package issues

import (
	"context"
	"testing"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/dockerx"
)

func TestRequirementDown(t *testing.T) {
	spot := &apps.AppSpec{Requires: []string{"searxng"}}
	run := func(dockerOK bool, others ...appInfo) report {
		return checkRequirementDown(context.Background(),
			&snapshot{dockerOK: dockerOK, apps: append([]appInfo{appWith(1, "spot", spot)}, others...)})
	}
	title := func(rep report) string {
		if len(rep.findings) != 1 || rep.findings[0].Kind != "requirement-down" || rep.findings[0].Subject != "searxng" {
			t.Fatalf("findings %+v", rep.findings)
		}
		return rep.findings[0].Title
	}
	searxng := func(desired, state string) appInfo {
		a := appWith(2, "searxng", &apps.AppSpec{})
		a.app.DesiredState = desired
		if state != "" {
			a.main = &dockerx.ContainerSummary{State: state}
		}
		return a
	}

	if got := title(run(true)); got != "spot needs searxng, which isn't installed" {
		t.Errorf("missing: %q", got)
	}
	if got := title(run(true, searxng("stopped", ""))); got != "spot needs searxng, which is stopped" {
		t.Errorf("stopped: %q", got)
	}
	if got := title(run(true, searxng("running", "exited"))); got != "spot needs searxng, which isn't running" {
		t.Errorf("down: %q", got)
	}
	if rep := run(true, searxng("running", "running")); len(rep.findings) != 0 || len(rep.evaluated) != 1 {
		t.Errorf("healthy: %+v", rep)
	}
	// No container listing is no evidence that it is down.
	if rep := run(false, searxng("running", "")); len(rep.findings) != 0 {
		t.Errorf("without docker: %+v", rep.findings)
	}
	// A stopped app needs nothing.
	stopped := appWith(1, "spot", spot)
	stopped.app.DesiredState = "stopped"
	if rep := checkRequirementDown(context.Background(), &snapshot{dockerOK: true, apps: []appInfo{stopped}}); len(rep.findings) != 0 {
		t.Errorf("a stopped app: %+v", rep.findings)
	}
}
