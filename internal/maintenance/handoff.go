package maintenance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/flare"
	"gitea.lan/matthew/fog/internal/loop"
	"gitea.lan/matthew/fog/internal/store"
)

// DevopApp is the app fog hands problems to (docs/maintenance.md › Handing
// over to Devop): it fixes at the source repository, by pull request, what
// the mechanic would otherwise patch on this box.
const DevopApp = "devop"

// devopIssues is Devop's surface for what fog asks it to address
// (devop:docs/submissions.md): PUT submits or says again, GET reads what
// Devop has done, DELETE withdraws. Every call names the problem by fog's
// own key and answers the same shape.
const devopIssues = "/fog/issues/"

// Handoff statuses (store.Handoff.Status).
const (
	HandoffStanding  = "standing"
	HandoffWithdrawn = "withdrawn"
)

// handoffWatch is how long an error has to stay away, on the deploy that
// followed Devop's merge, before fog calls it fixed: the mechanic's own
// window for its own fixes.
const handoffWatch = 15 * time.Minute

// ErrNoDevop is a hand-over asked for with no Devop to hand to.
var ErrNoDevop = errors.New("Devop isn't installed and running on this server")

// AppCall is one contract call to a local app (appcall.Caller.Call).
type AppCall func(ctx context.Context, app *store.App, method, path string, body any) ([]byte, error)

// Devop hands error groups to Devop and keeps up with what becomes of
// them. Fog's part is what only fog can do: say what it saw, watch whether
// the error comes back, and tell Devop when it is gone.
type Devop struct {
	Store *store.Store
	Call  AppCall
	// Link is where a person opens an error group in fog, "" when fog has
	// no address to give.
	Link func(g *store.ErrorGroup) string
	Log  *slog.Logger

	// now stands in for the clock in tests.
	now func() time.Time
}

// DevopAnswer is what Devop says about a submission
// (devop:docs/submissions.md): whether it stands, the issue it became, and
// Devop's own opinion and pull request once it has them.
type DevopAnswer struct {
	Key   string      `json:"key"`
	State string      `json:"state" ts:"\"standing\" | \"withdrawn\" | \"unwatched\""`
	Issue *DevopIssue `json:"issue,omitempty"`
}

type DevopIssue struct {
	ID            string              `json:"id"`
	URL           string              `json:"url"`
	State         string              `json:"state" ts:"\"open\" | \"resolved\""`
	Severity      string              `json:"severity"`
	Muted         bool                `json:"muted"`
	Investigation *DevopInvestigation `json:"investigation,omitempty"`
	Fix           *DevopFix           `json:"fix,omitempty"`
}

// DevopInvestigation is Devop's latest investigation: Report is its
// opinion, nil while it runs or when it ended without one.
type DevopInvestigation struct {
	Status string       `json:"status"`
	Tier   string       `json:"tier,omitempty"`
	Error  string       `json:"error,omitempty"`
	Report *DevopReport `json:"report,omitempty"`
}

type DevopReport struct {
	Summary        string          `json:"summary"`
	Cause          string          `json:"cause"`
	Classification string          `json:"classification"`
	Confidence     string          `json:"confidence"`
	Against        []string        `json:"against,omitempty"`
	Fix            *DevopReportFix `json:"fix,omitempty"`
}

type DevopReportFix struct {
	Description string   `json:"description"`
	Files       []string `json:"files,omitempty"`
	Effort      string   `json:"effort,omitempty"`
	Owner       string   `json:"owner,omitempty" ts:"\"devop\" | \"person\""`
}

// DevopFix is Devop's latest pull request for the issue.
type DevopFix struct {
	Kind       string `json:"kind"`
	State      string `json:"state" ts:"\"drafting\" | \"proposed\" | \"verified\" | \"merged\" | \"failed\" | \"abandoned\""`
	Outcome    string `json:"outcome,omitempty"`
	Title      string `json:"title,omitempty"`
	PullNumber int    `json:"pull_number,omitempty"`
	PullURL    string `json:"pull_url,omitempty"`
	MergedAt   string `json:"merged_at,omitempty"`
}

// HandoffView is a handoff with Devop's last answer decoded.
type HandoffView struct {
	store.Handoff
	Devop *DevopAnswer `json:"devop,omitempty"`
}

// View decodes a handoff's stored answer.
func View(h store.Handoff) HandoffView {
	v := HandoffView{Handoff: h}
	if h.Answer != "" {
		var a DevopAnswer
		if json.Unmarshal([]byte(h.Answer), &a) == nil {
			v.Devop = &a
		}
	}
	return v
}

