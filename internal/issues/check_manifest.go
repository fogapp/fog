package issues

// Something added to or changed in an app's manifest after the app was
// installed. Importing a manifest makes an app, and a deploy fetches the
// repository again, but nothing takes what <name>.fog.yaml says next into
// the app's spec: Clerk's files volume and FILES_ROOT sat in its manifest
// for weeks while it ran without either, and later its raised memory limit
// did the same while the kernel killed its worker every minute. Config's
// Manifest section brings an app up to date; this says when there is
// something to bring.
//
// Only what the app never had is news. A value it once had, or something
// it has that the manifest doesn't name, is drift an operator may well have
// meant (apps.ManifestNews). Acknowledging the issue holds until the
// manifest adds or changes something else.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/store"
)

// manifestHistory is how many of an app's revisions are looked back through
// for what it once had: every one retention keeps.
const manifestHistory = 200

func (sc *Scanner) checkManifestNews(_ context.Context, sn *snapshot) report {
	var rep report
	for _, a := range sn.apps {
		if a.spec == nil || a.deploying {
			continue
		}
		var m *apps.Manifest
		file, fromCatalog := apps.ManifestFile(a.app.Name), false
		raw, err := []byte(nil), error(fs.ErrNotExist)
		if a.spec.Source.Type == "git" && sc.RepoFile != nil {
			raw, err = sc.RepoFile(a.app.Name, file)
		}
		switch {
		case errors.Is(err, fs.ErrNotExist):
			// No manifest in a repository, or no checkout yet: the catalog
			// entry the app was installed from is its manifest, if it has one.
			if sc.CatalogManifest != nil {
				if spec, label, ok := sc.CatalogManifest(a.app, a.spec); ok {
					m, file, fromCatalog = &apps.Manifest{Spec: *spec}, label, true
				}
			}
			if m == nil {
				// Nothing to be behind.
				rep.evaluated = append(rep.evaluated, a.app.ID)
				continue
			}
		case err != nil:
			continue
		default:
			if m, err = apps.ParseManifest(string(raw)); err != nil {
				// A manifest that doesn't parse says nothing either way;
				// what was filed from the last one that did stands.
				continue
			}
		}
		rep.evaluated = append(rep.evaluated, a.app.ID)
		if m.Name != "" && m.Name != a.app.Name {
			continue
		}
		news, err := apps.ManifestNews(*a.spec, m.Spec, nil)
		if err != nil || len(news) == 0 {
			continue
		}
		// Only now, with something to ask about, is the history read.
		history, err := sc.pastSpecs(a.app.ID)
		if err != nil {
			rep.evaluated = rep.evaluated[:len(rep.evaluated)-1]
			continue
		}
		news, _ = apps.ManifestNews(*a.spec, m.Spec, history)
		// What the install asked for is the person's answer, not something
		// the manifest has changed since: their time zone isn't the default.
		if sc.Asked != nil {
			asked := sc.Asked(a.app, a.spec)
			news = slices.DeleteFunc(news, func(c apps.ManifestChange) bool {
				return c.Section == "env" && c.What == "changed" && slices.Contains(asked, c.Item)
			})
		}
		if len(news) == 0 {
			continue
		}
		rep.findings = append(rep.findings, manifestFinding(a.app, file, fromCatalog, news))
	}
	return rep
}

// pastSpecs is an app's kept revisions, newest first. One that doesn't
// decode is passed over.
func (sc *Scanner) pastSpecs(appID int64) ([]apps.AppSpec, error) {
	revs, err := sc.Store.ListRevisionSpecs(appID, manifestHistory)
	if err != nil {
		return nil, err
	}
	out := make([]apps.AppSpec, 0, len(revs))
	for _, r := range revs {
		if s, err := apps.ParseSpec(r.Spec); err == nil {
			out = append(out, *s)
		}
	}
	return out, nil
}

func manifestFinding(app store.App, file string, fromCatalog bool, news []apps.ManifestChange) store.IssueFinding {
	var lines []string
	secrets := false
	for _, c := range news {
		line := "- " + c.Section
		if c.Item != "" {
			line += " · `" + c.Item + "`"
		}
		if c.What == "changed" {
			line += " (changed)"
		}
		lines = append(lines, line)
		secrets = secrets || (c.Section == "secrets" && c.What == "added")
	}
	title := fmt.Sprintf("%s's manifest asks for something it doesn't have", app.Name)
	if len(news) > 1 {
		title = fmt.Sprintf("%s's manifest asks for %d things it doesn't have", app.Name, len(news))
	}
	read, where := "Read from repository", fmt.Sprintf("`%s`, as fog last checked %s's repository out,", file, app.Name)
	if fromCatalog {
		read, where = "Read from catalog", fmt.Sprintf("The catalog entry %s was installed from (%s), as the catalog has it now,", app.Name, file)
	}
	fix := "On Config, under **Manifest**, choose **" + read + "**. It lists what would be added or changed and keeps everything set here — secrets, where volumes live, hostnames — then **Save & deploy**."
	if secrets {
		fix += " A new secret has no value until you set it under Secrets."
	}
	fix += " If the app is meant to go without them, acknowledge this: it comes back only when the manifest adds or changes something more."
	return store.IssueFinding{
		Kind: "manifest-additions", AppID: app.ID, AppName: app.Name, Severity: "warning",
		Title: title,
		Detail: fmt.Sprintf("%s asks for what %s has never had:\n\n%s\n\nfog doesn't take a manifest's changes on its own, so %s runs without these until they're brought in.",
			where, app.Name, strings.Join(lines, "\n"), app.Name),
		Fix:    fix,
		FixURL: "/apps/" + app.Name + "/config",
	}
}
