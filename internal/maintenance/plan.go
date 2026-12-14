package maintenance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gitea.lan/matthew/fog/internal/backup"
	"gitea.lan/matthew/fog/internal/loop"
	"gitea.lan/matthew/fog/internal/patchreg"
	"gitea.lan/matthew/fog/internal/store"
)

// Plan is what applying a case's patch will do, frozen when it is made and
// approved as a whole. Apply refuses a plan the world has moved under —
// the stack changed, the app deployed something else, the mechanic
// proposed again — the way terraform refuses a stale plan: the operator
// approved this, not whatever it would be now.
type Plan struct {
	Case    int64  `json:"case"`
	App     string `json:"app"`
	Patch   string `json:"patch"`
	Subject string `json:"subject"`
	// StackTip is the app's stack when the plan was made ("" for an app
	// with none yet); Deployed what it ran.
	StackTip string `json:"stackTip,omitempty"`
	Deployed string `json:"deployed"`
	// Snapshot says a snapshot is taken first (the app's update setting).
	Snapshot bool `json:"snapshot"`
	// Watch is how long fog watches the app after the deploy; WatchError
	// the error group it watches, when the case came from one.
	WatchMinutes int   `json:"watchMinutes"`
	WatchError   int64 `json:"watchError,omitempty"`
	// Rollback is the version a regression returns the app to.
	Rollback string `json:"rollback"`
	// Onto and Replaces make a port: the stack moves onto the upstream
	// commit Onto without the patch Replaces, and the new patch takes its
	// place.
	Onto     string `json:"onto,omitempty"`
	Replaces string `json:"replaces,omitempty"`
	Mod      string `json:"mod,omitempty"`
	// Variant is the patch on Patch this case fits, and Envelope what
	// Patch said of the fit: whether it stays inside the recipe's envelope.
	Variant  string         `json:"variant,omitempty"`
	Envelope *patchreg.Scan `json:"envelope,omitempty"`
	// Config is a config change's plan, in place of a patch's.
	Config *ConfigPreview `json:"config,omitempty"`
	Steps  []string       `json:"steps"`
	Hash   string         `json:"hash"`
}

// watchFor is how long a deployed fix is watched before the case closes.
const watchFor = 15 * time.Minute

// ErrStalePlan is an approval of a plan that no longer describes what would
// happen.
var ErrStalePlan = errors.New("the plan is out of date: the app or its patches changed since it was made; make it again")

