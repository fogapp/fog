package manual

import (
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// Search over manuals is kept in memory and built from the pages
// themselves: a household's manuals are a few hundred pages, and a search
// that needs nothing but fog works when the Internet doesn't.
//
// What is searched is a section: a page's opening, and each "##" part of
// it. A troubleshooting entry is one section, so a search for a symptom
// lands on the entry, not the top of a long page.

// Hit is one section that matched a search.
type Hit struct {
	// Source is where the page is from: "fog", or an app's name.
	Source  string `json:"source"`
	Path    string `json:"path"`
	Title   string `json:"title"`
	Summary string `json:"summary"`
	// Heading and Anchor name the section, when it isn't the page's opening.
	Heading string  `json:"heading,omitempty"`
	Anchor  string  `json:"anchor,omitempty"`
	Snippet string  `json:"snippet"`
	Score   float64 `json:"-"`
}

type section struct {
	source, path, title, summary, heading string
	text                                  string
	titleT, headT, sumT, bodyT            []string
}

// Index is the sections of some manuals, ready to search.
type Index struct{ sections []section }

// Add puts a manual's pages in the index, under source.
func (ix *Index) Add(source string, m Manual) {
	for _, pg := range m.Pages {
		for _, part := range splitSections(pg.Body) {
			s := section{
				source: source, path: pg.Path, title: pg.Title, summary: pg.Summary,
				heading: part.heading, text: plainLines(part.text),
			}
			s.titleT = tokens(pg.Title)
			s.headT = tokens(part.heading)
			s.bodyT = tokens(s.text)
			if part.heading == "" {
				s.sumT = tokens(pg.Summary)
			}
			ix.sections = append(ix.sections, s)
		}
	}
}

type part struct{ heading, text string }

func splitSections(body string) []part {
	out := []part{{}}
	inFence := false
	var b strings.Builder
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
		}
		if !inFence && strings.HasPrefix(line, "## ") {
			out[len(out)-1].text = b.String()
			b.Reset()
			out = append(out, part{heading: strings.TrimSpace(line[3:])})
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	out[len(out)-1].text = b.String()
	if strings.TrimSpace(out[0].text) == "" && len(out) > 1 {
		// A page that opens straight on a heading still has an opening:
		// its title and summary are what it is found by.
		out[0].text = ""
	}
	return out
}

// Search finds the sections that best match q, at most limit of them, from
// the sources keep allows (nil allows every one). Every word of q has to
// appear in a section for it to count; a word matches any word that starts
// with it, so "stutter" finds "stutters".
func (ix *Index) Search(q string, keep func(source string) bool, limit int) []Hit {
	terms := tokens(q)
	if len(terms) == 0 {
		return []Hit{}
	}
	var hits []Hit
	for _, s := range ix.sections {
		if keep != nil && !keep(s.source) {
			continue
		}
		score, all := 0.0, true
		for _, t := range terms {
			got := 5*count(s.titleT, t) + 3*count(s.headT, t) + 2*count(s.sumT, t) + min(count(s.bodyT, t), 5)
			if got == 0 {
				all = false
				break
			}
			score += float64(got)
		}
		if !all {
			continue
		}
		// A section named for exactly what was asked (a code, a symptom
		// pasted whole) is the answer, whatever else mentions it more.
		if len(s.headT) > 0 && strings.Join(s.headT, " ") == strings.Join(terms, " ") {
			score += 50
		}
		h := Hit{Source: s.source, Path: s.path, Title: s.title, Summary: s.summary, Score: score,
			Snippet: snippet(s.text, terms)}
		if h.Snippet == "" {
			h.Snippet = s.summary
		}
		if s.heading != "" {
			h.Heading, h.Anchor = plain(s.heading), Anchor(s.heading)
		}
		hits = append(hits, h)
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].Score > hits[j].Score })
	if len(hits) > limit {
		hits = hits[:limit]
	}
	if hits == nil {
		hits = []Hit{}
	}
	return hits
}

