package build

import (
	"encoding/json"
	"strings"
)

// ShellContract is what an app declares to take a place in fog's own pages
// (docs/shell-contract.md): an entry beside fog's, a count on it, and
// something to do with a person.
const ShellContract = "fog-shell/1"

// ShellManifest is fog.yaml's shell block.
type ShellManifest struct {
	Contract string `yaml:"contract" json:"contract"`
	// Nav puts the app beside fog's own pages, for everyone who may open it.
	Nav *ShellNav `yaml:"nav" json:"nav,omitempty"`
	// Person is something the app does with a person — "Message" — offered
	// wherever fog, or another app, shows one.
	Person *ShellPerson `yaml:"person" json:"person,omitempty"`
}

// ShellNav is the app's entry.
type ShellNav struct {
	Label string `yaml:"label" json:"label"`
	// Icon is one of ShellIcons; anything else is shown with the default.
	Icon string `yaml:"icon" json:"icon,omitempty"`
	// Path is where the entry opens, on the app's first host. "/" when
	// empty.
	Path string `yaml:"path" json:"path,omitempty"`
	// Badge says the app answers GET /fog/shell with a count for a person.
	Badge bool `yaml:"badge" json:"badge,omitempty"`
}

// ShellPerson is an action on a person. Path carries {address} where the
// person's address goes.
type ShellPerson struct {
	Label string `yaml:"label" json:"label"`
	Path  string `yaml:"path" json:"path"`
}

// ShellIcons are the icon names an entry may ask for.
var ShellIcons = map[string]bool{
	"message-square": true, "calendar": true, "rss": true, "film": true, "home": true,
	"book": true, "wallet": true, "image": true, "music": true, "file-text": true,
	"users": true, "bell": true, "star": true, "layout-grid": true,
}

// shellPersonSlot is where a person's address goes in ShellPerson.Path.
const shellPersonSlot = "{address}"

// Problems says what in the block fog will not show, in words for the deploy
// log. A block with problems still records whatever of it is sound.
func (m ShellManifest) Problems() []string {
	if strings.TrimSpace(m.Contract) != ShellContract {
		return nil
	}
	var out []string
	if m.Nav != nil {
		if l := strings.TrimSpace(m.Nav.Label); l == "" || len(l) > 40 {
			out = append(out, "shell.nav needs a label of at most 40 characters")
		}
		if m.Nav.Path != "" && !localPath(m.Nav.Path) {
			out = append(out, "shell.nav.path must be a path on the app, starting with /")
		}
	}
	if m.Person != nil {
		if l := strings.TrimSpace(m.Person.Label); l == "" || len(l) > 40 {
			out = append(out, "shell.person needs a label of at most 40 characters")
		}
		if !localPath(m.Person.Path) || !strings.Contains(m.Person.Path, shellPersonSlot) {
			out = append(out, "shell.person.path must be a path on the app carrying "+shellPersonSlot)
		}
	}
	return out
}

func localPath(p string) bool {
	return strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//") && !strings.ContainsAny(p, "\\\r\n")
}

// Sound is the block with whatever fog will not show removed, and defaults
// filled in.
func (m ShellManifest) Sound() ShellManifest {
	out := ShellManifest{Contract: strings.TrimSpace(m.Contract)}
	if out.Contract != ShellContract {
		return ShellManifest{}
	}
	if n := m.Nav; n != nil {
		label := strings.TrimSpace(n.Label)
		if label != "" && len(label) <= 40 && (n.Path == "" || localPath(n.Path)) {
			nav := ShellNav{Label: label, Icon: n.Icon, Path: n.Path, Badge: n.Badge}
			if !ShellIcons[nav.Icon] {
				nav.Icon = "layout-grid"
			}
			if nav.Path == "" {
				nav.Path = "/"
			}
			out.Nav = &nav
		}
	}
	if p := m.Person; p != nil {
		label := strings.TrimSpace(p.Label)
		if label != "" && len(label) <= 40 && localPath(p.Path) && strings.Contains(p.Path, shellPersonSlot) {
			out.Person = &ShellPerson{Label: label, Path: p.Path}
		}
	}
	return out
}

// JSON is the sound block as fog records it; "" when the app declares none.
func (m ShellManifest) JSON() string {
	s := m.Sound()
	if s.Contract == "" {
		return ""
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return ""
	}
	return string(raw)
}

// ParseShell reads a recorded block.
func ParseShell(raw string) ShellManifest {
	var m ShellManifest
	if raw != "" {
		json.Unmarshal([]byte(raw), &m)
	}
	return m
}

// PersonPath is the action's path for one person.
func (p ShellPerson) PersonPath(escapedAddress string) string {
	return strings.ReplaceAll(p.Path, shellPersonSlot, escapedAddress)
}
