package maintenance

// Configuration changes: the mechanic's other kind of proposal. Some faults
// aren't in any app's code: Fit can't reach ntfy because ntfy isn't a sealed
// peer, and the fix is one field of ntfy's spec. The mechanic proposes such a
// change as a set of merge patches against apps' specs, and it reaches the
// apps the way a patch does, through a plan the operator approves.
//
// What is different is how it is held to account. A config change is applied
// "commit confirmed" (Junos's word for it): before anything is written, fog
// records what it will be measured against, the health of every app the
// change can touch and every critical issue already open. It then applies
// the change one app at a time, and puts the change on probation. Inside the
// window a regression puts every app back without asking: an app that was
// up going down or unhealthy, or a new critical issue. At the end, what the
// mechanic said the change would do (an issue gone, a wire open, an app
// healthy) has to be true, or the change goes back too. A change nobody can
// show worked is drift, and drift is what this whole page exists to keep
// visible.
//
// A revert moves forward: it writes the old spec as a new revision, so the
// history says what happened, and it never overwrites a revision someone
// saved after the change. A fogd that stops in the middle of an apply
// reverts what it wrote when it starts again.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/store"
)

// configWatchFor is a config change's probation.
const configWatchFor = 10 * time.Minute

// configStrikes is how many checks in a row an app has to fail before the
// change is reverted: one bad probe is noise, two are a regression.
const configStrikes = 2

// ConfigChange is one app's part of a config proposal: an RFC 7396 merge
// patch against its newest spec. A key set to null removes it.
type ConfigChange struct {
	App   string          `json:"app"`
	Patch json.RawMessage `json:"patch" ts:"Record<string, unknown>"`
}

// ConfigExpect is something that will be true once the change works, and
// that fog can check by itself. Exactly one field is set.
type ConfigExpect struct {
	// IssueGone is the kind of an open issue of App's that the change
	// clears (fog_issues_list names them).
	IssueGone string `json:"issueGone,omitempty"`
	App       string `json:"app,omitempty"`
	// Wire is "consumer → provider": the consumer reaches the provider.
	Wire string `json:"wire,omitempty"`
	// Healthy is an app that is running and passing its health check.
	Healthy string `json:"healthy,omitempty"`
}

func (x ConfigExpect) String() string {
	switch {
	case x.IssueGone != "":
		return fmt.Sprintf("the issue %s on %s clears", x.IssueGone, x.App)
	case x.Wire != "":
		return "the wire " + x.Wire + " is open"
	case x.Healthy != "":
		return x.Healthy + " is up and healthy"
	}
	return "nothing"
}

// ConfigProposal is what the mechanic proposes: the changes, why, and how to
// tell they worked.
type ConfigProposal struct {
	Summary string         `json:"summary"`
	Reason  string         `json:"reason"`
	Changes []ConfigChange `json:"changes"`
	Expect  []ConfigExpect `json:"expect,omitempty"`
}

