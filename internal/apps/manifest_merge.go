package apps

import (
	"encoding/json"
	"fmt"
	"slices"

	"gopkg.in/yaml.v3"
)

// ManifestChange is one line of what bringing an app up to date with its
// manifest would do: a section of the spec, the item in it (an env name, a
// volume's name) when there is one, and what happens to it.
type ManifestChange struct {
	Section string `json:"section"`
	Item    string `json:"item,omitempty"`
	// What: "added", "changed", "kept" — something the app has that the
	// manifest doesn't name, left as it is — or "removed", which only an
	// apply does (ApplyManifest): the last manifest applied named it and
	// this one doesn't.
	What string `json:"what" ts:"\"added\" | \"changed\" | \"kept\" | \"removed\""`
}

// MergeManifest lays a manifest's spec over an app's current one: what the
// manifest says wins, and what fog or its operator added since the app was
// imported stays. An app's manifest describes its shape — env, volumes,
// processes, health, what it needs — but not what was decided here: secrets
// connecting an integration added, where a volume was placed in Drive, the
// apps it may reach, a route's hostname, the backup hour. So:
//
//   - env, build args, secrets, uses, reach, dependencies and requires are unions,
//     the manifest's values first;
//   - the folder the app is filed in stays once it has one;
//   - a volume or a route the manifest names keeps its placement (Drive
//     folder, host path, followed volume) or its hostname when the manifest
//     gives none, and one it doesn't name stays;
//   - the backup hour and "snapshot before update" stay unless the manifest
//     sets them;
//   - any other field the manifest leaves empty keeps its current value;
//   - acknowledgements (host access, raw sockets) are never the manifest's:
//     only the operator's save makes one, so they are the current spec's.
//
// Nothing is removed. What the manifest no longer names is reported as
// "kept", for the operator to remove by hand if they mean to. A manifest for
// the other kind of source is refused.
func MergeManifest(current, manifest AppSpec) (AppSpec, []ManifestChange, error) {
	if manifest.Source.Type != "" && current.Source.Type != "" && manifest.Source.Type != current.Source.Type {
		return AppSpec{}, nil, fmt.Errorf("the manifest is for an app built from %s, and this one is built from %s",
			sourceWords(manifest.Source.Type), sourceWords(current.Source.Type))
	}
	out := manifest

	out.Source = current.Source
	if manifest.Source.Type != "" {
		out.Source.Type = manifest.Source.Type
	}
	out.Source.Image = pick(manifest.Source.Image, current.Source.Image)
	out.Source.Repo = pick(manifest.Source.Repo, current.Source.Repo)
	out.Source.Branch = pick(manifest.Source.Branch, current.Source.Branch)
	out.Source.Dockerfile = pick(manifest.Source.Dockerfile, current.Source.Dockerfile)
	out.Source.BuildArgs = unionMap(manifest.Source.BuildArgs, current.Source.BuildArgs)

	out.Env = unionMap(manifest.Env, current.Env)
	out.Secrets = unionList(manifest.Secrets, current.Secrets)
	out.Uses = unionList(manifest.Uses, current.Uses)
	out.Reach = unionList(manifest.Reach, current.Reach)
	out.Dependencies = unionList(manifest.Dependencies, current.Dependencies)
	out.Requires = unionList(manifest.Requires, current.Requires)
	// A folder is prescribed, not imposed: one chosen here stays.
	out.Folder = pick(current.Folder, manifest.Folder)

	out.Volumes = mergeVolumes(manifest.Volumes, current.Volumes)
	out.Routes = mergeRoutes(manifest.Routes, current.Routes)

	out.Backup = manifest.Backup
	if out.Backup == nil {
		out.Backup = current.Backup
	} else if current.Backup != nil {
		b := *out.Backup
		if b.HourUTC == nil {
			b.HourUTC = current.Backup.HourUTC
		}
		if b.BeforeUpdate == nil {
			b.BeforeUpdate = current.Backup.BeforeUpdate
		}
		out.Backup = &b
	}

	out.DeployStrategy = pick(manifest.DeployStrategy, current.DeployStrategy)
	out.UpdatePolicy = pick(manifest.UpdatePolicy, current.UpdatePolicy)
	out.Notes = pick(manifest.Notes, current.Notes)
	out.MemoryLimit = pick(manifest.MemoryLimit, current.MemoryLimit)
	out.Network = pick(manifest.Network, current.Network)
	out.SealedPeer = manifest.SealedPeer || current.SealedPeer
	if out.Health == nil {
		out.Health = current.Health
	}
	if out.Needs == nil {
		out.Needs = current.Needs
	}
	if out.Connection == nil {
		out.Connection = current.Connection
	}
	if out.Signin == nil {
		out.Signin = current.Signin
	}
	out.Command = orList(manifest.Command, current.Command)
	out.Release = orList(manifest.Release, current.Release)
	out.Processes = orList(manifest.Processes, current.Processes)
	out.Aux = orList(manifest.Aux, current.Aux)
	out.Files = orList(manifest.Files, current.Files)
	out.Ports = orList(manifest.Ports, current.Ports)
	out.Wants = orList(manifest.Wants, current.Wants)

	out.AcknowledgeHostAccess = current.AcknowledgeHostAccess
	out.AcknowledgeRawSockets = current.AcknowledgeRawSockets
	out.AcknowledgeLanAccess = current.AcknowledgeLanAccess
	out.AcknowledgeDevices = current.AcknowledgeDevices
	out.PagesLeaveHouse = current.PagesLeaveHouse

	return out, manifestChanges(current, manifest, out), nil
}