func count(words []string, term string) int {
	n := 0
	for _, w := range words {
		if strings.HasPrefix(w, term) {
			n++
		}
	}
	return n
}

// tokens are the words of s, lowercased, apostrophes dropped, and the
// commonest words of all left out. An underscore is part of a word, so a
// variable (SECRET_KEY_BASE) is found by its name, and by its first part.
func tokens(s string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(strings.NewReplacer("'", "", "’", "").Replace(s)), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
	}) {
		if !stopWords[w] {
			out = append(out, w)
		}
	}
	return out
}

var stopWords = map[string]bool{
	"a": true, "an": true, "and": true, "the": true, "of": true, "to": true, "in": true, "on": true,
	"is": true, "it": true, "for": true, "or": true, "at": true, "by": true, "be": true, "as": true,
	"how": true, "do": true, "i": true, "my": true, "what": true, "with": true,
}

// snippet is the sentence of text that holds the most of terms, clipped.
func snippet(text string, terms []string) string {
	best, bestN := "", -1
	for _, sentence := range sentences(text) {
		n := 0
		words := tokens(sentence)
		for _, t := range terms {
			if count(words, t) > 0 {
				n++
			}
		}
		if n > bestN {
			best, bestN = sentence, n
		}
	}
	if bestN == 0 {
		// The words were in the heading or the title, not the text: say
		// what the section opens with, past a label like "Why".
		for _, sentence := range sentences(text) {
			if len(strings.Fields(sentence)) >= 4 {
				best = sentence
				break
			}
		}
	}
	return clip(best, 180)
}

// plainLines is plain, a block to a line: a paragraph wrapped over several
// lines is one line again, and a block on its own ("**Fix**", an item of a
// list, a heading, a row of a table) stays one of its own, so a snippet
// never runs two of them together or stops at a wrap.
func plainLines(text string) string {
	var out []string
	var block []string
	flush := func() {
		if p := plain(strings.Join(block, " ")); p != "" {
			out = append(out, p)
		}
		block = block[:0]
	}
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimSpace(line)
		switch {
		case t == "":
			flush()
		case strings.HasPrefix(t, "|"):
			// A row of a table is its cells, the first naming the rest:
			// "DATABASE_PASSWORD: Fog, for its database…". The rule under
			// the header is no row at all.
			flush()
			if row := tableRow(t); row != "" {
				block = append(block, row)
			}
		case listMarkRe.MatchString(line), strings.HasPrefix(t, "#"),
			strings.HasPrefix(t, "```"), strings.HasPrefix(t, ">"):
			flush()
			block = append(block, listMarkRe.ReplaceAllString(line, ""))
		default:
			block = append(block, t)
		}
	}
	flush()
	return strings.Join(out, "\n")
}

func tableRow(line string) string {
	var cells []string
	for _, c := range strings.Split(strings.Trim(line, "| "), "|") {
		c = strings.TrimSpace(c)
		if strings.Trim(c, "-: ") == "" {
			continue
		}
		cells = append(cells, c)
	}
	if len(cells) == 0 {
		return ""
	}
	if len(cells) == 1 {
		return cells[0]
	}
	return cells[0] + ": " + strings.Join(cells[1:], ", ")
}

var listMarkRe = regexp.MustCompile(`^\s*(?:[-*+]|\d+\.)\s+`)

func sentences(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		out = append(out, lineSentences(line)...)
	}
	return out
}

func lineSentences(text string) []string {
	var out []string
	start := 0
	for i := 0; i < len(text); i++ {
		if (text[i] == '.' || text[i] == '?' || text[i] == '!') && (i+1 == len(text) || text[i+1] == ' ') {
			if s := strings.TrimSpace(text[start : i+1]); s != "" {
				out = append(out, s)
			}
			start = i + 1
		}
	}
	if s := strings.TrimSpace(text[start:]); s != "" {
		out = append(out, s)
	}
	return out
}
