package apps

import (
	"fmt"
	"sort"
	"strings"
)

// RequiredError is fog refusing to delete an app that another installed
// app requires (AppSpec.Requires).
type RequiredError struct {
	App string
	By  []string
}

func (e *RequiredError) Error() string {
	return fmt.Sprintf("%s can't be deleted while %s %s it. Delete %s first.",
		e.App, wordList(e.By), oneOrMany(e.By, "needs", "need"), wordList(e.By))
}

// checkRequires refuses a spec that requires an app that isn't installed:
// the app would start with nothing behind it. A requirement the app's
// current spec already holds is let through, so an app whose requirement
// has gone missing can still be saved (the issues sweep says what is
// wrong with it); only a new one is checked.
func (e *Engine) checkRequires(name string, spec *AppSpec) error {
	if len(spec.Requires) == 0 {
		return nil
	}
	held := map[string]bool{}
	if app, err := e.Store.AppByName(name); err == nil {
		if prev, err := LatestSpec(e.Store, app.ID); err == nil && prev != nil {
			for _, r := range prev.Requires {
				held[r] = true
			}
		}
	}
	var missing []string
	for _, r := range spec.Requires {
		if held[r] {
			continue
		}
		if _, err := e.Store.AppByName(r); err != nil {
			missing = append(missing, r)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf("%s needs %s, which %s installed. Install %s first.",
		name, wordList(missing), oneOrMany(missing, "isn't", "aren't"), oneOrMany(missing, "it", "them"))
}

// RequiredBy names the installed apps that require name, sorted.
func (e *Engine) RequiredBy(name string) []string {
	list, err := WithSpecs(e.Store)
	if err != nil {
		return nil
	}
	var by []string
	for _, a := range list {
		if a.Spec == nil || a.Name == name {
			continue
		}
		for _, r := range a.Spec.Requires {
			if r == name {
				by = append(by, a.Name)
				break
			}
		}
	}
	sort.Strings(by)
	return by
}

// wordList is "a", "a and b" or "a, b and c".
func wordList(xs []string) string {
	switch len(xs) {
	case 0:
		return ""
	case 1:
		return xs[0]
	}
	return strings.Join(xs[:len(xs)-1], ", ") + " and " + xs[len(xs)-1]
}

func oneOrMany(xs []string, one, many string) string {
	if len(xs) == 1 {
		return one
	}
	return many
}
