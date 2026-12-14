package catalog

import (
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"gitea.lan/matthew/fog/internal/hostcpu"
)

// packStore is a store of apps that install with a click, for tests of what
// packs make of them: hook and once each bring a companion by default.
func packStore() []Entry {
	return []Entry{
		{ID: "stream"},
		{ID: "hook", Companions: []Companion{{ID: "sabnzbd", Default: true}, {ID: "prowlarr"}}},
		{ID: "bookorbit"},
		{ID: "sabnzbd"},
		{ID: "prowlarr"},
		{ID: "asks", Options: []Option{{Key: "key", Target: "secret:KEY", Required: true}}},
	}
}

func packsFrom(t *testing.T, yaml string) ([]Pack, []Problem) {
	t.Helper()
	fsys := fstest.MapFS{
		"catalog.yaml": {Data: []byte("format: fog-catalog/1\n")},
		"packs.yaml":   {Data: []byte(yaml)},
	}
	c, err := Load(fsys, "test")
	if err != nil {
		t.Fatal(err)
	}
	return MergePacks([]*Catalog{c}, packStore()), c.Problems
}

const twoPacks = `
packs:
  - {id: video, title: Watch videos, blurb: b, apps: [stream, hook]}
  - {id: books, title: Read books, blurb: b, apps: [bookorbit, hook]}
`

// Two packs that share an app install it once, with what it can't do
// without ahead of it and what it merely could use left out.
func TestPackAppsOverlap(t *testing.T) {
	packs, problems := packsFrom(t, twoPacks)
	if len(problems) != 0 {
		t.Fatal(problems)
	}
	got, err := PackApps(packs, []string{"video", "books"})
	if want := []string{"stream", "sabnzbd", "hook", "bookorbit"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("video + books = %v, %v; want %v", got, err, want)
	}
	if _, err := PackApps(packs, []string{"video", "nope"}); err == nil {
		t.Error("a pack nobody has should be an error")
	}
}

// A pack that can't be used is reported and left out; the others, and the
// catalog, still load.
func TestPackProblems(t *testing.T) {
	const good = "  - {id: video, title: Watch videos, blurb: b, apps: [stream]}\n"
	for name, c := range map[string]struct{ pack, want string }{
		"unknown app":  {"{id: x, title: X, blurb: b, apps: [stream, ghost]}", `"ghost" is in no catalog`},
		"asks":         {"{id: x, title: X, blurb: b, apps: [asks]}", "needs an answer for key"},
		"no apps":      {"{id: x, title: X, blurb: b}", "at least one app"},
		"no title":     {"{id: x, blurb: b, apps: [stream]}", "title is required"},
		"same id":      {"{id: video, title: X, blurb: b, apps: [stream]}", "another pack has this id"},
		"bad id":       {"{id: Not OK, title: X, blurb: b, apps: [stream]}", "lowercase"},
		"fog's to say": {"{id: x, title: X, blurb: b, apps: [stream], blocker: no}", "fog's to say"},
	} {
		packs, problems := packsFrom(t, "packs:\n"+good+"  - "+c.pack+"\n")
		if len(packs) != 1 || packs[0].ID != "video" {
			t.Errorf("%s: packs = %+v, want video alone", name, packs)
		}
		if len(problems) != 1 || !strings.Contains(problems[0].Error, c.want) {
			t.Errorf("%s: problems = %+v, want one about %q", name, problems, c.want)
		}
	}
	if packs, problems := packsFrom(t, "packs: {}\nmisspelt: 1\n"); len(packs) != 0 || len(problems) != 1 {
		t.Errorf("an unreadable packs.yaml: %v, %v", packs, problems)
	}
}