func (d *Devop) clock() time.Time {
	if d.now != nil {
		return d.now()
	}
	return time.Now()
}

// app is Devop as installed here, or ErrNoDevop.
func (d *Devop) app() (*store.App, error) {
	a, err := d.Store.AppByName(DevopApp)
	if err != nil || a.DesiredState != "running" || a.CurrentRev == 0 {
		return nil, ErrNoDevop
	}
	return a, nil
}

// Available reports whether there is a Devop to hand to.
func (d *Devop) Available() bool {
	if d == nil || d.Call == nil {
		return false
	}
	_, err := d.app()
	return err == nil
}

// Takes reports whether an error of app is Devop's to work: Devop is here,
// and the app is built from a repository — Devop fixes at the source, and
// an image has none to fix. Whether the household can push to that
// repository is Devop's to find out; its report says so when it can't.
func (d *Devop) Takes(app *store.App) bool {
	if app == nil || !d.Available() {
		return false
	}
	spec, err := apps.LatestSpec(d.Store, app.ID)
	return err == nil && spec.Source.Type == "git"
}

func handoffSource(groupID int64) string { return fmt.Sprintf("error:%d", groupID) }

// handoffGroup is the error group a handoff's source names.
func (d *Devop) handoffGroup(source string) (*store.ErrorGroup, error) {
	var id int64
	if _, err := fmt.Sscanf(source, "error:%d", &id); err != nil {
		return nil, fmt.Errorf("%q isn't something fog can hand over", source)
	}
	g, err := d.Store.ErrorGroupByID(id)
	if err != nil {
		return nil, fmt.Errorf("no error group %d", id)
	}
	if g.AppID == 0 {
		return nil, errors.New("this error came from another household's server; it isn't this one's to fix")
	}
	return g, nil
}

// Submit hands an error group to Devop, or says it again: the same group
// is the same problem there. The answer is kept on the handoff.
func (d *Devop) Submit(ctx context.Context, source, actor string) (*store.Handoff, error) {
	devop, err := d.app()
	if err != nil {
		return nil, err
	}
	g, err := d.handoffGroup(source)
	if err != nil {
		return nil, err
	}
	raw, err := d.Call(ctx, devop, http.MethodPut, devopIssues+source, d.submission(g))
	if err != nil {
		return nil, fmt.Errorf("handing over to Devop: %w", err)
	}
	base := ""
	if app, err := d.Store.AppByID(g.AppID); err == nil {
		base = app.DeployedCommit
	}
	prior, _ := d.Store.HandoffFor(source)
	h, err := d.Store.StandHandoff(source, g.AppName, source, base, actor)
	if err != nil {
		return nil, err
	}
	d.Store.SetHandoffAnswer(h.ID, string(raw))
	if prior == nil || prior.Status != HandoffStanding {
		d.Store.Audit(actor, "maintenance.handoff", g.AppName, store.AuditDetail(map[string]any{"source": source, "to": DevopApp}))
	}
	return d.Store.HandoffByID(h.ID)
}

// Withdraw tells Devop a handed-over problem is no longer so (or no longer
// its to work) and marks the handoff over. A Devop that never heard of it
// is as good as told.
func (d *Devop) Withdraw(ctx context.Context, h *store.Handoff, actor, why string) error {
	if h.Status != HandoffStanding {
		return nil
	}
	devop, err := d.app()
	if err != nil {
		return err
	}
	raw, err := d.Call(ctx, devop, http.MethodDelete, devopIssues+h.Key, nil)
	if err != nil && !isNotFound(err) {
		d.Store.SetHandoffError(h.ID, oneLine(err.Error(), 300))
		return fmt.Errorf("withdrawing from Devop: %w", err)
	}
	if err == nil {
		d.Store.SetHandoffAnswer(h.ID, string(raw))
	}
	if err := d.Store.WithdrawHandoff(h.ID); err != nil {
		return err
	}
	d.Store.Audit(actor, "maintenance.handoff.withdraw", h.App, store.AuditDetail(map[string]any{"source": h.Source, "why": why}))
	return nil
}

// NotFound is how an AppCall says the app answered 404, for a Devop that
// no longer knows a key (reinstalled, or restored from before it).
type NotFound interface{ NotFound() bool }

func isNotFound(err error) bool {
	var nf NotFound
	return errors.As(err, &nf) && nf.NotFound()
}