func (p *Plan) hash() string {
	q := *p
	q.Hash = ""
	b, _ := json.Marshal(q)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// MakePlan freezes what applying the case's proposal would do.
func (m *Mechanic) MakePlan(ctx context.Context, caseID int64) (*Plan, error) {
	c, err := m.Store.CaseByID(caseID)
	if err != nil {
		return nil, err
	}
	if c.Proposal == "" && c.ConfigProposal == "" {
		return nil, errors.New("the mechanic hasn't proposed anything yet")
	}
	if m.Running(caseID) {
		return nil, ErrBusy
	}
	switch c.Status {
	case StatusProposed, StatusWaiting, StatusPlanned:
	default:
		return nil, fmt.Errorf("a case that is %s can't be planned", c.Status)
	}
	p, err := m.planFor(ctx, c)
	if err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(p)
	if err := m.Store.SetCasePlan(caseID, string(raw)); err != nil {
		return nil, err
	}
	m.Store.SetCaseStatus(caseID, StatusPlanned, "")
	return p, nil
}

func (m *Mechanic) planFor(ctx context.Context, c *store.Case) (*Plan, error) {
	if c.ConfigProposal != "" {
		return m.configPlanFor(ctx, c)
	}
	app, spec, err := m.appOf(ctx, c.App)
	if err != nil {
		return nil, err
	}
	subject, _ := wsGit(ctx, workspaceDir(m.DataDir, c.ID), "log", "-1", "--format=%s", c.Proposal)
	p := &Plan{Case: c.ID, App: c.App, Patch: c.Proposal, Subject: subject, Deployed: app.DeployedCommit,
		Rollback: app.DeployedCommit, WatchMinutes: int(watchFor / time.Minute)}
	if d := m.Engine.Builder.Downstream.Get(app.Name); d != nil {
		p.StackTip = d.Local(ctx)
	}
	if m.Updates != nil {
		global, _ := m.Store.GetSetting(backup.SettingBackupBeforeUpdate)
		p.Snapshot = backup.SnapshotsBeforeUpdate(spec, global)
	}
	if id, ok := strings.CutPrefix(c.Source, "error:"); ok {
		fmt.Sscan(id, &p.WatchError)
	}
	if mod := workspaceMod(ctx, workspaceDir(m.DataDir, c.ID)); mod != nil {
		p.Mod = mod.Name
	}
	if c.Kind == "port" {
		p.Onto = portOnto(c.Source)
		d := m.Engine.Builder.Downstream.Get(app.Name)
		if d == nil || p.Onto == "" {
			return nil, errors.New("this port has no restack to finish")
		}
		lc := d.LastConflict()
		if lc == nil || lc.Conflict == nil || lc.Onto != p.Onto {
			return nil, errors.New("the restack this port was for is no longer the one in the way; open a new case from the conflict")
		}
		p.Replaces = lc.Conflict.SHA
	}
	if id, ok := strings.CutPrefix(c.Source, PatchSourcePrefix); ok {
		p.Variant = id
		if diff, err := wsGit(ctx, workspaceDir(m.DataDir, c.ID), "diff", "--no-color", c.Proposal+"^", c.Proposal); err == nil {
			if s, err := m.scanFit(ctx, id, diff); err == nil {
				p.Envelope = s
			} else {
				p.Steps = append(p.Steps, "Patch couldn't check the fit against the recipe's envelope ("+oneLine(err.Error(), 200)+"); read the change yourself")
			}
		}
		if p.Envelope != nil && p.Envelope.Revoked {
			return nil, errors.New("Patch has revoked this patch since the case opened; close the case")
		}
		if p.Envelope != nil && !p.Envelope.InsideEnvelope {
			p.Steps = append(p.Steps, "Note: the fit goes OUTSIDE the recipe's envelope (see below); approve only if that is what you want")
		}
	}
	if p.Snapshot {
		p.Steps = append(p.Steps, "Take a snapshot of "+app.Name)
	}
	if p.Replaces != "" {
		p.Steps = append(p.Steps, fmt.Sprintf("Move %s's other local patches onto upstream %.12s, leaving out the old %.12s", app.Name, p.Onto, p.Replaces))
	}
	addStep := fmt.Sprintf("Add “%s” to %s's local patches", subject, app.Name)
	if p.Mod != "" {
		addStep += " as part of the mod " + p.Mod
	}
	p.Steps = append(p.Steps, addStep,
		"Build and deploy "+app.Name+" with it (blue-green: the running version serves until the new one is healthy)")
	if c.App == FogApp {
		p.Steps[len(p.Steps)-1] = "Build fogd from the stack here, sign it with this server's own key, and install it; fog restarts, and the self-update guard puts the previous fogd back if the new one doesn't come up healthy"
		p.Steps = append(p.Steps, fmt.Sprintf("Watch for %d minutes that the new fogd stays up, then close the case", p.WatchMinutes))
	} else if p.WatchError != 0 {
		p.Steps = append(p.Steps, fmt.Sprintf("Watch error group %d for %d minutes; if it happens again on the new version, roll back to %.12s and drop the patch", p.WatchError, p.WatchMinutes, p.Rollback))
	} else {
		p.Steps = append(p.Steps, fmt.Sprintf("Watch %s for %d minutes, then close the case", app.Name, p.WatchMinutes))
	}
	p.Hash = p.hash()
	return p, nil
}

// Approve applies the case's plan, the one whose hash the operator saw, in
// the background. It refuses a plan that is stale.
func (m *Mechanic) Approve(ctx context.Context, caseID int64, hash, actor string) error {
	c, err := m.Store.CaseByID(caseID)
	if err != nil {
		return err
	}
	if c.Status != StatusPlanned || c.Plan == "" {
		return errors.New("the case has no plan waiting for approval")
	}
	var p Plan
	if err := json.Unmarshal([]byte(c.Plan), &p); err != nil {
		return err
	}
	if p.Hash != hash {
		return ErrStalePlan
	}
	now, err := m.planFor(ctx, c)
	if err != nil {
		return err
	}
	if now.Hash != p.Hash {
		m.Store.SetCasePlan(caseID, "")
		m.Store.SetCaseStatus(caseID, StatusProposed, ErrStalePlan.Error())
		return ErrStalePlan
	}
	if err := m.Store.SetCaseStatus(caseID, StatusApplying, ""); err != nil {
		return err
	}
	m.Store.Audit(actor, "maintenance.plan.approve", p.App, store.AuditDetail(map[string]any{"case": caseID, "patch": p.Patch, "plan": p.Hash}))
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
		defer cancel()
		apply := m.apply
		if p.Config != nil {
			apply = m.applyConfig
		}
		if err := apply(ctx, &p, actor); err != nil {
			m.Log.Warn("applying a maintenance plan", "case", caseID, "err", err)
			m.Store.SetCaseStatus(caseID, StatusWaiting, "applying the plan failed: "+err.Error())
		}
	}()
	return nil
}

