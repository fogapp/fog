// Package reference writes the part of an app's manual that fog knows
// better than the app (docs/docs-contract.md, "What fog derives"): how it
// runs, what it is given to run with, what fog does with the contracts it
// declares, and its API. Every page is written from the records fog acts
// on, at the moment it is read, so it can't drift from what is running.
//
// Pages here never carry a value from an app's environment: a variable is
// named, and said where it comes from, and that is all.
package reference

import (
	"fmt"
	"sort"
	"strings"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/build"
	"gitea.lan/matthew/fog/internal/manual"
	"gitea.lan/matthew/fog/internal/store"
)

// Dir is where derived pages sit in a manual. An app's own pages can't be
// there: a page the app wrote under it is replaced by fog's.
const Dir = "reference/"

// Input is everything one app's reference is written from.
type Input struct {
	App  store.App
	Spec apps.AppSpec
	// Title is what the app is called: its overview's title, or its name.
	Title string
	// Manifest is the app's fog.yaml, as deployed; empty for an image app.
	Manifest build.RepoManifest
	// URL is the app's address on the household's domain, "" for none.
	URL string
	// Connected are the connections the app has made to other apps' offers;
	// Consumers the connections others have made to its own.
	Connected []store.Integration
	Consumers []store.Integration
	// AppNames names apps by id, for the consumers.
	AppNames map[int64]string
	// Declared is what the app offers and wants (fog-integration/1).
	Declared *apps.Declared
	// LastBackup is its newest backup, nil for none.
	LastBackup *store.Backup
	// OpenAPI is the API document its fog.yaml names, nil for none.
	OpenAPI []byte
	// Errors are its error codes, from the errors.yaml its fog.yaml names.
	Errors []manual.ErrorCode
}

// signinOf is the sign-in the app declares: in its fog.yaml, or, for an
// image app, in its spec.
func signinOf(in Input) (contract string, roles []string, defaults map[string]string, visitor, scim string) {
	m := in.Manifest.Signin
	if strings.TrimSpace(m.Contract) == "" && in.Spec.Signin != nil {
		m = *in.Spec.Signin
	}
	if m.Visitors != nil {
		visitor = m.Visitors.Role
	}
	return strings.TrimSpace(m.Contract), m.Roles, m.Default, visitor, m.SCIM
}

// Pages are the app's derived pages: what an operator needs to run it and
// mend it, and its API for everyone.
func Pages(in Input) []manual.Page {
	pages := []manual.Page{running(in), environment(in), contracts(in)}
	if len(in.OpenAPI) > 0 {
		if pg, ok := apiPage(in); ok {
			pages = append(pages, pg)
		}
	}
	if len(in.Errors) > 0 {
		pages = append(pages, errorsPage(in))
	}
	return pages
}

// errorsPage is what each of the app's codes means, a section a code, so
// a code is found by searching for it and read by its anchor: what fog
// explain, the Inbox and an agent all read.
func errorsPage(in Input) manual.Page {
	name := in.Title
	var b strings.Builder
	fmt.Fprintf(&b, "What %s's codes mean: in an issue it reports in the Inbox (its id starts with the code), in its log, or in what it says. Each says what to do, on its troubleshooting page.\n", name)
	for _, e := range in.Errors {
		fmt.Fprintf(&b, "\n## %s\n\n**%s**\n", e.Code, strings.TrimSpace(e.Title))
		if x := strings.TrimSpace(e.Explanation); x != "" {
			b.WriteString("\n" + x + "\n")
		}
		if e.Doc != "" {
			page, anchor, _ := strings.Cut(e.Doc, "#")
			target := "../" + strings.TrimSuffix(page, ".md") + ".md"
			if anchor != "" {
				target += "#" + anchor
			}
			fmt.Fprintf(&b, "\n[What to do](%s)\n", target)
		}
	}
	return manual.Page{
		Path:     Dir + "errors",
		Title:    "Error codes",
		Summary:  fmt.Sprintf("What each of %s's error codes means, and where the fix is.", name),
		Audience: "member",
		Body:     b.String(),
	}
}

// link is a link to one of fog's own pages, in the form every door
// resolves (docs/docs-contract.md: "Linking to fog's pages").
func link(page, anchor string) string {
	l := "fog-docs:fog/" + page
	if anchor != "" {
		l += "#" + anchor
	}
	return l
}