// FieldChange is one field a change moves, as JSON ("" for absent).
type FieldChange struct {
	Path   string `json:"path"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
}

// ConfigStep is one app's change as it will be applied.
type ConfigStep struct {
	App string `json:"app"`
	// FromRev is the revision the change is made on, and the one a revert
	// returns to.
	FromRev int64 `json:"fromRev"`
	// Spec is the whole new spec, as JSON.
	Spec   string        `json:"spec"`
	Fields []FieldChange `json:"fields"`
	// Access says the change touches what the app runs, binds, publishes,
	// reaches or is allowed (apps.SameAccessAs).
	Access bool `json:"access"`
	// Redeploy says the change takes effect only once the app is deployed
	// again; Version is what it is deployed at, the version it runs now, so a
	// config change never brings a new version in with it.
	Redeploy bool   `json:"redeploy"`
	Version  string `json:"version,omitempty"`
}

// ConfigPreview is what a config proposal would do: each app's step, and what
// it does to the wires between apps. config_check shows it to the mechanic;
// a plan freezes it.
type ConfigPreview struct {
	Summary string       `json:"summary"`
	Reason  string       `json:"reason"`
	Steps   []ConfigStep `json:"steps"`
	// WiresAdded and WiresRemoved are "consumer → provider:ports".
	WiresAdded   []string `json:"wiresAdded,omitempty"`
	WiresRemoved []string `json:"wiresRemoved,omitempty"`
	// RefusedAdded and RefusedCleared are wires a sealed app asks for that
	// fog starts or stops refusing, "consumer → provider".
	RefusedAdded   []string       `json:"refusedAdded,omitempty"`
	RefusedCleared []string       `json:"refusedCleared,omitempty"`
	Watch          []string       `json:"watch"`
	Expect         []ConfigExpect `json:"expect,omitempty"`
}

// AppHealth is one app's state as probation measures it.
type AppHealth struct {
	State   string `json:"state"`
	Healthy *bool  `json:"healthy,omitempty"`
}

// WroteRev is one revision an applied change wrote.
type WroteRev struct {
	App        string `json:"app"`
	FromRev    int64  `json:"fromRev"`
	Rev        int64  `json:"rev"`
	Redeployed bool   `json:"redeployed,omitempty"`
	// PutBack is the revision a revert wrote, once it has: a revert that
	// stops half-way and runs again skips what it already put back.
	PutBack int64 `json:"putBack,omitempty"`
}

// Probation is an applied config change's record: what it wrote, and what it
// is held to. It is written before the first revision is, and after every
// one, so a revert finds everything the change did whatever stopped it.
type Probation struct {
	Wrote    []WroteRev           `json:"wrote"`
	Baseline map[string]AppHealth `json:"baseline"`
	// Issues are the critical issues open before the change, by issueKey.
	Issues  []string       `json:"issues"`
	Strikes map[string]int `json:"strikes,omitempty"`
	// Applied is when the last step finished, the start of the window.
	Applied string `json:"applied,omitempty"`
	// Outcome is "kept" or "reverted" once probation ends, with why.
	Outcome string `json:"outcome,omitempty"`
	Why     string `json:"why,omitempty"`
}

// operatorOnly are the spec fields a config proposal may not touch. The
// acknowledgements become approvals only on an operator's own save
// (apps/approvals.go), and a secret's name in the spec is a promise of a
// value the mechanic never sees.
var operatorOnly = map[string]string{
	"acknowledgeHostAccess": "host folders outside fog's storage are approved by the operator in the spec editor",
	"acknowledgeRawSockets": "raw sockets are approved by the operator in the spec editor",
	"acknowledgeLanAccess":  "a place on the household LAN is approved by the operator in the spec editor",
	"acknowledgeDevices":    "host devices are approved by the operator in the spec editor",
	"secrets":               "secrets hold values the mechanic never sees; the operator sets them in the app's settings",
}

// liveFields take effect without a deploy: who an app reaches is read from
// its newest revision (apps.deployedSpecsFrom), and the rest is read by fog,
// not by the app's containers.
var liveFields = map[string]bool{"reach": true, "uses": true, "updatePolicy": true, "backup": true, "notes": true}

// mergePatch applies an RFC 7396 merge patch to doc.
func mergePatch(doc, patch any) any {
	p, ok := patch.(map[string]any)
	if !ok {
		return patch
	}
	d, ok := doc.(map[string]any)
	if !ok {
		d = map[string]any{}
	}
	out := make(map[string]any, len(d))
	for k, v := range d {
		out[k] = v
	}
	for k, v := range p {
		if v == nil {
			delete(out, k)
			continue
		}
		out[k] = mergePatch(out[k], v)
	}
	return out
}

// fieldDiff lists the fields that differ between two decoded JSON values,
// by dotted path; an array is compared whole.
func fieldDiff(path string, a, b any, out *[]FieldChange) {
	am, aok := a.(map[string]any)
	bm, bok := b.(map[string]any)
	if aok && bok {
		keys := map[string]bool{}
		for k := range am {
			keys[k] = true
		}
		for k := range bm {
			keys[k] = true
		}
		sorted := make([]string, 0, len(keys))
		for k := range keys {
			sorted = append(sorted, k)
		}
		sort.Strings(sorted)
		for _, k := range sorted {
			p := k
			if path != "" {
				p = path + "." + k
			}
			fieldDiff(p, am[k], bm[k], out)
		}
		return
	}
	ja, jb := jsonOf(a), jsonOf(b)
	if ja != jb {
		*out = append(*out, FieldChange{Path: path, Before: ja, After: jb})
	}
}

func jsonOf(v any) string {
	if v == nil {
		return ""
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// canonical decodes a spec's JSON the way the spec itself encodes it, so a
// diff compares fields, not spellings.
func canonical(spec *apps.AppSpec) (any, error) {
	b, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	var v any
	return v, json.Unmarshal(b, &v)
}

// strictSpec decodes a spec refusing any field AppSpec doesn't have: a
// misspelled field would otherwise be dropped without a word, and the change
// would do nothing while saying it did.
func strictSpec(b []byte) (*apps.AppSpec, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var s apps.AppSpec
	if err := dec.Decode(&s); err != nil {
		return nil, err
	}
	return &s, nil
}

// wireString is how a wire reads: "consumer → provider:ports".
func wireString(w apps.Wire) string {
	ports := make([]string, len(w.Ports))
	for i, p := range w.Ports {
		ports[i] = fmt.Sprint(p)
	}
	return w.Consumer + " → " + w.Provider + ":" + strings.Join(ports, ",")
}

// PreviewConfig works out what a config proposal would do without changing
// anything, and refuses one that can't be applied: an app that isn't there,
// a field the mechanic may not touch or AppSpec doesn't have, a spec the
// spec editor's save would refuse, a change that changes nothing, or an
// expectation fog can't check.
func (m *Mechanic) PreviewConfig(ctx context.Context, p ConfigProposal) (*ConfigPreview, error) {
	if strings.TrimSpace(p.Summary) == "" {
		return nil, errors.New("a config change needs a summary")
	}
	if len(p.Changes) == 0 {
		return nil, errors.New("a config change needs at least one change")
	}
	if m.Engine == nil {
		return nil, errors.New("no app engine here")
	}
	pv := &ConfigPreview{Summary: p.Summary, Reason: p.Reason, Expect: p.Expect}
	override := map[string]*apps.AppSpec{}
	seen := map[string]bool{}
	for _, ch := range p.Changes {
		if ch.App == FogApp {
			return nil, errors.New("fog's own settings aren't app specs; a change to fog itself is a patch")
		}
		if seen[ch.App] {
			return nil, fmt.Errorf("%s is changed twice; put both changes in one patch", ch.App)
		}
		seen[ch.App] = true
		app, err := m.Store.AppByName(ch.App)
		if err != nil {
			return nil, fmt.Errorf("there is no app %q", ch.App)
		}
		rev, before, err := apps.SpecAt(m.Store, app.ID, 0)
		if err != nil {
			return nil, err
		}
		var patch map[string]any
		if err := json.Unmarshal(ch.Patch, &patch); err != nil || patch == nil {
			return nil, fmt.Errorf("%s: the patch has to be a JSON object (a merge patch of the spec)", ch.App)
		}
		for k := range patch {
			if why, ok := operatorOnly[k]; ok {
				return nil, fmt.Errorf("%s: %s can't be changed by the mechanic: %s", ch.App, k, why)
			}
		}
		was, err := canonical(before)
		if err != nil {
			return nil, err
		}
		merged, _ := json.Marshal(mergePatch(was, map[string]any(patch)))
		after, err := strictSpec(merged)
		if err != nil {
			return nil, fmt.Errorf("%s: the changed spec doesn't read as a spec: %w", ch.App, err)
		}
		if err := m.Engine.CheckSpec(ch.App, after); err != nil {
			return nil, fmt.Errorf("%s: fog would refuse this spec: %w", ch.App, err)
		}
		now, _ := canonical(after)
		step := ConfigStep{App: ch.App, FromRev: rev.Rev, Access: !apps.SameAccessAs(before, after)}
		fieldDiff("", was, now, &step.Fields)
		if len(step.Fields) == 0 {
			return nil, fmt.Errorf("%s: the patch changes nothing in its spec", ch.App)
		}
		specJSON, _ := json.Marshal(after)
		step.Spec = string(specJSON)
		if app.CurrentRev > 0 && app.DesiredState == "running" {
			for _, f := range step.Fields {
				if !liveFields[strings.SplitN(f.Path, ".", 2)[0]] {
					step.Redeploy = true
					break
				}
			}
		}
		if step.Redeploy {
			step.Version = m.pinFor(app, after)
		}
		pv.Steps = append(pv.Steps, step)
		override[ch.App] = after
	}
	before, refusedBefore, err := apps.PlanWiresWith(m.Store, nil)
	if err != nil {
		return nil, err
	}
	after, refusedAfter, err := apps.PlanWiresWith(m.Store, override)
	if err != nil {
		return nil, err
	}
	pv.WiresAdded, pv.WiresRemoved = diffStrings(wireStrings(before), wireStrings(after))
	pv.RefusedAdded, pv.RefusedCleared = diffStrings(refusedBefore, refusedAfter)
	pv.Watch = blastRadius(pv, before, after)
	for _, x := range p.Expect {
		if err := m.checkExpect(x, after); err != nil {
			return nil, err
		}
	}
	return pv, nil
}

// pinFor is the version an app's redeploy lands on: the one it runs. A
// patched git app builds its own stack, which doesn't move until a restack,
// so it needs no pin.
func (m *Mechanic) pinFor(app *store.App, spec *apps.AppSpec) string {
	if spec.Source.Type == "git" && m.Engine.Builder != nil && m.Engine.Builder.Downstream.Get(app.Name) != nil {
		return ""
	}
	if v, err := m.Store.CurrentAppVersion(app.ID); err == nil {
		return v.Ref
	}
	return ""
}

func wireStrings(ws []apps.Wire) []string {
	out := make([]string, len(ws))
	for i, w := range ws {
		out[i] = wireString(w)
	}
	return out
}

// diffStrings answers what is only in a (removed) and only in b (added).
func diffStrings(a, b []string) (added, removed []string) {
	for _, s := range b {
		if !slices.Contains(a, s) {
			added = append(added, s)
		}
	}
	for _, s := range a {
		if !slices.Contains(b, s) {
			removed = append(removed, s)
		}
	}
	return added, removed
}

// blastRadius is every app a change can touch: the apps it changes, and
// every app at either end of a wire to or from one of them, before or after.
func blastRadius(pv *ConfigPreview, before, after []apps.Wire) []string {
	set := map[string]bool{}
	for _, s := range pv.Steps {
		set[s.App] = true
	}
	changed := copySet(set)
	for _, w := range append(append([]apps.Wire{}, before...), after...) {
		if changed[w.Consumer] || changed[w.Provider] {
			set[w.Consumer], set[w.Provider] = true, true
		}
	}
	out := make([]string, 0, len(set))
	for a := range set {
		out = append(out, a)
	}
	sort.Strings(out)
	return out
}

func copySet(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// checkExpect refuses an expectation fog can't check, or one that can't come
// true: an issue that isn't open now, a wire the change doesn't open.
func (m *Mechanic) checkExpect(x ConfigExpect, after []apps.Wire) error {
	set := 0
	for _, f := range []string{x.IssueGone, x.Wire, x.Healthy} {
		if f != "" {
			set++
		}
	}
	if set != 1 {
		return errors.New("each expectation names exactly one of issueGone (with app), wire or healthy")
	}
	switch {
	case x.IssueGone != "":
		if x.App == "" {
			return errors.New("an issueGone expectation names the app the issue is on")
		}
		if !m.issueOpen(x.IssueGone, x.App) {
			return fmt.Errorf("there is no open issue %s on %s to clear; expect something that is false now", x.IssueGone, x.App)
		}
	case x.Wire != "":
		if !wireOpen(after, x.Wire) {
			return fmt.Errorf("with this change there is still no wire %s; check the reach and the sealed rules", x.Wire)
		}
	case x.Healthy != "":
		if _, err := m.Store.AppByName(x.Healthy); err != nil {
			return fmt.Errorf("there is no app %q", x.Healthy)
		}
	}
	return nil
}

// wireOpen reports whether "consumer → provider" is among the wires.
func wireOpen(ws []apps.Wire, want string) bool {
	consumer, provider, ok := strings.Cut(want, "→")
	if !ok {
		consumer, provider, ok = strings.Cut(want, "->")
	}
	if !ok {
		return false
	}
	consumer, provider = strings.TrimSpace(consumer), strings.TrimSpace(provider)
	provider, _, _ = strings.Cut(provider, ":")
	for _, w := range ws {
		if w.Consumer == consumer && w.Provider == provider {
			return true
		}
	}
	return false
}

func (m *Mechanic) issueOpen(kind, app string) bool {
	list, err := m.Store.ListIssues([]string{"open", "acked"}, 1000)
	if err != nil {
		return false
	}
	for _, is := range list {
		if is.Kind == kind && is.AppName == app {
			return true
		}
	}
	return false
}

func issueKey(is store.Issue) string { return is.Kind + "|" + is.AppName + "|" + is.Subject }

// criticalIssues are the open critical issues, by issueKey.
func (m *Mechanic) criticalIssues() ([]store.Issue, error) {
	list, err := m.Store.ListIssues([]string{"open"}, 1000)
	if err != nil {
		return nil, err
	}
	var out []store.Issue
	for _, is := range list {
		if is.Severity == "critical" {
			out = append(out, is)
		}
	}
	return out, nil
}

// health measures the apps named.
func (m *Mechanic) health(ctx context.Context, names []string) (map[string]AppHealth, error) {
	statuses := m.statuses
	if statuses == nil {
		statuses = func(ctx context.Context) ([]apps.AppStatus, error) { return m.Engine.Statuses(ctx, false) }
	}
	list, err := statuses(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]AppHealth{}
	for _, s := range list {
		if slices.Contains(names, s.Name) {
			out[s.Name] = AppHealth{State: s.State, Healthy: s.Healthy}
		}
	}
	return out, nil
}

// regressed says how an app is worse now than at the baseline, "" if it
// isn't: an app that was running stopped, or one that wasn't failing its
// health check now is.
func regressed(was, now AppHealth) string {
	if was.State != "running" {
		return ""
	}
	if now.State != "running" {
		return "stopped (" + now.State + ")"
	}
	if (was.Healthy == nil || *was.Healthy) && now.Healthy != nil && !*now.Healthy {
		return "failing its health check"
	}
	return ""
}

// configPlanFor makes a config case's plan.
func (m *Mechanic) configPlanFor(ctx context.Context, c *store.Case) (*Plan, error) {
	var prop ConfigProposal
	if err := json.Unmarshal([]byte(c.ConfigProposal), &prop); err != nil {
		return nil, err
	}
	pv, err := m.PreviewConfig(ctx, prop)
	if err != nil {
		return nil, err
	}
	p := &Plan{Case: c.ID, App: c.App, Subject: prop.Summary, Config: pv, WatchMinutes: int(configWatchFor / time.Minute)}
	var names []string
	for _, s := range pv.Steps {
		names = append(names, fmt.Sprintf("%s (revision %d)", s.App, s.FromRev))
	}
	p.Steps = append(p.Steps, "Measure what the change is held to: the health of "+strings.Join(pv.Watch, ", ")+", and the critical issues open now")
	for _, s := range pv.Steps {
		var fields []string
		for _, f := range s.Fields {
			fields = append(fields, fmt.Sprintf("%s %s → %s", f.Path, orNone(f.Before), orNone(f.After)))
		}
		step := fmt.Sprintf("Save a new revision of %s: %s", s.App, strings.Join(fields, "; "))
		if s.Redeploy {
			step += fmt.Sprintf(". Then deploy it again at the version it runs (%s), blue-green", apps.ShortRef(orNone(s.Version)))
		} else {
			step += ". It takes effect without a deploy"
		}
		p.Steps = append(p.Steps, step)
	}
	if len(pv.WiresAdded)+len(pv.WiresRemoved) > 0 {
		var w []string
		for _, s := range pv.WiresAdded {
			w = append(w, "opens "+s)
		}
		for _, s := range pv.WiresRemoved {
			w = append(w, "closes "+s)
		}
		p.Steps = append(p.Steps, "Between apps, this "+strings.Join(w, ", "))
	}
	expect := "nothing gets worse"
	if len(pv.Expect) > 0 {
		var xs []string
		for _, x := range pv.Expect {
			xs = append(xs, x.String())
		}
		expect = strings.Join(xs, ", and ")
	}
	p.Steps = append(p.Steps,
		fmt.Sprintf("Probation for %d minutes: if an app above that was up stops or starts failing its health check, or a new critical issue appears, put every app back to %s", p.WatchMinutes, strings.Join(names, ", ")),
		"At the end, keep the change only if "+expect+"; otherwise put it back the same way")
	p.Hash = p.hash()
	return p, nil
}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}

// applyConfig applies an approved config plan: baseline, then each app's
// revision (and deploy) in order, then probation. A step that fails puts
// back the ones before it.
func (m *Mechanic) applyConfig(ctx context.Context, p *Plan, actor string) error {
	pv := p.Config
	prob := &Probation{Baseline: map[string]AppHealth{}}
	if base, err := m.health(ctx, pv.Watch); err == nil {
		prob.Baseline = base
	} else {
		return fmt.Errorf("measuring the apps before the change: %w", err)
	}
	issues, err := m.criticalIssues()
	if err != nil {
		return err
	}
	for _, is := range issues {
		prob.Issues = append(prob.Issues, issueKey(is))
	}
	save := func() error {
		b, _ := json.Marshal(prob)
		return m.Store.SetCaseProbation(p.Case, string(b))
	}
	if err := save(); err != nil {
		return err
	}
	comment := fmt.Sprintf("maintenance case %d: %s", p.Case, oneLine(pv.Summary, 120))
	who := fmt.Sprintf("mechanic (approved by %s)", actor)
	undo := func(why string, cause error) error {
		msg := m.revertConfig(context.WithoutCancel(ctx), p.Case, prob, why)
		return fmt.Errorf("%w; %s", cause, msg)
	}
	for _, s := range pv.Steps {
		app, err := m.Store.AppByName(s.App)
		if err != nil {
			return undo(s.App+" is gone", err)
		}
		latest, err := m.Store.LatestRevision(app.ID)
		if err != nil {
			return undo("reading "+s.App, err)
		}
		if latest.Rev != s.FromRev {
			return undo(s.App+" changed after the plan", ErrStalePlan)
		}
		spec, err := apps.ParseSpec(s.Spec)
		if err != nil {
			return undo("reading the plan", err)
		}
		rev, err := m.Engine.UpdateSpecRev(ctx, s.App, spec, nil, comment, who)
		if err != nil {
			return undo("saving "+s.App, err)
		}
		prob.Wrote = append(prob.Wrote, WroteRev{App: s.App, FromRev: s.FromRev, Rev: rev, Redeployed: s.Redeploy})
		if err := save(); err != nil {
			return undo("recording the change", err)
		}
		if s.Redeploy {
			if err := m.redeploy(ctx, s.App, s.Version, actor); err != nil {
				return undo("deploying "+s.App, fmt.Errorf("deploying %s failed: %w", s.App, err))
			}
		}
	}
	now := time.Now().UTC()
	prob.Applied = now.Format(time.RFC3339)
	if err := save(); err != nil {
		return err
	}
	if m.Sweep != nil {
		go m.Sweep(context.WithoutCancel(ctx))
	}
	if err := m.Store.SetCaseApplied(p.Case, "", now.Add(time.Duration(p.WatchMinutes)*time.Minute).Format(time.RFC3339)); err != nil {
		return err
	}
	m.Store.Audit(actor, "maintenance.config.applied", p.App, store.AuditDetail(map[string]any{"case": p.Case, "wrote": prob.Wrote}))
	return m.Store.SetCaseStatus(p.Case, StatusWatching, "")
}

// redeploy deploys an app's newest revision at the version it runs.
func (m *Mechanic) redeploy(ctx context.Context, app, version, actor string) error {
	if m.deploy != nil {
		return m.deploy(ctx, app, actor)
	}
	if version != "" {
		return m.Engine.DeployVersion(ctx, app, version, actor)
	}
	return m.Engine.Deploy(ctx, app, 0, actor)
}

// revertConfig puts back what a config change wrote, newest first, and
// answers what it did. A revision someone saved after the change is theirs:
// that app is left alone and the answer says so.
func (m *Mechanic) revertConfig(ctx context.Context, caseID int64, prob *Probation, why string) string {
	var done, left, failed []string
	save := func() {
		b, _ := json.Marshal(prob)
		m.Store.SetCaseProbation(caseID, string(b))
	}
	for i := len(prob.Wrote) - 1; i >= 0; i-- {
		w := &prob.Wrote[i]
		if w.PutBack != 0 {
			done = append(done, fmt.Sprintf("%s (revision %d)", w.App, w.FromRev))
			continue
		}
		app, err := m.Store.AppByName(w.App)
		if err != nil {
			failed = append(failed, w.App+" is gone")
			continue
		}
		latest, err := m.Store.LatestRevision(app.ID)
		if err != nil {
			failed = append(failed, w.App+": "+err.Error())
			continue
		}
		if latest.Rev != w.Rev {
			left = append(left, fmt.Sprintf("%s (revision %d was saved after the change)", w.App, latest.Rev))
			continue
		}
		_, old, err := apps.SpecAt(m.Store, app.ID, w.FromRev)
		if err != nil {
			failed = append(failed, w.App+": "+err.Error())
			continue
		}
		rev, err := m.Engine.UpdateSpecRev(ctx, w.App, old, nil, fmt.Sprintf("maintenance case %d: put back (%s)", caseID, oneLine(why, 120)), "mechanic")
		if err != nil {
			failed = append(failed, w.App+": "+err.Error())
			continue
		}
		w.PutBack = rev
		save()
		if w.Redeployed {
			if err := m.redeploy(ctx, w.App, m.pinFor(app, old), "mechanic"); err != nil {
				failed = append(failed, w.App+" was saved back but its deploy failed: "+err.Error())
				continue
			}
		}
		done = append(done, fmt.Sprintf("%s (revision %d)", w.App, w.FromRev))
	}
	prob.Outcome, prob.Why = "reverted", why
	save()
	if m.Sweep != nil {
		go m.Sweep(context.WithoutCancel(ctx))
	}
	var parts []string
	if len(done) > 0 {
		parts = append(parts, "put back "+strings.Join(done, ", "))
	}
	if len(left) > 0 {
		parts = append(parts, "left alone "+strings.Join(left, ", "))
	}
	if len(failed) > 0 {
		parts = append(parts, "COULD NOT put back "+strings.Join(failed, "; "))
	}
	if len(parts) == 0 {
		parts = append(parts, "nothing had been written yet")
	}
	m.Store.Audit("mechanic", "maintenance.config.reverted", "", store.AuditDetail(map[string]any{"case": caseID, "why": why, "done": done, "left": left, "failed": failed}))
	return strings.Join(parts, "; ")
}

// watchConfig checks one config change on probation: a regression reverts
// it at once; at the end of the window it is kept if its expectations hold.
func (m *Mechanic) watchConfig(ctx context.Context, c *store.Case, p *Plan) {
	var prob Probation
	if json.Unmarshal([]byte(c.Probation), &prob) != nil || p.Config == nil {
		return
	}
	revert := func(why string) {
		m.Store.SetCaseStatus(c.ID, StatusApplying, "putting the change back: "+why)
		msg := m.revertConfig(ctx, c.ID, &prob, why)
		m.Store.SetCaseStatus(c.ID, StatusWaiting, fmt.Sprintf("the change went back on probation: %s. Fog %s. Tell the mechanic what you see, or close the case.", why, msg))
	}
	now, err := m.health(ctx, p.Config.Watch)
	if err == nil {
		if prob.Strikes == nil {
			prob.Strikes = map[string]int{}
		}
		for _, name := range p.Config.Watch {
			if bad := regressed(prob.Baseline[name], now[name]); bad != "" {
				prob.Strikes[name]++
				if prob.Strikes[name] >= configStrikes {
					revert(name + " is " + bad)
					return
				}
			} else {
				delete(prob.Strikes, name)
			}
		}
		b, _ := json.Marshal(prob)
		m.Store.SetCaseProbation(c.ID, string(b))
	}
	if is := m.newCritical(&prob, p.Config.Watch); is != nil {
		where := "fog"
		if is.AppName != "" {
			where = is.AppName
		}
		revert(fmt.Sprintf("a new critical issue on %s: %s", where, is.Title))
		return
	}
	until, err := time.Parse(time.RFC3339, c.WatchUntil)
	if err != nil || time.Now().Before(until) {
		return
	}
	// The issues have to have been looked at since the change, or "the issue
	// is gone" would be read off a sweep from before it.
	if m.LastSweep != nil && m.Sweep != nil && m.LastSweep() < prob.Applied {
		go m.Sweep(context.WithoutCancel(ctx))
		return
	}
	if unmet := m.unmet(ctx, p.Config.Expect, now); len(unmet) > 0 {
		revert("it didn't do what it was for: " + strings.Join(unmet, "; "))
		return
	}
	m.keepConfig(c, &prob, "probation passed", "mechanic")
}

// keepConfig ends a change's probation with the change kept.
func (m *Mechanic) keepConfig(c *store.Case, prob *Probation, why, actor string) {
	prob.Outcome, prob.Why = "kept", why
	b, _ := json.Marshal(prob)
	m.Store.SetCaseProbation(c.ID, string(b))
	m.Store.SetCaseStatus(c.ID, StatusClosed, "")
	removeWorkspace(m.DataDir, c.ID)
	m.Store.Audit(actor, "maintenance.config.kept", c.App, store.AuditDetail(map[string]any{"case": c.ID, "why": why}))
}

// newCritical is a critical issue that wasn't open at the baseline, on an
// app the change can touch or on fog itself.
func (m *Mechanic) newCritical(prob *Probation, watch []string) *store.Issue {
	issues, err := m.criticalIssues()
	if err != nil {
		return nil
	}
	for _, is := range issues {
		if slices.Contains(prob.Issues, issueKey(is)) {
			continue
		}
		if is.AppName == "" || slices.Contains(watch, is.AppName) {
			return &is
		}
	}
	return nil
}

// unmet lists the expectations that don't hold.
func (m *Mechanic) unmet(ctx context.Context, xs []ConfigExpect, now map[string]AppHealth) []string {
	var out []string
	var wires []apps.Wire
	for _, x := range xs {
		switch {
		case x.IssueGone != "":
			if m.issueOpen(x.IssueGone, x.App) {
				out = append(out, x.IssueGone+" is still open on "+x.App)
			}
		case x.Wire != "":
			if wires == nil {
				wires, _, _ = apps.PlanWiresWith(m.Store, nil)
			}
			if !wireOpen(wires, x.Wire) {
				out = append(out, "there is no wire "+x.Wire)
			}
		case x.Healthy != "":
			h, ok := now[x.Healthy]
			if !ok {
				hs, _ := m.health(ctx, []string{x.Healthy})
				h = hs[x.Healthy]
			}
			if h.State != "running" || (h.Healthy != nil && !*h.Healthy) {
				out = append(out, x.Healthy+" isn't up and healthy")
			}
		}
	}
	return out
}

// RevertConfig is the operator putting a change on probation back now.
func (m *Mechanic) RevertConfig(ctx context.Context, caseID int64, actor string) error {
	c, _, prob, err := m.onProbation(caseID)
	if err != nil {
		return err
	}
	m.Store.SetCaseStatus(caseID, StatusApplying, "putting the change back")
	msg := m.revertConfig(ctx, caseID, prob, "the operator ("+actor+") asked")
	m.Store.SetCaseStatus(c.ID, StatusWaiting, "the change was put back: fog "+msg)
	return nil
}

// KeepConfig is the operator ending a change's probation early, keeping it.
func (m *Mechanic) KeepConfig(caseID int64, actor string) error {
	c, _, prob, err := m.onProbation(caseID)
	if err != nil {
		return err
	}
	m.keepConfig(c, prob, "kept by "+actor+" before probation ended", actor)
	return nil
}

func (m *Mechanic) onProbation(caseID int64) (*store.Case, *Plan, *Probation, error) {
	c, err := m.Store.CaseByID(caseID)
	if err != nil {
		return nil, nil, nil, err
	}
	var p Plan
	var prob Probation
	if c.Status != StatusWatching || json.Unmarshal([]byte(c.Plan), &p) != nil || p.Config == nil ||
		json.Unmarshal([]byte(c.Probation), &prob) != nil {
		return nil, nil, nil, errors.New("this case has no config change on probation")
	}
	return c, &p, &prob, nil
}

// recoverConfig reverts a config change fog stopped in the middle of
// applying: half a change is worse than none, and nobody watched it.
func (m *Mechanic) recoverConfig(ctx context.Context, c store.Case) bool {
	var prob Probation
	if c.Probation == "" || json.Unmarshal([]byte(c.Probation), &prob) != nil {
		return false
	}
	m.Store.SetCaseStatus(c.ID, StatusApplying, "fog restarted while applying this config change; putting it back")
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Minute)
		defer cancel()
		msg := m.revertConfig(ctx, c.ID, &prob, "fog restarted while applying it")
		m.Store.SetCaseStatus(c.ID, StatusWaiting, "fog restarted while applying this config change, so fog "+msg)
	}()
	return true
}