// submission is what fog tells Devop about an error group. Everything in
// it but the numbers was written by the app that failed, and Devop treats
// it so.
func (d *Devop) submission(g *store.ErrorGroup) map[string]any {
	facts := []map[string]string{
		{"label": "Occurrences", "value": fmt.Sprint(g.EventsCount)},
		{"label": "First seen", "value": g.FirstSeen},
		{"label": "Last seen", "value": g.LastSeen},
	}
	if g.LastRelease != "" {
		facts = append(facts, map[string]string{"label": "Release", "value": g.LastRelease})
	}
	if g.Status == "regressed" {
		facts = append(facts, map[string]string{"label": "Regressed", "value": "it was resolved, and came back"})
	}
	summary := g.Culprit
	if summary == "" {
		summary = g.ErrorClass
	}
	body := map[string]any{
		"title":    oneLine(g.AppName+" · "+g.Title, 250),
		"summary":  oneLine(fmt.Sprintf("%s — %d occurrences since %s", summary, g.EventsCount, g.FirstSeen), 500),
		"details":  d.details(g),
		"severity": handoffSeverity(g),
		"app":      g.AppName,
		"facts":    facts,
	}
	if d.Link != nil {
		if link := d.Link(g); link != "" {
			body["link"] = link
		}
	}
	return body
}

// handoffSeverity is a group's level in Devop's words. Devop investigates a
// warning or worse unasked and only files a notice.
func handoffSeverity(g *store.ErrorGroup) string {
	switch {
	case g.Level == "fatal" || g.Unhandled:
		return "critical"
	case g.Level == "info" || g.Level == "debug":
		return "notice"
	}
	return "warning"
}

// maxDetails is under Devop's own limit for a submission's details.
const maxDetails = 18_000

// details is the group's latest occurrence as text: the exception chain
// and its frames, the crash end last, with the source lines flare kept for
// the app's own frames.
func (d *Devop) details(g *store.ErrorGroup) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Error group %d of %s, from fog's error tracker.\nTitle: %s\nCulprit: %s\nLevel: %s\n", g.ID, g.AppName, g.Title, g.Culprit, g.Level)
	fmt.Fprintf(&b, "First seen %s on release %s; last seen %s on release %s; %d occurrences.\n", g.FirstSeen, g.FirstRelease, g.LastSeen, g.LastRelease, g.EventsCount)
	events, err := d.Store.ListErrorEvents(g.ID, 1)
	if err != nil || len(events) == 0 {
		return b.String()
	}
	ev, err := d.Store.ErrorEventByID(events[0].ID)
	if err != nil {
		return b.String()
	}
	fmt.Fprintf(&b, "\nLatest occurrence, %s", ev.ReceivedAt)
	if ev.Txn != "" {
		fmt.Fprintf(&b, ", in %s", ev.Txn)
	}
	b.WriteString(":\n")
	parsed, err := flare.ParseEvent([]byte(ev.Payload))
	if err != nil {
		return b.String()
	}
	if parsed.Message.Formatted != "" {
		fmt.Fprintf(&b, "%s\n", parsed.Message.Formatted)
	}
	for _, x := range parsed.Exception.Values {
		fmt.Fprintf(&b, "\n%s: %s\n", x.Type, x.Value)
		if x.Stacktrace == nil {
			continue
		}
		frames := x.Stacktrace.Frames
		if len(frames) > 25 {
			frames = frames[len(frames)-25:]
		}
		for _, f := range frames {
			file := f.Filename
			if file == "" {
				file = f.AbsPath
			}
			inApp := f.InApp != nil && *f.InApp
			mark := "  "
			if inApp {
				mark = "* "
			}
			fmt.Fprintf(&b, "%s%s:%d in %s\n", mark, file, f.Lineno, f.Function)
			if inApp && f.ContextLine != "" {
				fmt.Fprintf(&b, "      > %s\n", strings.TrimSpace(f.ContextLine))
			}
		}
	}
	if b.Len() > maxDetails {
		return b.String()[:maxDetails]
	}
	return b.String()
}

// Noticed hands a new or regressed error group to Devop. False means it
// didn't — Devop isn't here, the app isn't its kind, or the call failed —
// and the error is the mechanic's as before.
func (d *Devop) Noticed(ctx context.Context, app *store.App, g *store.ErrorGroup) bool {
	if !d.Takes(app) {
		return false
	}
	if _, err := d.Submit(ctx, handoffSource(g.ID), "fog"); err != nil {
		d.Log.Warn("handing a new error to Devop", "app", app.Name, "group", g.ID, "err", err)
		return false
	}
	return true
}

