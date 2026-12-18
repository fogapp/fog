package apps

import "slices"

// ApplyManifest is MergeManifest for a declaration applied again and again
// from outside (docs/admin-contract.md): previous is the manifest last
// applied to the app, manifest the one applied now. What the manifest says
// wins and what it leaves out keeps its current value, as in MergeManifest;
// and what previous named that manifest no longer does is removed. What fog
// or its operator added here is in neither, so it stays: an integration's
// env, a wired mount, a volume's place in Drive.
//
// An app never applied to has an empty previous, and then this removes
// nothing: the first apply to an app made in the UI only lays the manifest
// over it. Acknowledgements are never the manifest's (MergeManifest).
func ApplyManifest(current, previous, manifest AppSpec) (AppSpec, []ManifestChange, error) {
	out, _, err := MergeManifest(current, manifest)
	if err != nil {
		return AppSpec{}, nil, err
	}

	dropped(&out.Source.Image, previous.Source.Image, manifest.Source.Image)
	dropped(&out.Source.Repo, previous.Source.Repo, manifest.Source.Repo)
	dropped(&out.Source.Branch, previous.Source.Branch, manifest.Source.Branch)
	dropped(&out.Source.Dockerfile, previous.Source.Dockerfile, manifest.Source.Dockerfile)
	out.Source.BuildArgs = dropKeys(out.Source.BuildArgs, previous.Source.BuildArgs, manifest.Source.BuildArgs)

	out.Env = dropKeys(out.Env, previous.Env, manifest.Env)
	out.Secrets = dropItems(out.Secrets, previous.Secrets, manifest.Secrets)
	out.Uses = dropItems(out.Uses, previous.Uses, manifest.Uses)
	out.Reach = dropItems(out.Reach, previous.Reach, manifest.Reach)
	out.Dependencies = dropItems(out.Dependencies, previous.Dependencies, manifest.Dependencies)
	out.Requires = dropItems(out.Requires, previous.Requires, manifest.Requires)
	// A declaration applied from outside is the whole truth about the app
	// (docs/admin-contract.md): its folder is the declaration's, and one it
	// stops naming goes.
	if manifest.Folder != "" {
		out.Folder = manifest.Folder
	}
	dropped(&out.Folder, previous.Folder, manifest.Folder)

	out.Volumes = dropVolumes(out.Volumes, previous.Volumes, manifest.Volumes)
	out.Routes = dropRoutes(out.Routes, previous.Routes, manifest.Routes)

	if previous.Backup != nil {
		switch {
		case manifest.Backup == nil:
			out.Backup = nil
		case out.Backup != nil:
			b := *out.Backup
			if previous.Backup.HourUTC != nil && manifest.Backup.HourUTC == nil {
				b.HourUTC = nil
			}
			if previous.Backup.BeforeUpdate != nil && manifest.Backup.BeforeUpdate == nil {
				b.BeforeUpdate = nil
			}
			out.Backup = &b
		}
	}

	dropped(&out.DeployStrategy, previous.DeployStrategy, manifest.DeployStrategy)
	dropped(&out.UpdatePolicy, previous.UpdatePolicy, manifest.UpdatePolicy)
	dropped(&out.Notes, previous.Notes, manifest.Notes)
	dropped(&out.MemoryLimit, previous.MemoryLimit, manifest.MemoryLimit)
	dropped(&out.Network, previous.Network, manifest.Network)
	if previous.SealedPeer && !manifest.SealedPeer {
		out.SealedPeer = false
	}
	if previous.Health != nil && manifest.Health == nil {
		out.Health = nil
	}
	if previous.Needs != nil && manifest.Needs == nil {
		out.Needs = nil
	}
	if previous.Connection != nil && manifest.Connection == nil {
		out.Connection = nil
	}
	if previous.Signin != nil && manifest.Signin == nil {
		out.Signin = nil
	}
	out.Command = droppedList(out.Command, previous.Command, manifest.Command)
	out.Release = droppedList(out.Release, previous.Release, manifest.Release)
	out.Processes = droppedList(out.Processes, previous.Processes, manifest.Processes)
	out.Aux = droppedList(out.Aux, previous.Aux, manifest.Aux)
	out.Files = droppedList(out.Files, previous.Files, manifest.Files)
	out.Ports = droppedList(out.Ports, previous.Ports, manifest.Ports)
	out.Wants = droppedList(out.Wants, previous.Wants, manifest.Wants)

	return out, append(manifestChanges(current, manifest, out), removedChanges(current, out)...), nil
}

