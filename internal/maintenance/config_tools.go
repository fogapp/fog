package maintenance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/store"
)

// configTools let the mechanic read any app's configuration, try a change
// out, and propose it. None of them changes anything: what reaches an app is
// a plan the operator approves, applied on probation (config.go).
func (m *Mechanic) configTools(c *store.Case, proposed *string) []tool {
	changesSchema := map[string]any{"type": "array", "description": "one entry per app changed",
		"items": map[string]any{"type": "object", "required": []string{"app", "patch"},
			"properties": map[string]any{
				"app":   str("the app whose spec changes"),
				"patch": map[string]any{"type": "object", "description": "a JSON merge patch (RFC 7396) of the app's spec, as config_get shows it: keys to set, null to remove; an array is replaced whole"},
			}}}
	expectSchema := map[string]any{"type": "array", "description": "what will be true once the change works, which fog checks at the end of probation; a change whose expectations don't hold is put back",
		"items": map[string]any{"type": "object", "properties": map[string]any{
			"issueGone": str("the kind of an open issue that clears (with app)"),
			"app":       str("the app the issue is on"),
			"wire":      str("\"consumer → provider\": the consumer reaches the provider"),
			"healthy":   str("an app that is up and passing its health check"),
		}}}
	decodeProposal := func(in json.RawMessage) (ConfigProposal, error) {
		var p ConfigProposal
		if err := json.Unmarshal(in, &p); err != nil {
			return p, fmt.Errorf("the tool's input didn't parse: %w", err)
		}
		return p, nil
	}
	return []tool{
		{name: "config_get",
			description: "Read an app's configuration as fog holds it: its newest spec (secret names only, never values), the revision number, whether it is deployed and running, and the wires to and from it. Any app, not only the case's.",
			properties:  map[string]any{"app": str("the app")}, required: []string{"app"},
			run: func(ctx context.Context, in json.RawMessage) (string, error) {
				var p struct{ App string }
				if err := json.Unmarshal(in, &p); err != nil {
					return "", err
				}
				return m.configGet(p.App)
			}},
		{name: "config_check",
			description: "Try a config change without making it: fog applies the merge patches to copies of the specs, runs every check the spec editor's save runs, and answers each field that would change, whether the app needs a deploy for it, whether it changes what the app may reach or run, the wires between apps it opens or closes, and the apps probation would watch. Use it until the change does exactly what you mean, then propose_config.",
			properties:  map[string]any{"changes": changesSchema, "expect": expectSchema},
			required:    []string{"changes"},
			run: func(ctx context.Context, in json.RawMessage) (string, error) {
				p, err := decodeProposal(in)
				if err != nil {
					return "", err
				}
				p.Summary = "check"
				pv, err := m.PreviewConfig(ctx, p)
				if err != nil {
					return "", err
				}
				return previewText(pv), nil
			}},
		{name: "propose_config",
			description: "Finish: propose a change to one or more apps' configuration, for the operator to review as a plan. Approved, fog applies it one app at a time and puts it on probation: if an app it can touch goes down or unhealthy, or a new critical issue appears, fog puts every app back by itself; at the end it keeps the change only if your expectations hold. Name at least one expectation that is false now and that the change makes true (an issue it clears, a wire it opens, an app it brings up). Proposing replaces any earlier proposal, patch or config.",
			properties: map[string]any{
				"summary": str("one line, imperative: what the change does"),
				"reason":  str("what was wrong, why this fixes it, and what it costs (what the change lets an app reach or do that it couldn't)"),
				"changes": changesSchema, "expect": expectSchema},
			required: []string{"summary", "reason", "changes", "expect"},
			run: func(ctx context.Context, in json.RawMessage) (string, error) {
				p, err := decodeProposal(in)
				if err != nil {
					return "", err
				}
				if len(p.Expect) == 0 {
					return "", errors.New("name at least one expectation fog can check, so probation can tell the change worked")
				}
				pv, err := m.PreviewConfig(ctx, p)
				if err != nil {
					return "", err
				}
				raw, _ := json.Marshal(p)
				if err := m.Store.SetCaseConfigProposal(c.ID, string(raw)); err != nil {
					return "", err
				}
				m.Store.SetCaseProbation(c.ID, "")
				*proposed = "config"
				return "proposed; the operator will review it as a plan.\n" + previewText(pv), nil
			}},
	}
}

// configGet is config_get's answer.
func (m *Mechanic) configGet(name string) (string, error) {
	app, err := m.Store.AppByName(name)
	if err != nil {
		return "", fmt.Errorf("there is no app %q", name)
	}
	rev, spec, err := apps.SpecAt(m.Store, app.ID, 0)
	if err != nil {
		return "", err
	}
	out := map[string]any{"app": name, "revision": rev.Rev, "deployedRevision": app.CurrentRev,
		"desiredState": app.DesiredState, "spec": spec}
	if wires, refused, err := apps.PlanWiresWith(m.Store, nil); err == nil {
		var from, to, ref []string
		for _, w := range wires {
			if w.Consumer == name {
				from = append(from, wireString(w))
			}
			if w.Provider == name {
				to = append(to, wireString(w))
			}
		}
		for _, r := range refused {
			if strings.HasPrefix(r, name+" → ") || strings.HasSuffix(r, " → "+name) {
				ref = append(ref, r)
			}
		}
		out["reaches"], out["reachedBy"], out["refusedWires"] = from, to, ref
	}
	b, _ := json.MarshalIndent(out, "", " ")
	return string(b), nil
}

// previewText is a preview as the mechanic reads it.
func previewText(pv *ConfigPreview) string {
	var b strings.Builder
	for _, s := range pv.Steps {
		fmt.Fprintf(&b, "%s, from revision %d:\n", s.App, s.FromRev)
		for _, f := range s.Fields {
			fmt.Fprintf(&b, "  %s: %s → %s\n", f.Path, orNone(f.Before), orNone(f.After))
		}
		switch {
		case s.Redeploy:
			fmt.Fprintf(&b, "  takes effect when fog deploys it again, at the version it runs now\n")
		default:
			fmt.Fprintf(&b, "  takes effect without a deploy\n")
		}
		if s.Access {
			b.WriteString("  changes what the app runs, binds, publishes, reaches or is allowed: the operator will see this as an access change\n")
		}
	}
	list := func(label string, xs []string) {
		if len(xs) > 0 {
			fmt.Fprintf(&b, "%s: %s\n", label, strings.Join(xs, ", "))
		}
	}
	list("Wires opened", pv.WiresAdded)
	list("Wires closed", pv.WiresRemoved)
	list("Sealed wires no longer refused", pv.RefusedCleared)
	list("Sealed wires newly refused", pv.RefusedAdded)
	list("Probation watches", pv.Watch)
	for _, x := range pv.Expect {
		fmt.Fprintf(&b, "Expects: %s\n", x)
	}
	return b.String()
}
