// What an app requires (apps.AppSpec.Requires): fog refuses to install an
// app without it and to delete it from under one, but it can still be
// stopped, fail, or be lost with a restore.
package issues

import (
	"context"
	"fmt"

	"gitea.lan/matthew/fog/internal/store"
)

// checkRequirementDown files one issue per running app and app it
// requires that isn't installed, is stopped, or isn't running.
func checkRequirementDown(_ context.Context, sn *snapshot) report {
	byName := map[string]*appInfo{}
	for i := range sn.apps {
		byName[sn.apps[i].app.Name] = &sn.apps[i]
	}
	var rep report
	for _, a := range sn.apps {
		if a.spec == nil || len(a.spec.Requires) == 0 {
			continue
		}
		rep.evaluated = append(rep.evaluated, a.app.ID)
		if a.app.DesiredState != "running" {
			continue
		}
		for _, r := range a.spec.Requires {
			finding := store.IssueFinding{
				Kind: "requirement-down", AppID: a.app.ID, AppName: a.app.Name, Subject: r, Severity: "critical",
			}
			switch p := byName[r]; {
			case p == nil:
				finding.Title = fmt.Sprintf("%s needs %s, which isn't installed", a.app.Name, r)
				finding.Detail = fmt.Sprintf("%s can't work without %s, and no app of that name is installed.", a.app.Name, r)
				finding.Fix = fmt.Sprintf("Install %s from the store, under the name %s.", r, r)
				finding.FixURL = "/apps/" + a.app.Name
			case p.app.DesiredState != "running":
				finding.Title = fmt.Sprintf("%s needs %s, which is stopped", a.app.Name, r)
				finding.Detail = fmt.Sprintf("%s can't work without %s, and %s was stopped.", a.app.Name, r, r)
				finding.Fix = fmt.Sprintf("Start %s.", r)
				finding.FixURL = "/apps/" + r
			case sn.dockerOK && !p.deploying && (p.main == nil || p.main.State != "running"):
				finding.Title = fmt.Sprintf("%s needs %s, which isn't running", a.app.Name, r)
				finding.Detail = fmt.Sprintf("%s can't work without %s. %s is meant to be running, and its container isn't.", a.app.Name, r, r)
				finding.Fix = fmt.Sprintf("Open %s and read why it stopped, then deploy it again.", r)
				finding.FixURL = "/apps/" + r
			default:
				continue
			}
			rep.findings = append(rep.findings, finding)
		}
	}
	return rep
}
