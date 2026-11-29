package build

import "testing"

// What an app asks to show in fog's pages is recorded only as far as it is
// sound: a label, a known icon, and paths that stay on the app.
func TestShellManifestSound(t *testing.T) {
	m := ShellManifest{Contract: ShellContract,
		Nav:    &ShellNav{Label: " Chat ", Icon: "rocket", Badge: true},
		Person: &ShellPerson{Label: "Message", Path: "/with/{address}"}}
	if p := m.Problems(); len(p) != 0 {
		t.Fatalf("a sound block has problems: %v", p)
	}
	s := m.Sound()
	if s.Nav == nil || s.Nav.Label != "Chat" || s.Nav.Icon != "layout-grid" || s.Nav.Path != "/" || !s.Nav.Badge {
		t.Fatalf("nav: %+v", s.Nav)
	}
	if s.Person == nil || s.Person.PersonPath("person%3Aa%2Fb") != "/with/person%3Aa%2Fb" {
		t.Fatalf("person: %+v", s.Person)
	}
	if got := ParseShell(m.JSON()); got.Nav == nil || got.Nav.Label != "Chat" || got.Person == nil {
		t.Fatalf("round trip: %+v", got)
	}

	for name, bad := range map[string]ShellManifest{
		"no label":               {Contract: ShellContract, Nav: &ShellNav{}},
		"a path off the app":     {Contract: ShellContract, Nav: &ShellNav{Label: "x", Path: "//evil.example"}},
		"an absolute URL":        {Contract: ShellContract, Nav: &ShellNav{Label: "x", Path: "https://evil.example"}},
		"a person with no slot":  {Contract: ShellContract, Person: &ShellPerson{Label: "x", Path: "/with"}},
		"a person off the app":   {Contract: ShellContract, Person: &ShellPerson{Label: "x", Path: "https://evil.example/{address}"}},
		"a person with no label": {Contract: ShellContract, Person: &ShellPerson{Path: "/with/{address}"}},
	} {
		if len(bad.Problems()) == 0 {
			t.Errorf("%s: no problem reported", name)
		}
		if s := bad.Sound(); s.Nav != nil || s.Person != nil {
			t.Errorf("%s: recorded anyway: %+v", name, s)
		}
	}
	// Another contract's block, or none, is nothing.
	if (ShellManifest{Nav: &ShellNav{Label: "x"}}).JSON() != "" || (ShellManifest{Contract: "fog-shell/9", Nav: &ShellNav{Label: "x"}}).JSON() != "" {
		t.Error("a block without the contract was recorded")
	}
}
