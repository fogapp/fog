package apps

// SpecChange is one line of how one spec differs from another: a section,
// the item in it when there is one, and what happened to it going from the
// first to the second.
type SpecChange struct {
	Section string `json:"section"`
	Item    string `json:"item,omitempty"`
	What    string `json:"what" ts:"\"added\" | \"changed\" | \"removed\""`
}

// ChangesSince is how now differs from then, read the way MergeManifest
// reads a manifest: section by section, item by item where a section has
// items. It answers "what was changed here since the app was installed"
// (then: the manifest it was made from, now: its spec) and "what has the
// source changed since" (then: that manifest, now: the source's today).
//
// It is MergeManifest run both ways. Laying then over now would add what
// only then has (removed since) and change what both have with different
// values; a merge keeps where volumes live and what hostnames routes
// answer to, so an operator's placement of them isn't counted as a change.
// Laying now over then says what only now has (added since), which the
// first merge can't for a section that is one value rather than a list: a
// start command or memory limit then lacked.
func ChangesSince(then, now AppSpec) ([]SpecChange, error) {
	_, back, err := MergeManifest(now, then)
	if err != nil {
		return nil, err
	}
	_, forth, err := MergeManifest(then, now)
	if err != nil {
		return nil, err
	}
	out := make([]SpecChange, 0, len(back))
	seen := map[[2]string]bool{}
	add := func(c ManifestChange, what string) {
		k := [2]string{c.Section, c.Item}
		if !seen[k] {
			seen[k] = true
			out = append(out, SpecChange{Section: c.Section, Item: c.Item, What: what})
		}
	}
	for _, c := range back {
		switch c.What {
		case "added":
			add(c, "removed")
		case "changed":
			add(c, "changed")
		case "kept":
			add(c, "added")
		}
	}
	for _, c := range forth {
		if c.What == "added" {
			add(c, "added")
		}
	}
	return out, nil
}
