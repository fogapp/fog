package maintenance

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/downstream"
	"gitea.lan/matthew/fog/internal/store"
)

// NoticeRestackConflict is the Inbox notice a restack that stopped on a
// conflict raises; the next one that goes through dismisses it.
const NoticeRestackConflict = "restack-conflict"

// ErrRestackConflict is an update refused because a local patch doesn't
// apply to the new upstream commit. Nothing changed: the app keeps running
// what it ran.
var ErrRestackConflict = errors.New("a local patch conflicts with the new upstream version")

// Restack fetches upstream and replays the app's patches onto its branch
// head. It returns nil, nil for an app with no patches (an update needs no
// restack) or one already on the head. With apply false it only says what
// would happen. A conflict with apply set raises the Inbox notice and
// returns ErrRestackConflict beside the result that names it.
func Restack(ctx context.Context, e *apps.Engine, app *store.App, spec *apps.AppSpec, actor string, apply bool) (*downstream.RestackResult, error) {
	if spec.Source.Type != "git" {
		return nil, nil
	}
	b := e.Builder
	if d := b.Downstream.Get(app.Name); d == nil || !d.Patched(ctx) {
		return nil, nil
	}
	key, err := e.DeployKey(app.ID)
	if err != nil {
		return nil, fmt.Errorf("deploy key unavailable: %w", err)
	}
	branch := spec.Source.BranchOrDefault()
	if err := b.RefreshUpstream(ctx, app.Name, spec.Source.Repo, branch, key); err != nil {
		return nil, err
	}
	defer b.Downstream.Lock(app.Name)()
	d := b.Downstream.Get(app.Name)
	if d == nil || !d.Patched(ctx) {
		return nil, nil
	}
	onto := d.Upstream(ctx, branch)
	if onto == "" {
		return nil, fmt.Errorf("upstream has no branch %s", branch)
	}
	if onto == d.Base(ctx) {
		return nil, nil
	}
	res, err := d.Restack(ctx, onto, apply)
	if err != nil || !apply {
		return &res, err
	}
	if res.Conflict != nil {
		e.Store.CreateNotice(NoticeRestackConflict, app.Name,
			app.Name+"'s local patches don't apply to the new version",
			fmt.Sprintf("“%s” conflicts with upstream %.12s in %s. %s keeps running what it ran; open Maintenance to drop or rework the patch, then update again.",
				res.Conflict.Subject, onto, strings.Join(res.Conflict.Files, ", "), app.Name))
		e.Store.Audit(actor, "maintenance.restack.conflict", app.Name, store.AuditDetail(map[string]any{
			"onto": onto, "patch": res.Conflict.SHA, "files": res.Conflict.Files}))
		return &res, ErrRestackConflict
	}
	e.Store.DismissNoticeByKind(NoticeRestackConflict, app.Name)
	upstreamed := []string{}
	for _, p := range res.Upstreamed {
		upstreamed = append(upstreamed, p.Subject)
	}
	e.Store.Audit(actor, "maintenance.restack", app.Name, store.AuditDetail(map[string]any{
		"from": res.From, "onto": onto, "kept": len(res.Kept), "upstreamed": upstreamed}))
	return &res, nil
}