func short(commit string) string {
	if len(commit) > 12 {
		return commit[:12]
	}
	return commit
}

func code(s string) string {
	return "`" + strings.ReplaceAll(s, "`", "'") + "`"
}

func cell(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "|", "\\|")), " ")
}

func running(in Input) manual.Page {
	var b strings.Builder
	spec := in.Spec
	name := in.Title

	switch spec.Source.Type {
	case "git":
		branch := spec.Source.Branch
		if branch == "" {
			branch = "main"
		}
		fmt.Fprintf(&b, "Fog builds %s from %s, branch %s", name, code(spec.Source.Repo), code(branch))
		if in.App.DeployedCommit != "" {
			fmt.Fprintf(&b, ", and runs commit %s", code(short(in.App.DeployedCommit)))
		}
		b.WriteString(".\n")
	default:
		fmt.Fprintf(&b, "Fog runs %s from the image %s.\n", name, code(spec.Source.Image))
	}

	b.WriteString("\n## Where it's reached\n\n")
	if len(spec.Routes) == 0 {
		fmt.Fprintf(&b, "%s has no address: nothing outside the server reaches it, and other apps reach it on fog's network as %s.\n", name, code(in.App.Name))
	} else {
		for i, rt := range spec.Routes {
			host := ""
			if in.URL != "" && i == 0 {
				host = in.URL
			} else if rt.Host != "" {
				host = "https://" + rt.Host
			}
			var how []string
			if rt.Auth {
				how = append(how, "behind fog's sign-in gate")
			}
			if rt.LanOnly {
				how = append(how, "on the home network only")
			}
			line := fmt.Sprintf("- %s, to port %d", orWord(host, "the household's domain, once one is set"), rt.Port)
			if len(how) > 0 {
				line += ", " + strings.Join(how, ", ")
			}
			b.WriteString(line + "\n")
		}
		if c, _, _, _, _ := signinOf(in); c != "" {
			fmt.Fprintf(&b, "\nPeople sign in to %s with fog ([household sign-in](%s)).\n", name, link("signin-contract", ""))
		}
	}
	for _, p := range spec.Ports {
		proto := p.Protocol
		if proto == "" {
			proto = "tcp"
		}
		host := p.HostPort
		if host == 0 {
			host = p.Port
		}
		fmt.Fprintf(&b, "- The server's port %d/%s, to its port %d\n", host, proto, p.Port)
	}

	b.WriteString("\n## What runs\n\n| Process | Command |\n|---|---|\n")
	web := "the image's own"
	if len(spec.Command) > 0 {
		web = code(strings.Join(spec.Command, " "))
	}
	fmt.Fprintf(&b, "| %s | %s |\n", in.App.Name, web)
	for _, p := range spec.Processes {
		fmt.Fprintf(&b, "| %s | %s |\n", cell(p.Name), code(strings.Join(p.Command, " ")))
	}
	for _, a := range spec.Aux {
		fmt.Fprintf(&b, "| %s | the image %s |\n", cell(a.Name), code(a.Image))
	}
	if len(spec.Release) > 0 {
		fmt.Fprintf(&b, "\nBefore each deploy, fog runs %s once, and the deploy stops if it fails.\n", code(strings.Join(spec.Release, " ")))
	}
	if spec.DeployStrategy == "swap" {
		b.WriteString("\nA deploy starts the new version beside the old one and moves traffic to it once it's healthy, so the two overlap for a moment.\n")
	} else {
		b.WriteString("\nA deploy stops the old version, then starts the new one.\n")
	}
	if spec.Health != nil && spec.Health.Path != "" {
		fmt.Fprintf(&b, "Fog checks %s is healthy by asking for %s.\n", name, code(spec.Health.Path))
	}
	switch spec.UpdatePolicy {
	case "auto":
		b.WriteString("New versions are deployed as soon as fog sees them.\n")
	case "notify":
		b.WriteString("Fog says when there is a new version, and waits to be asked to deploy it.\n")
	default:
		b.WriteString("Fog deploys a new version only when asked.\n")
	}

	if len(spec.Volumes) > 0 {
		b.WriteString("\n## Where its data lives\n\n| Folder | Inside the app | What it is |\n|---|---|---|\n")
		for _, v := range spec.Volumes {
			what := "its own, on the server"
			switch {
			case v.Files != "":
				what = "Drive: " + code(v.Files)
			case v.Host != "":
				what = "the server's " + code(v.Host)
			case v.Follows != "":
				what = "the same folder as " + code(v.Follows)
			}
			if v.ReadOnly {
				what += ", read-only"
			}
			fmt.Fprintf(&b, "| %s | %s | %s |\n", cell(v.Name), code(v.Mount), what)
		}
	}

	if spec.Needs != nil && spec.Needs.Postgres != nil {
		pg := spec.Needs.Postgres
		b.WriteString("\n## Database\n\n")
		fmt.Fprintf(&b, "%s keeps its data in fog's shared Postgres", name)
		if len(pg.Databases) > 0 {
			names := make([]string, len(pg.Databases))
			for i, d := range pg.Databases {
				names[i] = code(d)
			}
			fmt.Fprintf(&b, ", in %s", strings.Join(names, ", "))
		}
		b.WriteString(". Fog makes the databases and their role before the first deploy, and hands the connection over in the environment.")
		if len(pg.Extensions) > 0 {
			fmt.Fprintf(&b, " Extensions: %s.", strings.Join(pg.Extensions, ", "))
		}
		b.WriteString("\n")
	}

	b.WriteString("\n## Backups\n\n")
	bk := spec.Backup
	switch {
	case bk == nil || !bk.Enabled:
		fmt.Fprintf(&b, "Fog doesn't back %s up.\n", name)
	case bk.Mode == "delegated":
		fmt.Fprintf(&b, "%s makes its own backup when fog asks, and fog keeps, checks and restores it ([delegated backups](%s)).", name, link("backup-contract", ""))
	default:
		fmt.Fprintf(&b, "Fog backs up %s's own folders.", name)
	}
	if bk != nil && bk.Enabled {
		if bk.HourUTC != nil {
			fmt.Fprintf(&b, " Every night at %02d:00 UTC.", *bk.HourUTC)
		} else {
			b.WriteString(" Every night.")
		}
		if bk.BeforeUpdate == nil || *bk.BeforeUpdate {
			b.WriteString(" Also before each update.")
		}
		b.WriteString("\n")
		if in.LastBackup != nil {
			fmt.Fprintf(&b, "\nThe newest backup was made at %s", in.LastBackup.CreatedAt)
			if in.LastBackup.VerifiedAt != "" {
				fmt.Fprintf(&b, " and checked at %s", in.LastBackup.VerifiedAt)
			}
			b.WriteString(".\n")
		} else {
			b.WriteString("\nThere is no backup yet.\n")
		}
	}

	return manual.Page{
		Path:     Dir + "running",
		Title:    "Running " + name,
		Summary:  fmt.Sprintf("How fog runs %s: its address, processes, folders, database, deploys and backups, as they are now.", name),
		Audience: "operator",
		Body:     b.String(),
	}
}