// apply runs an approved plan: snapshot, stack, deploy, then hand the case
// to the watch.
func (m *Mechanic) apply(ctx context.Context, p *Plan, actor string) error {
	app, spec, err := m.appOf(ctx, p.App)
	if err != nil {
		return err
	}
	if p.Snapshot && m.Updates != nil && p.App != FogApp {
		if err := m.Updates.Snapshot(ctx, app.Name, spec, "pre-maintenance"); err != nil {
			return err
		}
	}
	work := workspaceDir(m.DataDir, p.Case)
	if _, err := wsGit(ctx, work, "update-ref", "refs/fog/proposal", p.Patch); err != nil {
		return err
	}
	unlock := m.Engine.Builder.Downstream.Lock(app.Name)
	stack, err := OpenStack(ctx, m.Engine.Builder, *app, spec)
	if err != nil {
		unlock()
		return err
	}
	if p.Replaces != "" {
		res, err := stack.RestackWithout(ctx, p.Onto, []string{p.Replaces}, true)
		if err == nil && res.Conflict != nil {
			err = fmt.Errorf("another patch, “%s”, conflicts too; port it in its own case", res.Conflict.Subject)
		}
		if err != nil {
			unlock()
			return err
		}
		m.Store.DismissNoticeByKind(NoticeRestackConflict, p.App)
	}
	patch, err := stack.Append(ctx, workspaceGitDir(work), "refs/fog/proposal")
	if err == nil {
		if mod := workspaceMod(ctx, work); mod != nil {
			if serr := stack.SaveMod(*mod); serr != nil {
				m.Log.Warn("saving a mod", "app", app.Name, "err", serr)
			}
		}
	}
	unlock()
	if err != nil {
		return err
	}
	if p.App == FogApp {
		return m.applyToFog(ctx, p, actor, patch.SHA)
	}
	deploy := m.deploy
	if deploy == nil {
		deploy = func(ctx context.Context, name, actor string) error { return m.Engine.Deploy(ctx, name, 0, actor) }
	}
	if err := deploy(ctx, app.Name, actor); err != nil {
		m.dropPatch(context.WithoutCancel(ctx), app.Name, patch.SHA)
		return fmt.Errorf("the deploy failed, so the patch was taken back out: %w", err)
	}
	app, _, _ = m.appOf(ctx, p.App)
	until := time.Now().UTC().Add(time.Duration(p.WatchMinutes) * time.Minute).Format(time.RFC3339)
	if err := m.Store.SetCaseApplied(p.Case, app.DeployedCommit, until); err != nil {
		return err
	}
	m.Store.Audit(actor, "maintenance.plan.applied", app.Name, store.AuditDetail(map[string]any{"case": p.Case, "commit": app.DeployedCommit}))
	if p.Variant != "" {
		m.config().patchBeacon(ctx, patchreg.Beacon{Variant: p.Variant, Event: "installed"},
			patchreg.Beacon{Variant: p.Variant, Event: "fitted", Fit: &patchreg.Fit{Method: "ai", Attempts: 1, Passed: true}})
	}
	return m.Store.SetCaseStatus(p.Case, StatusWatching, "")
}

func (m *Mechanic) dropPatch(ctx context.Context, app, sha string) {
	app = component(app)
	defer m.Engine.Builder.Downstream.Lock(app)()
	if d := m.Engine.Builder.Downstream.Get(app); d != nil {
		if err := d.Drop(ctx, sha); err != nil {
			m.Log.Warn("dropping a maintenance patch", "app", app, "err", err)
		}
	}
}