// Tick keeps every standing handoff up to date: one whose error group a
// person resolved or ignored (or that is gone) is withdrawn; the rest are
// read back from Devop; and once a deploy follows Devop's merge, the error
// is watched on it — quiet through the window, the group is resolved on
// that release and the handoff withdrawn, which is what tells Devop its
// fix held.
func (d *Devop) Tick(ctx context.Context) {
	list, err := d.Store.ListHandoffs(true, 500)
	if err != nil || len(list) == 0 {
		return
	}
	devop, err := d.app()
	if err != nil {
		return
	}
	for i := range list {
		h := &list[i]
		g, err := d.handoffGroup(h.Source)
		if err != nil {
			d.withdrawQuietly(ctx, h, "its error is gone from fog")
			continue
		}
		switch g.Status {
		case "resolved":
			d.withdrawQuietly(ctx, h, "the error was resolved in fog")
			continue
		case "ignored":
			d.withdrawQuietly(ctx, h, "the error was ignored in fog")
			continue
		}
		raw, err := d.Call(ctx, devop, http.MethodGet, devopIssues+h.Key, nil)
		if isNotFound(err) {
			// A Devop that lost it: say it again rather than wait on nothing.
			if _, err := d.Submit(ctx, h.Source, "fog"); err != nil {
				d.Store.SetHandoffError(h.ID, oneLine(err.Error(), 300))
			}
			continue
		}
		if err != nil {
			d.Store.SetHandoffError(h.ID, oneLine(err.Error(), 300))
			continue
		}
		d.Store.SetHandoffAnswer(h.ID, string(raw))
		var a DevopAnswer
		if json.Unmarshal(raw, &a) != nil {
			continue
		}
		d.watch(ctx, h, g, &a)
	}
}

func (d *Devop) withdrawQuietly(ctx context.Context, h *store.Handoff, why string) {
	if err := d.Withdraw(ctx, h, "fog", why); err != nil {
		d.Log.Warn("withdrawing a handoff", "source", h.Source, "err", err)
	}
}

// watch follows a handoff past Devop's merge. Until Devop has merged, the
// app's commit is only remembered. After, the first different commit the
// app runs is taken to carry the merge (fog deploys every push), and the
// error is looked for on it: back again, the watch ends and waits for the
// next deploy — Devop sees the issue still open and says its fix changed
// nothing; quiet for handoffWatch, it is fixed.
func (d *Devop) watch(ctx context.Context, h *store.Handoff, g *store.ErrorGroup, a *DevopAnswer) {
	app, err := d.Store.AppByID(g.AppID)
	if err != nil {
		return
	}
	merged := a.Issue != nil && a.Issue.Fix != nil && a.Issue.Fix.Kind == "fix" && a.Issue.Fix.State == "merged"
	if !merged {
		if h.BaseCommit != app.DeployedCommit || h.WatchCommit != "" {
			d.Store.SetHandoffWatch(h.ID, app.DeployedCommit, "", "")
		}
		return
	}
	now := d.clock().UTC()
	if h.WatchCommit == "" || h.WatchCommit != app.DeployedCommit {
		if app.DeployedCommit != "" && app.DeployedCommit != h.BaseCommit {
			d.Store.SetHandoffWatch(h.ID, h.BaseCommit, app.DeployedCommit, now.Format(time.RFC3339))
		}
		return
	}
	if cameBack(d.Store, g.ID, h.WatchCommit, h.WatchSince) {
		d.Store.SetHandoffWatch(h.ID, h.WatchCommit, "", "")
		return
	}
	since, err := time.Parse(time.RFC3339, h.WatchSince)
	if err != nil || now.Before(since.Add(handoffWatch)) {
		return
	}
	d.Store.ResolveErrorGroup(g.ID, h.WatchCommit)
	d.Store.Audit("fog", "maintenance.handoff.fixed", h.App, store.AuditDetail(map[string]any{"source": h.Source, "commit": h.WatchCommit}))
	d.withdrawQuietly(ctx, h, "the error stayed away on the deploy that followed Devop's merge")
}

// Loop runs Tick every interval until ctx ends.
func (d *Devop) Loop(ctx context.Context, interval time.Duration) {
	loop.Every(ctx, interval, interval, d.Tick)
}