func orWord(s, otherwise string) string {
	if s == "" {
		return otherwise
	}
	return s
}

// envVar is one variable and where it comes from.
type envVar struct{ name, from string }

func environment(in Input) manual.Page {
	name := in.Title
	var vars []envVar
	seen := map[string]bool{}
	add := func(n, from string) {
		if n == "" || seen[n] {
			return
		}
		seen[n] = true
		vars = append(vars, envVar{n, from})
	}

	add("FOG_API_TOKEN", "Fog. "+name+"'s own key: what it calls fog's app API with, and what fog's calls to it carry")
	add("FOG_API_URL", "Fog. Where "+name+" reaches fog's app API")
	add("FLARE_DSN", "Fog. Where "+name+" reports its errors: they show in its Errors tab and the Inbox")
	if c, _, _, _, scim := signinOf(in); c != "" {
		su := "Fog, for [household sign-in](" + link("signin-contract", "") + ")"
		add("OIDC_ISSUER", su+": fog's address as a sign-in provider")
		add("OIDC_CLIENT_ID", su+": "+name+"'s name there")
		add("OIDC_CLIENT_SECRET", su+": "+name+"'s secret there")
		if scim != "" {
			add("SCIM_TOKEN", su+": what fog's updates about people carry")
		}
	}
	if in.Spec.Needs != nil && in.Spec.Needs.Postgres != nil {
		keys := make([]string, 0, len(in.Spec.Needs.Postgres.Inject))
		for k := range in.Spec.Needs.Postgres.Inject {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			add(k, "Fog, for its database: the connection's "+in.Spec.Needs.Postgres.Inject[k])
		}
	}
	for _, c := range in.Connected {
		if c.State != store.IntegrationConnected {
			continue
		}
		from := fmt.Sprintf("Connecting %s › %s", c.Provider, c.Offer)
		for _, n := range c.Env {
			add(n, from)
		}
		for _, n := range c.Secrets {
			add(n, from+", a credential "+c.Provider+" made for "+name+" alone")
		}
	}
	for _, n := range in.Spec.Secrets {
		add(n, "A secret in "+name+"'s spec, kept in fog's vault")
	}
	keys := make([]string, 0, len(in.Spec.Env))
	for k := range in.Spec.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		add(k, "Set in "+name+"'s spec")
	}

	var b strings.Builder
	fmt.Fprintf(&b, "What %s is given to run with, and where each comes from. Values are never shown here: an operator sees the spec's own on %s's page in fog, and fog keeps the rest.\n\n", name, name)
	b.WriteString("| Variable | From |\n|---|---|\n")
	for _, v := range vars {
		fmt.Fprintf(&b, "| %s | %s |\n", code(v.name), cell(v.from))
	}
	b.WriteString("\nWhat " + name + " is configured with inside the app, in its own settings, isn't here.\n")
	return manual.Page{
		Path:     Dir + "environment",
		Title:    "Environment",
		Summary:  fmt.Sprintf("Every variable %s is given: what fog injects, what connections and sign-in set, and what its spec sets. Never the values.", name),
		Audience: "operator",
		Body:     b.String(),
	}
}