// The catalog higher in the list owns a pack's id, as it does an app's.
func TestPacksFirstCatalogWins(t *testing.T) {
	one := &Catalog{Manifest: Manifest{Name: "one"}, Packs: []Pack{{ID: "video", Title: "One", Apps: []string{"stream"}}}}
	two := &Catalog{Manifest: Manifest{Name: "two"}, Packs: []Pack{{ID: "video", Title: "Two", Apps: []string{"hook"}}}}
	packs := MergePacks([]*Catalog{one, two}, packStore())
	if len(packs) != 1 || packs[0].Title != "One" || len(two.Problems) != 1 {
		t.Errorf("packs = %+v, problems = %+v", packs, two.Problems)
	}
}

// A fog offers only the packs it has every app of, and says of one it has
// but can't run why not.
func TestPacksFor(t *testing.T) {
	packs, _ := packsFrom(t, twoPacks)
	offered := packStore()
	offered = slices.DeleteFunc(offered, func(e Entry) bool { return e.ID == "stream" })
	offered[slices.IndexFunc(offered, func(e Entry) bool { return e.ID == "bookorbit" })].Blocker = "needs a newer processor"
	got := PacksFor(packs, offered)
	if len(got) != 1 || got[0].ID != "books" || got[0].Blocker != "needs a newer processor" {
		t.Errorf("packs = %+v", got)
	}
	if _, err := PackApps(got, []string{"books"}); err == nil {
		t.Error("a blocked pack should be refused")
	}
}

// The packs in the catalogs checked out beside fog install what they say
// they do. loadStore fails on any pack one of them can't offer.
func TestOwnPacks(t *testing.T) {
	root := ownCatalogsRoot()
	if root == "" {
		t.Skip("no checkouts of fog-apps and fog-catalog beside fog (set FOG_CATALOGS)")
	}
	_, packs := loadStore(t, root, extraCatalogs(root)...)
	if len(packs) == 0 {
		t.Skip("no catalog beside fog has packs")
	}
	got, err := PackApps(packs, []string{"video", "books"})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	if want := []string{"bookorbit", "hook", "sabnzbd", "stream"}; !slices.Equal(got, want) {
		t.Errorf("video + books = %v, want %v", got, want)
	}
}

// What is left to do in an app, and which apps a provider's key is of use
// to, come through as the catalog says them.
func TestPacksFirstStepsAndKeyApps(t *testing.T) {
	file, problems := loadPacks(fstest.MapFS{"packs.yaml": {Data: []byte(`
packs:
  - {id: ai, title: Enable AI, blurb: b, apps: [think], keyApps: [net, chat], extra: true}
firstSteps: {sabnzbd: Add your news server}
needsDomain: [fin]
`)}}, "test")
	packs, steps := file.Packs, file.FirstSteps
	if len(problems) != 0 || len(packs) != 1 {
		t.Fatalf("%+v %v", packs, problems)
	}
	if !slices.Equal(packs[0].KeyApps, []string{"net", "chat"}) || steps["sabnzbd"] != "Add your news server" {
		t.Errorf("%+v %v", packs[0], steps)
	}
	if !slices.Equal(file.NeedsDomain, []string{"fin"}) {
		t.Errorf("needsDomain = %v", file.NeedsDomain)
	}
}

// An app nobody could sign in to isn't installed, nor a pack it is in.
func TestAnAppThatNeedsADomainWaitsForOne(t *testing.T) {
	host := hostcpu.Info{}
	for _, domain := range []bool{false, true} {
		fin, navidrome := Entry{ID: "fin", Title: "Fin", NeedsDomain: true}, Entry{ID: "navidrome", Title: "Navidrome"}
		fin.Blocker, navidrome.Blocker = fin.Preflight(host, domain), navidrome.Preflight(host, domain)
		packs := PacksFor([]Pack{{ID: "money", Apps: []string{"fin"}}, {ID: "music", Apps: []string{"navidrome"}}}, []Entry{fin, navidrome})
		if _, err := PackApps(packs, []string{"money"}); (err == nil) != domain {
			t.Errorf("domain %v: money gives %v", domain, err)
		}
		if _, err := PackApps(packs, []string{"music"}); err != nil {
			t.Errorf("domain %v: music gives %v", domain, err)
		}
	}
}