// Watch checks every case that is watching a deployed fix: one whose error
// came back on the new version is rolled back and its patch dropped; one
// that stayed quiet through its window closes, and its error group is
// resolved on the release that fixed it.
func (m *Mechanic) Watch(ctx context.Context) {
	cases, err := m.Store.CasesInStatus(StatusWatching)
	if err != nil {
		return
	}
	for _, c := range cases {
		var p Plan
		if json.Unmarshal([]byte(c.Plan), &p) != nil {
			continue
		}
		if p.Config != nil {
			m.watchConfig(ctx, &c, &p)
			continue
		}
		if c.App == FogApp {
			if until, err := time.Parse(time.RFC3339, c.WatchUntil); err == nil && time.Now().After(until) {
				if m.Self == nil || m.Self.running(ctx) != c.AppliedCommit {
					m.Store.SetCaseStatus(c.ID, StatusWaiting, "the new fogd didn't stay up, so the self-update guard put the previous one back; its patch is still in fog's stack, so drop it or tell the mechanic what you see")
				} else {
					m.Store.SetCaseStatus(c.ID, StatusClosed, "")
					removeWorkspace(m.DataDir, c.ID)
				}
			}
			continue
		}
		if p.WatchError != 0 && m.cameBack(p.WatchError, c.AppliedCommit, c.AppliedAt) {
			m.rollBack(ctx, &c, &p)
			continue
		}
		until, err := time.Parse(time.RFC3339, c.WatchUntil)
		if err != nil || time.Now().Before(until) {
			continue
		}
		if p.WatchError != 0 {
			m.Store.ResolveErrorGroup(p.WatchError, c.AppliedCommit)
		}
		m.Store.SetCaseStatus(c.ID, StatusClosed, "")
		removeWorkspace(m.DataDir, c.ID)
		m.Store.Audit("mechanic", "maintenance.case.fixed", c.App, store.AuditDetail(map[string]any{"case": c.ID, "commit": c.AppliedCommit}))
	}
}

// cameBack reports whether the error happened again since the fix was
// deployed, on the release that carries it.
func (m *Mechanic) cameBack(groupID int64, commit, since string) bool {
	return cameBack(m.Store, groupID, commit, since)
}

func cameBack(st *store.Store, groupID int64, commit, since string) bool {
	events, err := st.ListErrorEvents(groupID, 20)
	if err != nil {
		return false
	}
	for _, ev := range events {
		if ev.ReceivedAt < since {
			continue
		}
		if ev.Release == "" || commit == "" || strings.HasPrefix(commit, ev.Release) || strings.HasPrefix(ev.Release, commit) {
			return true
		}
	}
	return false
}

func (m *Mechanic) rollBack(ctx context.Context, c *store.Case, p *Plan) {
	m.Store.SetCaseStatus(c.ID, StatusApplying, "the error came back on the new version; rolling back")
	var err error
	if m.Updates != nil {
		err = m.Updates.Rollback(ctx, c.App, p.Rollback, "mechanic")
	} else {
		err = errors.New("no update checker to roll back with")
	}
	if d := m.Engine.Builder.Downstream.Get(c.App); d != nil {
		if patches, perr := d.Patches(ctx); perr == nil {
			for _, pt := range patches {
				if pt.Case == fmt.Sprint(c.ID) {
					m.dropPatch(ctx, c.App, pt.SHA)
				}
			}
		}
	}
	msg := fmt.Sprintf("error group %d happened again on the new version, so %s went back to %.12s and the patch left its stack; tell the mechanic what you see, or close the case", p.WatchError, c.App, p.Rollback)
	if err != nil {
		msg = "the error came back on the new version and rolling back failed: " + err.Error()
	}
	m.Store.SetCaseStatus(c.ID, StatusWaiting, msg)
	m.Store.Audit("mechanic", "maintenance.plan.rolledback", c.App, store.AuditDetail(map[string]any{"case": c.ID, "to": p.Rollback}))
}

// WatchLoop runs Watch every interval until ctx ends.
func (m *Mechanic) WatchLoop(ctx context.Context, interval time.Duration) {
	loop.Every(ctx, interval, interval, m.Watch)
}

// applyToFog builds fog's stack, now holding the case's patch, and
// installs it. The case moves to watching just before fog hands over to the
// new fogd: what happens next is seen from the other side of the restart.
func (m *Mechanic) applyToFog(ctx context.Context, p *Plan, actor, patchSHA string) error {
	if m.Self == nil {
		return errors.New("fog's own source isn't available here")
	}
	var stack string
	if d := m.Engine.Builder.Downstream.Get(fogComponent); d != nil {
		stack = d.Local(ctx)
	}
	var log strings.Builder
	_, err := m.Self.buildAndInstall(ctx, false, actor, &log, func(version string) {
		until := time.Now().UTC().Add(time.Duration(p.WatchMinutes) * time.Minute).Format(time.RFC3339)
		m.Store.SetCaseApplied(p.Case, stack, until)
		m.Store.SetCaseStatus(p.Case, StatusWatching, "")
	})
	if err != nil {
		m.dropPatch(context.WithoutCancel(ctx), FogApp, patchSHA)
		return fmt.Errorf("building or installing fog failed, so the patch was taken back out: %w\n%s", err, clip(log.String(), 4<<10))
	}
	return nil
}