// contractLine says, for each contract fog knows, what fog does with an
// app that declares it.
var contractLine = map[string]struct{ page, text string }{
	"fog-files/1":            {"files-contract", "Fog tells %s when a folder it mounts from Drive changes, so it can look again."},
	"fog-connect/1":          {"connect-contract", "Fog may connect %s to the same app in a paired household."},
	build.IssuesContract:     {"issues-contract", "Fog asks %s what is wrong with it every two minutes, and files what it says in the Inbox."},
	build.WidgetsContract:    {"widgets-contract", "%s offers widgets for start pages, and answers searches from them."},
	build.ShellContract:      {"shell-contract", "%s has a place in fog's own pages: an entry, a count, an action on a person."},
	build.ExtensionsContract: {"maintenance", "%s takes local additions from a directory of its repo that upstream leaves empty."},
	build.DocsContract:       {"docs-contract", "%s has a manual, which these pages are part of."},
	"fog-backup/1":           {"backup-contract", "%s makes its own backups when fog asks."},
	"fog-backup/2":           {"backup-contract", "%s makes its own backups when fog asks."},
}

func contracts(in Input) manual.Page {
	name := in.Title
	m := in.Manifest
	var b strings.Builder
	fmt.Fprintf(&b, "What fog does for %s, contract by contract, from what %s declares and what is connected now.\n", name, name)

	if contract, roles, defaults, visitor, _ := signinOf(in); contract != "" {
		fmt.Fprintf(&b, "\n## Sign-in\n\nPeople sign in to %s with fog: fog is its sign-in provider ([%s](%s)), and %s's Sign-in tab in fog says who may.", name, contract, link("signin-contract", ""), name)
		if len(roles) > 0 {
			fmt.Fprintf(&b, " Its roles are %s.", strings.Join(roles, ", "))
		}
		if len(defaults) > 0 {
			keys := make([]string, 0, len(defaults))
			for k := range defaults {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			var parts []string
			for _, k := range keys {
				parts = append(parts, fmt.Sprintf("a fog %s is its %s", k, defaults[k]))
			}
			fmt.Fprintf(&b, " Unless the Sign-in tab says otherwise, %s.", strings.Join(parts, " and "))
		}
		if visitor != "" {
			fmt.Fprintf(&b, " People from a paired household may visit, as %s.", visitor)
		}
		b.WriteString("\n")
	}

	var others []string
	for _, c := range m.Contracts() {
		if line, ok := contractLine[c]; ok {
			others = append(others, fmt.Sprintf("- **%s**: %s ([more](%s))", c, fmt.Sprintf(line.text, name), link(line.page, "")))
		}
	}
	if bk := in.Spec.Backup; bk != nil && bk.Enabled && bk.Mode == "delegated" {
		others = append(others, fmt.Sprintf("- **fog-backup/2**: %s makes its own backups when fog asks. ([more](%s))", name, link("backup-contract", "")))
	}
	if len(others) > 0 {
		b.WriteString("\n## Contracts\n\n" + strings.Join(dedupe(others), "\n") + "\n")
	}

	writeIntegrations(&b, in)

	if unknown := m.UnknownContracts(); len(unknown) > 0 {
		fmt.Fprintf(&b, "\n## Not understood\n\n%s declares %s, which this fog doesn't know, so it gets nothing for it.\n", name, strings.Join(unknown, ", "))
	}

	return manual.Page{
		Path:     Dir + "fog",
		Title:    "How fog runs " + name,
		Summary:  fmt.Sprintf("What fog does for %s, contract by contract: sign-in, backups, files, issues, and which apps it is connected to now.", name),
		Audience: "operator",
		Body:     b.String(),
	}
}

func dedupe(lines []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, l := range lines {
		key := strings.SplitN(l, ":", 2)[0]
		if !seen[key] {
			seen[key] = true
			out = append(out, l)
		}
	}
	return out
}

func writeIntegrations(b *strings.Builder, in Input) {
	name := in.Title
	d := in.Declared
	if d == nil {
		d = &apps.Declared{}
	}
	var offers []apps.Offer
	if c := apps.EffectiveConnection(&in.Spec, d); c != nil {
		offers = c.Offers
	}
	wants := apps.EffectiveWants(&in.Spec, d)
	if len(offers) == 0 && len(wants) == 0 && len(in.Connected) == 0 {
		return
	}
	fmt.Fprintf(b, "\n## Integrations\n\nApps connect to each other on their Integrations tab in fog, and fog hands each a credential of its own ([connecting apps](%s)).\n", link("integrations-contract", ""))

	if len(wants) > 0 || len(in.Connected) > 0 {
		fmt.Fprintf(b, "\n### What %s uses\n\n| Offer | Now |\n|---|---|\n", name)
		listed := map[string]bool{}
		for _, w := range wants {
			if w.Offer == "" {
				// A want of an app, not an offer: it reaches the app on
				// fog's network, with no credential of its own to connect.
				fmt.Fprintf(b, "| %s | Reached on fog's network |\n", cell(w.App))
				continue
			}
			listed[w.Offer] = true
			fmt.Fprintf(b, "| %s | %s |\n", cell(w.Offer), connectedWord(in.Connected, w.Offer))
		}
		for _, c := range in.Connected {
			key := c.Provider + "/" + c.Offer
			if !listed[key] {
				listed[key] = true
				fmt.Fprintf(b, "| %s | %s |\n", cell(key), connectedWord(in.Connected, key))
			}
		}
	}
	if len(offers) > 0 {
		fmt.Fprintf(b, "\n### What %s offers\n\n", name)
		for _, o := range offers {
			title := o.Title
			if title == "" {
				title = o.ID
			}
			fmt.Fprintf(b, "- **%s** (%s): %s", cell(title), code(in.App.Name+"/"+o.ID), strings.TrimSpace(o.Blurb))
			var who []string
			for _, c := range in.Consumers {
				if c.Offer == o.ID && c.State == store.IntegrationConnected {
					who = append(who, appOf(in.AppNames, c))
				}
			}
			if len(who) > 0 {
				sort.Strings(who)
				fmt.Fprintf(b, " Connected now: %s.", strings.Join(who, ", "))
			} else {
				b.WriteString(" Nothing is connected to it.")
			}
			b.WriteString("\n")
		}
	}
}

// appOf names the app a connection belongs to.
func appOf(names map[int64]string, c store.Integration) string {
	if n := names[c.AppID]; n != "" {
		return n
	}
	return fmt.Sprintf("app %d", c.AppID)
}

func connectedWord(list []store.Integration, key string) string {
	for _, c := range list {
		if c.Provider+"/"+c.Offer == key {
			if c.State == store.IntegrationConnected {
				return "Connected"
			}
			return "Waiting for approval"
		}
	}
	return "Not connected"
}
