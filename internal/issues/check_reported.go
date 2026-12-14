// What an app says is wrong with it (fog-issues/1, docs/issues-contract.md).
// Every other check derives its findings from what fog can see; this one
// asks. An app knows things fog can't: that a machine it depends on has
// gone, that a mailbox stopped answering. It says so at GET /fog/issues,
// and fog files each as an issue of the app's, in the app's own words.
package issues

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"gitea.lan/matthew/fog/internal/appcall"
	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/build"
	"gitea.lan/matthew/fog/internal/loop"
	"gitea.lan/matthew/fog/internal/store"
)

// KindAppReported is the kind of every issue an app reports.
const KindAppReported = "app-reported"

const (
	// ReportedEvery is how often the apps are asked: an issue an app raises
	// reaches fog, and one it drops resolves, within about this long.
	ReportedEvery = 2 * time.Minute
	// reportedTimeout bounds one app's answer.
	reportedTimeout = 5 * time.Second
	// The most taken of one answer, and of each part of an issue. Past
	// these an answer is trimmed, not refused.
	maxReported       = 50
	maxReportedTitle  = 200
	maxReportedText   = 2000
	maxReportedURLLen = 500
)

var reportedIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,79}$`)

// reportedIssue is one issue as an app writes it.
type reportedIssue struct {
	ID       string `json:"id"`
	Severity string `json:"severity"`
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	Fix      string `json:"fix"`
	URL      string `json:"url"`
}

// LoopReported asks the apps for their issues forever, more often than the
// full sweep runs: an app reports what is wrong now.
func (sc *Scanner) LoopReported(ctx context.Context, interval time.Duration) {
	loop.Run(ctx, time.Minute, nil, sc.unlessSettingUp(interval, sc.SweepReported))
}

// SweepReported asks every app that reports its own issues, once, and
// reconciles what they said.
func (sc *Scanner) SweepReported(ctx context.Context) {
	if sc.Apps == nil || !sc.reportedMu.TryLock() {
		return
	}
	defer sc.reportedMu.Unlock()
	rep := sc.reported(ctx)
	if len(rep.evaluated) == 0 {
		return
	}
	res, err := sc.Store.SyncIssues(KindAppReported, rep.evaluated, rep.findings)
	if err != nil {
		sc.Log.Warn("issues sync", "check", KindAppReported, "err", err)
		return
	}
	sc.report(res)
}

// reported is the check itself. An app is evaluated when it answered, or
// when it doesn't report issues at all: what it once reported is then
// resolved. One that reports and couldn't be asked, or answered something
// unreadable, is left out, and its issues stay as they were.
func (sc *Scanner) reported(ctx context.Context) report {
	var rep report
	if sc.Apps == nil {
		return rep
	}
	list, err := sc.Store.ListApps()
	if err != nil {
		sc.Log.Warn("app-reported issues: apps", "err", err)
		return rep
	}
	contracts, err := sc.Store.AllAppContracts()
	if err != nil {
		sc.Log.Warn("app-reported issues: contracts", "err", err)
		return rep
	}
	var asking []store.App
	for _, a := range list {
		if slices.Contains(contracts[a.ID], build.IssuesContract) {
			asking = append(asking, a)
		} else {
			rep.evaluated = append(rep.evaluated, a.ID)
		}
	}
	if len(asking) == 0 {
		return rep
	}
	specs, err := apps.LatestSpecs(sc.Store)
	if err != nil {
		sc.Log.Warn("app-reported issues: specs", "err", err)
	}
	domain, _ := sc.Store.GetSetting(store.SettingBaseDomain)

	var mu sync.Mutex
	sc.Apps.FanOut(ctx, asking, reportedTimeout, func(ctx context.Context, t *appcall.Target) {
		raw, err := t.Call(ctx, "GET", "/fog/issues", nil)
		if err != nil {
			sc.Log.Info("app-reported issues: an app didn't answer", "app", t.App.Name, "err", err)
			return
		}
		var answer struct {
			Issues *[]reportedIssue `json:"issues"`
		}
		if json.Unmarshal(raw, &answer) != nil || answer.Issues == nil {
			sc.Log.Info("app-reported issues: an answer that isn't a list of issues", "app", t.App.Name)
			return
		}
		findings := reportedFindings(t.App, appHost(t.App.Name, specs[t.App.ID], domain), *answer.Issues)
		mu.Lock()
		rep.evaluated = append(rep.evaluated, t.App.ID)
		rep.findings = append(rep.findings, findings...)
		mu.Unlock()
	})
	return rep
}

// appHost is the app's first host, "" when it has none.
func appHost(name string, spec *apps.AppSpec, domain string) string {
	if spec == nil || len(spec.Routes) == 0 {
		return ""
	}
	return apps.RouteHost(name, spec.Routes[0], domain)
}

// reportedFindings reads an app's answer: what can't be an issue is
// skipped, and what is too long is cut.
func reportedFindings(app store.App, host string, said []reportedIssue) []store.IssueFinding {
	var out []store.IssueFinding
	seen := map[string]bool{}
	for _, r := range said {
		title := clipText(r.Title, maxReportedTitle)
		if len(out) == maxReported {
			break
		}
		if !reportedIDRe.MatchString(r.ID) || seen[r.ID] || title == "" {
			continue
		}
		seen[r.ID] = true
		severity := r.Severity
		if severity != "info" && severity != "critical" {
			severity = "warning"
		}
		out = append(out, store.IssueFinding{
			Kind: KindAppReported, AppID: app.ID, AppName: app.Name, Subject: r.ID,
			Severity: severity, Title: title, Detail: clipText(r.Detail, maxReportedText), Fix: clipText(r.Fix, maxReportedText),
			FixURL: reportedURL(app.Name, host, r.URL),
		})
	}
	return out
}

// reportedURL is where an app's issue links: the path it gave, on its first
// host, or the app's own page in fog when it gave none fog can use. Only a
// path is taken, so an issue can't send anyone anywhere but the app.
func reportedURL(name, host, path string) string {
	path = strings.TrimSpace(path)
	plain := strings.HasPrefix(path, "/") && !strings.HasPrefix(path, "//") && len(path) <= maxReportedURLLen &&
		!strings.ContainsFunc(path, func(r rune) bool { return r <= ' ' || r == '\\' || r == 0x7f })
	if !plain || host == "" {
		return "/apps/" + name
	}
	return "https://" + host + path
}

// clipText is s trimmed, and cut to n characters.
func clipText(s string, n int) string {
	s = strings.TrimSpace(strings.ToValidUTF8(s, ""))
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:n-1])) + "…"
}