func sourceWords(t string) string {
	if t == "git" {
		return "a repository"
	}
	return "an image"
}

func pick(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func orList[T any](a, b []T) []T {
	if len(a) > 0 {
		return a
	}
	return b
}

func unionMap(over, under map[string]string) map[string]string {
	if len(over) == 0 && len(under) == 0 {
		return nil
	}
	out := make(map[string]string, len(over)+len(under))
	for k, v := range under {
		out[k] = v
	}
	for k, v := range over {
		out[k] = v
	}
	return out
}

func unionList(first, then []string) []string {
	out := slices.Clone(first)
	for _, x := range then {
		if !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

func mergeVolumes(manifest, current []Volume) []Volume {
	byName := map[string]Volume{}
	for _, v := range current {
		byName[v.Name] = v
	}
	out := make([]Volume, 0, len(manifest)+len(current))
	named := map[string]bool{}
	for _, v := range manifest {
		named[v.Name] = true
		cur, ok := byName[v.Name]
		if ok && v.Files == "" && v.Host == "" && v.Follows == "" {
			v.Files, v.Host, v.Follows = cur.Files, cur.Host, cur.Follows
		}
		// A class the manifest doesn't state is the operator's to keep: a
		// volume marked as large app files by hand stays one.
		if ok && v.Class == "" {
			v.Class = cur.Class
		}
		out = append(out, v)
	}
	for _, v := range current {
		if !named[v.Name] {
			out = append(out, v)
		}
	}
	return out
}

func mergeRoutes(manifest, current []Route) []Route {
	if len(manifest) == 0 {
		return current
	}
	byPort := map[int]Route{}
	for _, r := range current {
		byPort[r.Port] = r
	}
	out := make([]Route, 0, len(manifest)+len(current))
	named := map[int]bool{}
	for _, r := range manifest {
		named[r.Port] = true
		if cur, ok := byPort[r.Port]; ok && r.Host == "" {
			r.Host = cur.Host
		}
		out = append(out, r)
	}
	for _, r := range current {
		if !named[r.Port] {
			out = append(out, r)
		}
	}
	return out
}

// manifestChanges says, section by section, how the merged spec differs from
// the current one, and what the app keeps that the manifest doesn't name.
func manifestChanges(current, manifest, merged AppSpec) []ManifestChange {
	var out []ManifestChange
	keyed := func(section string, cur, man, next map[string]string) {
		for _, k := range sortedKeys(next) {
			old, had := cur[k]
			_, named := man[k]
			switch {
			case !had:
				out = append(out, ManifestChange{section, k, "added"})
			case old != next[k]:
				out = append(out, ManifestChange{section, k, "changed"})
			case !named:
				out = append(out, ManifestChange{section, k, "kept"})
			}
		}
	}
	listed := func(section string, cur, man, next []string) {
		for _, x := range next {
			switch {
			case !slices.Contains(cur, x):
				out = append(out, ManifestChange{section, x, "added"})
			case !slices.Contains(man, x):
				out = append(out, ManifestChange{section, x, "kept"})
			}
		}
	}
	keyed("build args", current.Source.BuildArgs, manifest.Source.BuildArgs, merged.Source.BuildArgs)
	keyed("env", current.Env, manifest.Env, merged.Env)
	listed("secrets", current.Secrets, manifest.Secrets, merged.Secrets)
	listed("uses", current.Uses, manifest.Uses, merged.Uses)
	listed("reach", current.Reach, manifest.Reach, merged.Reach)
	listed("dependencies", current.Dependencies, manifest.Dependencies, merged.Dependencies)
	listed("requires", current.Requires, manifest.Requires, merged.Requires)

	curVolumes := map[string]Volume{}
	for _, v := range current.Volumes {
		curVolumes[v.Name] = v
	}
	manVolumes := map[string]bool{}
	for _, v := range manifest.Volumes {
		manVolumes[v.Name] = true
	}
	for _, v := range merged.Volumes {
		cur, had := curVolumes[v.Name]
		switch {
		case !had:
			out = append(out, ManifestChange{"volumes", v.Name, "added"})
		case !same(cur, v):
			out = append(out, ManifestChange{"volumes", v.Name, "changed"})
		case !manVolumes[v.Name]:
			out = append(out, ManifestChange{"volumes", v.Name, "kept"})
		}
	}

	whole := []struct {
		section  string
		cur, new any
	}{
		{"source", current.Source.withoutArgs(), merged.Source.withoutArgs()},
		{"routes", current.Routes, merged.Routes},
		{"ports", current.Ports, merged.Ports},
		{"health", current.Health, merged.Health},
		{"command", current.Command, merged.Command},
		{"processes", current.Processes, merged.Processes},
		{"sidecars", current.Aux, merged.Aux},
		{"release", current.Release, merged.Release},
		{"deploy strategy", current.DeployStrategy, merged.DeployStrategy},
		{"managed datastores", current.Needs, merged.Needs},
		{"update policy", current.UpdatePolicy, merged.UpdatePolicy},
		{"backups", current.Backup, merged.Backup},
		{"notes", current.Notes, merged.Notes},
		{"memory limit", current.MemoryLimit, merged.MemoryLimit},
		{"folder", current.Folder, merged.Folder},
		{"connection", current.Connection, merged.Connection},
		{"integrations", current.Wants, merged.Wants},
		{"sign-in", current.Signin, merged.Signin},
		{"config files", current.Files, merged.Files},
		{"network", [2]any{current.Network, current.SealedPeer}, [2]any{merged.Network, merged.SealedPeer}},
	}
	for _, w := range whole {
		if same(w.cur, w.new) {
			continue
		}
		what := "changed"
		if empty(w.cur) {
			what = "added"
		} else if empty(w.new) {
			what = "removed"
		}
		out = append(out, ManifestChange{Section: w.section, What: what})
	}
	return out
}

func (s Source) withoutArgs() Source {
	s.BuildArgs = nil
	return s
}

func same(a, b any) bool {
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	return string(ja) == string(jb)
}

func empty(v any) bool {
	j, _ := json.Marshal(v)
	switch string(j) {
	case "null", `""`, "[]", "{}", "false":
		return true
	}
	return false
}

// Manifest is an app's manifest: its name and the spec it asks for. It is
// what an export writes and an import reads, and what an app built from a
// repository keeps at its root as ManifestFile.
type Manifest struct {
	Name string  `yaml:"name" json:"name"`
	Spec AppSpec `yaml:"spec" json:"spec"`
}

// ManifestFile is the manifest an app keeps in its repository root, named
// for the app: clerk.fog.yaml. (fog.yaml beside it is the app's own notes
// to fog — build.RepoManifest — a different document.)
func ManifestFile(name string) string { return name + ".fog.yaml" }

// ParseManifest reads a manifest's YAML. It goes through JSON so a manifest
// uses the API's camelCase field names.
func ParseManifest(text string) (*Manifest, error) {
	var generic map[string]any
	if err := yaml.Unmarshal([]byte(text), &generic); err != nil {
		return nil, err
	}
	j, err := json.Marshal(generic)
	if err != nil {
		return nil, err
	}
	m := &Manifest{}
	return m, json.Unmarshal(j, m)
}

// quietNews are the sections a manifest can fill in or change that an app
// is none the worse for missing: worth taking on Config, not worth an issue.
var quietNews = map[string]bool{"notes": true, "folder": true, "dependencies": true}

// quietChanges are the sections whose value is the server's to choose,
// whatever the manifest says: a published manifest names where its
// author publishes the repository, and a household builds from its own
// copy (glass's and stream's say github.com while fog builds from the
// house's git server).
var quietChanges = map[string]bool{"source": true}

// ManifestNews is what a manifest asks for that the app has never had: the
// changes MergeManifest would add or change, less what one of the app's
// past revisions (history) shows was decided here.
//
//   - An addition is news unless some revision had the thing: there once
//     and gone now, it was taken out here, on purpose.
//   - A changed value is news unless some revision had the manifest's
//     value: the app moved off it here, on purpose. A value no revision
//     ever had is one the manifest changed after the app was imported
//     (Clerk's memory limit, raised in its manifest and never taken).
//
// What the app keeps beyond the manifest is never news.
func ManifestNews(current, manifest AppSpec, history []AppSpec) ([]ManifestChange, error) {
	_, changes, err := MergeManifest(current, manifest)
	if err != nil {
		return nil, err
	}
	var out []ManifestChange
	for _, c := range changes {
		if (c.What == "added" || c.What == "changed" && !quietChanges[c.Section]) && !quietNews[c.Section] {
			out = append(out, c)
		}
	}
	for _, past := range history {
		if len(out) == 0 {
			break
		}
		_, then, err := MergeManifest(past, manifest)
		if err != nil {
			continue
		}
		out = slices.DeleteFunc(out, func(c ManifestChange) bool {
			if c.What == "added" {
				// That revision had it: it wouldn't have been given it.
				return !slices.Contains(then, c)
			}
			// That revision had the manifest's value: the merge would have
			// added or changed nothing there.
			return !slices.ContainsFunc(then, func(t ManifestChange) bool {
				return t.Section == c.Section && t.Item == c.Item && t.What != "kept"
			})
		})
	}
	return out, nil
}
