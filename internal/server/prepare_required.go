package server

// Preparing an app another one requires (apps.AppSpec.Requires). fog
// connects an app to what it requires from its first deploy, and
// GET /app/v1/connections says where that is — if the required app's spec
// has a `connection`. One installed before its catalog entry declared one
// has none: Spot was installed beside a SearXNG two days older than the
// line saying where SearXNG answers, and searched nothing.
//
// So when an app that requires another is installed or saved, the required
// app is given its catalog entry's `connection`, as a revision of its own.
// Only that: the rest of what the entry has come to say stays the
// operator's to bring in (Config › Manifest). Nothing is deployed — fog
// reads a connection from the newest spec, and no container changes.

import (
	"context"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/store"
)

// owedConnection is the connection name's catalog entry declares and name,
// as installed, lacks. Nil when the app isn't installed, has a connection,
// or answers to no entry that declares one.
func (s *Server) owedConnection(name string) (*store.App, *apps.AppSpec, *apps.Connection) {
	app, err := s.store.AppByName(name)
	if err != nil {
		return nil, nil, nil
	}
	_, spec, err := apps.SpecAt(s.store, app.ID, 0)
	if err != nil || spec == nil || spec.Connection != nil {
		return nil, nil, nil
	}
	origin, err := s.store.AppOrigin(app.ID)
	if err != nil {
		origin = nil
	}
	entry, _, ok := s.entryFor(app, spec, origin)
	if !ok || entry.Spec.Connection == nil {
		return nil, nil, nil
	}
	conn := *entry.Spec.Connection
	return app, spec, &conn
}

// prepares names the installed apps installing spec would prepare: the
// ones it requires that lack the connection their catalog entry declares.
func (s *Server) prepares(spec *apps.AppSpec) []string {
	var out []string
	for _, r := range spec.Requires {
		if app, _, _ := s.owedConnection(r); app != nil {
			out = append(out, r)
		}
	}
	return out
}

// prepareRequired gives every installed app spec requires the connection
// its catalog entry declares, where it has none, and wires the apps that
// use it to what it now shares. Answers the apps it prepared. `by` is the
// app that requires them, for the revision's comment.
func (s *Server) prepareRequired(ctx context.Context, by string, spec *apps.AppSpec, actor string) []string {
	var prepared []string
	for _, r := range spec.Requires {
		app, provider, conn := s.owedConnection(r)
		if app == nil {
			continue
		}
		provider.Connection = conn
		if err := s.engine.UpdateSpec(ctx, r, provider, nil, "prepared for "+by+": the connection its catalog entry declares", actor); err != nil {
			s.log.Warn("prepare required app", "app", r, "for", by, "err", err)
			continue
		}
		s.auditAs(actor, "app.prepared", r, map[string]any{"for": by})
		s.wireConsumersOf(ctx, r, actor)
		prepared = append(prepared, r)
	}
	return prepared
}

// prepareRequiredOf is prepareRequired for an installed app as it stands.
// One held for review prepares nothing: nobody has agreed to it yet.
func (s *Server) prepareRequiredOf(ctx context.Context, name, actor string) {
	app, err := s.store.AppByName(name)
	if err != nil {
		return
	}
	if held, _ := s.store.HeldApps(); held[name] {
		return
	}
	_, spec, err := apps.SpecAt(s.store, app.ID, 0)
	if err != nil || spec == nil || len(spec.Requires) == 0 {
		return
	}
	s.prepareRequired(ctx, name, spec, actor)
}
