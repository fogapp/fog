package manual

import (
	"fmt"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// A manual's grade (docs/docs-contract.md, "How good a manual is"): the
// same check wherever it runs, in fog beside the manual and in the app's
// own CI (fog docs check), so the two always agree. It grades what can be
// checked from the repo alone.

// Levels, lowest first.
const (
	LevelNone   = "none"
	LevelBronze = "bronze"
	LevelSilver = "silver"
	LevelGold   = "gold"
)

// Levels are the grades in order.
var Levels = []string{LevelNone, LevelBronze, LevelSilver, LevelGold}

// Finding is one thing that keeps a manual from a level.
type Finding struct {
	Level string `json:"level"`
	Text  string `json:"text"`
}

// Grade is a manual's level, and what keeps it from the next ones.
type Grade struct {
	Level    string    `json:"level"`
	Findings []Finding `json:"findings,omitempty"`
}

// GradeInput is a manual and what its fog.yaml names beside it.
type GradeInput struct {
	Manual *Manual
	// ErrorProblems are ReadErrors' problems, for a manual that names an
	// errors file; ErrorsMissing says it names one that isn't there.
	ErrorProblems []string
	ErrorsMissing bool
	// OpenAPI is the API document its fog.yaml names, nil for none;
	// OpenAPIMissing says it names one that isn't there.
	OpenAPI        []byte
	OpenAPIMissing bool
}

// Assess grades a manual.
func Assess(in GradeInput) Grade {
	var f []Finding
	add := func(level, text string) { f = append(f, Finding{level, text}) }
	if in.Manual == nil {
		return Grade{Level: LevelNone, Findings: []Finding{{LevelBronze, "there is no manual"}}}
	}
	m := in.Manual

	// Bronze: the pages a manual must have, each titled and summarised,
	// and links between them that lead somewhere (Read's problems).
	for _, p := range m.Problems {
		add(LevelBronze, p)
	}

	// Silver: help can open on every task, troubleshooting has entries,
	// and what fog.yaml names beside the manual is sound.
	for _, pg := range m.Pages {
		if strings.HasPrefix(pg.Path, "tasks/") && len(pg.Routes) == 0 {
			add(LevelSilver, pg.Path+".md names no routes, so help can't open on it")
		}
	}
	for _, pg := range m.Troubleshooting() {
		if len(Headings(pg.Body)) == 0 {
			add(LevelSilver, pg.Path+".md has no entries (a \"##\" heading for each symptom)")
		}
	}
	if in.ErrorsMissing {
		add(LevelSilver, "fog.yaml names an errors file that isn't there")
	}
	for _, p := range in.ErrorProblems {
		add(LevelSilver, p)
	}
	if in.OpenAPIMissing {
		add(LevelSilver, "fog.yaml names an API document that isn't there")
	} else if in.OpenAPI != nil && !readableAPI(in.OpenAPI) {
		add(LevelSilver, "the API document names no paths, or can't be read as OpenAPI")
	}

	// Gold: the prose keeps the house's writing rules (fog-ui WRITING.md).
	for _, pg := range m.Pages {
		for _, p := range proseProblems(pg.Body) {
			add(LevelGold, pg.Path+".md: "+p)
		}
	}

	// Each finding holds the manual under its level: a bronze one at none,
	// a silver one at bronze at best.
	level := LevelGold
	for _, x := range f {
		if below := Levels[rank(x.Level)-1]; rank(below) < rank(level) {
			level = below
		}
	}
	return Grade{Level: level, Findings: f}
}

func rank(level string) int {
	for i, l := range Levels {
		if l == level {
			return i
		}
	}
	return 0
}

// AtLeast says level is min or better.
func AtLeast(level, min string) bool { return rank(level) >= rank(min) }

func readableAPI(raw []byte) bool {
	var doc struct {
		Paths map[string]any `yaml:"paths"`
	}
	return yaml.Unmarshal(raw, &doc) == nil && len(doc.Paths) > 0
}

var (
	pleaseRe       = regexp.MustCompile(`(?i)\bplease\b`)
	successfullyRe = regexp.MustCompile(`(?i)\bsuccessfully\b`)
	exclaimRe      = regexp.MustCompile(`[A-Za-z)][!]+(\s|$)`)
	notePrefixRe   = regexp.MustCompile(`^(?:[-*>]\s*)?\**(Note|NB|Important|Warning|Working)\**[:.]\**\s`)
	inlineCodeRe   = regexp.MustCompile("`[^`]*`")
)

// proseProblems are the house's writing rules a page breaks: no "please",
// no "successfully", no exclamation marks, no "Note:" before what is worth
// saying. Code, inline or fenced, is left alone.
func proseProblems(body string) []string {
	var out []string
	seen := map[string]bool{}
	say := func(s string) {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	inFence := false
	for _, line := range strings.Split(body, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		t = linkRe.ReplaceAllString(inlineCodeRe.ReplaceAllString(t, ""), "$1")
		if pleaseRe.MatchString(t) {
			say(`says "please"`)
		}
		if successfullyRe.MatchString(t) {
			say(`says "successfully"`)
		}
		if exclaimRe.MatchString(t) {
			say("has an exclamation mark")
		}
		if m := notePrefixRe.FindStringSubmatch(t); m != nil {
			say(fmt.Sprintf("starts a line with %q: if it is worth saying, say it", m[1]+":"))
		}
	}
	return out
}