// dropped empties *v when the last declaration set it and this one doesn't.
func dropped(v *string, previous, manifest string) {
	if previous != "" && manifest == "" {
		*v = ""
	}
}

func droppedList[T any](v, previous, manifest []T) []T {
	if len(previous) > 0 && len(manifest) == 0 {
		return nil
	}
	return v
}

func dropKeys(v, previous, manifest map[string]string) map[string]string {
	for k := range previous {
		if _, still := manifest[k]; !still {
			delete(v, k)
		}
	}
	if len(v) == 0 {
		return nil
	}
	return v
}

func dropItems(v, previous, manifest []string) []string {
	out := slices.DeleteFunc(slices.Clone(v), func(x string) bool {
		return slices.Contains(previous, x) && !slices.Contains(manifest, x)
	})
	if len(out) == 0 {
		return nil
	}
	return out
}

// dropVolumes removes the volumes the last declaration named and this one
// doesn't. One both name, whose placement the last one gave and this one
// leaves out, goes back to fog's own placement.
func dropVolumes(v, previous, manifest []Volume) []Volume {
	prev := map[string]Volume{}
	for _, p := range previous {
		prev[p.Name] = p
	}
	man := map[string]Volume{}
	for _, m := range manifest {
		man[m.Name] = m
	}
	out := make([]Volume, 0, len(v))
	for _, x := range v {
		p, was := prev[x.Name]
		m, is := man[x.Name]
		if was && !is {
			continue
		}
		if was && is && placed(p) && !placed(m) {
			x.Files, x.Host, x.Follows = "", "", ""
		}
		out = append(out, x)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func placed(v Volume) bool { return v.Files != "" || v.Host != "" || v.Follows != "" }

// dropRoutes is dropVolumes for routes, told apart by port: a hostname the
// last declaration gave and this one leaves out goes back to the default.
func dropRoutes(v, previous, manifest []Route) []Route {
	prev := map[int]Route{}
	for _, p := range previous {
		prev[p.Port] = p
	}
	man := map[int]Route{}
	for _, m := range manifest {
		man[m.Port] = m
	}
	out := make([]Route, 0, len(v))
	for _, x := range v {
		p, was := prev[x.Port]
		m, is := man[x.Port]
		if was && !is {
			continue
		}
		if was && is && p.Host != "" && m.Host == "" {
			x.Host = ""
		}
		out = append(out, x)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// removedChanges are the named items current has and merged doesn't. The
// sections compared whole say "removed" for themselves (manifestChanges).
func removedChanges(current, merged AppSpec) []ManifestChange {
	var out []ManifestChange
	keyed := func(section string, cur, next map[string]string) {
		for _, k := range sortedKeys(cur) {
			if _, still := next[k]; !still {
				out = append(out, ManifestChange{section, k, "removed"})
			}
		}
	}
	listed := func(section string, cur, next []string) {
		for _, x := range cur {
			if !slices.Contains(next, x) {
				out = append(out, ManifestChange{section, x, "removed"})
			}
		}
	}
	keyed("build args", current.Source.BuildArgs, merged.Source.BuildArgs)
	keyed("env", current.Env, merged.Env)
	listed("secrets", current.Secrets, merged.Secrets)
	listed("uses", current.Uses, merged.Uses)
	listed("reach", current.Reach, merged.Reach)
	listed("dependencies", current.Dependencies, merged.Dependencies)
	listed("requires", current.Requires, merged.Requires)
	for _, v := range current.Volumes {
		if !slices.ContainsFunc(merged.Volumes, func(m Volume) bool { return m.Name == v.Name }) {
			out = append(out, ManifestChange{"volumes", v.Name, "removed"})
		}
	}
	return out
}

// Changed reports whether changes alter the spec at all: "kept" lines say
// only what the manifest leaves alone.
func Changed(changes []ManifestChange) bool {
	return slices.ContainsFunc(changes, func(c ManifestChange) bool { return c.What != "kept" })
}

// SameSpec reports whether two specs are the same spec as fog stores one.
func SameSpec(a, b AppSpec) bool { return same(a, b) }
