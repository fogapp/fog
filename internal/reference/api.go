package reference

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"gitea.lan/matthew/fog/internal/manual"
)

// An app's API, from the OpenAPI 3 document its fog.yaml names, as one
// page of its manual: every operation under its tag, with what it takes
// and what it answers, and the shapes it names. One page, so a search for
// a path or a field lands on it, and an agent reads it in one fetch.

const (
	maxOperations = 400
	maxSchemas    = 200
)

type openAPI struct {
	Info struct {
		Title       string `yaml:"title"`
		Version     string `yaml:"version"`
		Description string `yaml:"description"`
	} `yaml:"info"`
	Tags []struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	} `yaml:"tags"`
	Paths      map[string]map[string]any `yaml:"paths"`
	Components struct {
		Schemas         map[string]map[string]any `yaml:"schemas"`
		Parameters      map[string]map[string]any `yaml:"parameters"`
		SecuritySchemes map[string]map[string]any `yaml:"securitySchemes"`
	} `yaml:"components"`
}

var methods = []string{"get", "post", "put", "patch", "delete", "head", "options"}

type operation struct {
	method, path string
	op           map[string]any
	shared       []any // the path's own parameters
}

func apiPage(in Input) (manual.Page, bool) {
	var doc openAPI
	if err := yaml.Unmarshal(in.OpenAPI, &doc); err != nil || len(doc.Paths) == 0 {
		return manual.Page{}, false
	}
	name := in.Title
	var b strings.Builder
	title := doc.Info.Title
	if title == "" {
		title = name + "'s API"
	}
	fmt.Fprintf(&b, "%s", title)
	if doc.Info.Version != "" {
		fmt.Fprintf(&b, ", version %s", doc.Info.Version)
	}
	b.WriteString(", from the OpenAPI document in the commit that is running.")
	if in.URL != "" {
		fmt.Fprintf(&b, " Paths are from %s.", in.URL)
	}
	b.WriteString("\n")
	if d := strings.TrimSpace(doc.Info.Description); d != "" {
		b.WriteString("\n" + d + "\n")
	}

	if len(doc.Components.SecuritySchemes) > 0 {
		b.WriteString("\n## Signing in\n\n")
		for _, k := range sortedKeys(doc.Components.SecuritySchemes) {
			fmt.Fprintf(&b, "- **%s**: %s\n", k, securityText(doc.Components.SecuritySchemes[k]))
		}
	}

	// Operations, by their first tag, in the document's order of tags.
	byTag := map[string][]operation{}
	count := 0
	for _, p := range sortedKeys(doc.Paths) {
		item := doc.Paths[p]
		shared, _ := item["parameters"].([]any)
		for _, m := range methods {
			op, ok := item[m].(map[string]any)
			if !ok {
				continue
			}
			count++
			if count > maxOperations {
				continue
			}
			tag := "Other"
			if tags, ok := op["tags"].([]any); ok && len(tags) > 0 {
				if t, ok := tags[0].(string); ok && t != "" {
					tag = t
				}
			}
			byTag[tag] = append(byTag[tag], operation{m, p, op, shared})
		}
	}
	var order []string
	described := map[string]string{}
	for _, t := range doc.Tags {
		if _, ok := byTag[t.Name]; ok {
			order = append(order, t.Name)
			described[t.Name] = t.Description
		}
	}
	for _, t := range sortedKeys(byTag) {
		if !contains(order, t) {
			order = append(order, t)
		}
	}
	for _, t := range order {
		fmt.Fprintf(&b, "\n## %s\n", t)
		if d := strings.TrimSpace(described[t]); d != "" {
			b.WriteString("\n" + d + "\n")
		}
		for _, o := range byTag[t] {
			writeOperation(&b, doc, o)
		}
	}
	if count > maxOperations {
		fmt.Fprintf(&b, "\nThe document has %d operations; the first %d are here.\n", count, maxOperations)
	}

	if len(doc.Components.Schemas) > 0 {
		b.WriteString("\n## Shapes\n")
		for i, k := range sortedKeys(doc.Components.Schemas) {
			if i == maxSchemas {
				fmt.Fprintf(&b, "\nThe document has %d shapes; the first %d are here.\n", len(doc.Components.Schemas), maxSchemas)
				break
			}
			writeSchema(&b, k, doc.Components.Schemas[k])
		}
	}

	return manual.Page{
		Path:     Dir + "api",
		Title:    "API",
		Summary:  fmt.Sprintf("Every call %s's API answers: what each takes and what it answers, and the shapes it uses.", name),
		Audience: "member",
		Body:     b.String(),
	}, true
}

func writeOperation(b *strings.Builder, doc openAPI, o operation) {
	fmt.Fprintf(b, "\n### %s %s\n\n", strings.ToUpper(o.method), o.path)
	if s := str(o.op["summary"]); s != "" {
		b.WriteString(s + "\n\n")
	}
	if d := strings.TrimSpace(str(o.op["description"])); d != "" && d != str(o.op["summary"]) {
		b.WriteString(d + "\n\n")
	}
	params := append(append([]any{}, o.shared...), list(o.op["parameters"])...)
	if len(params) > 0 {
		b.WriteString("| Parameter | In | Type | |\n|---|---|---|---|\n")
		for _, raw := range params {
			p := resolveParam(doc, raw)
			if p == nil {
				continue
			}
			req := ""
			if r, _ := p["required"].(bool); r {
				req = "required. "
			}
			fmt.Fprintf(b, "| %s | %s | %s | %s |\n", code(str(p["name"])), str(p["in"]), typeOf(asMap(p["schema"])), cell(req+describe(str(p["description"]))))
		}
		b.WriteString("\n")
	}
	if body := asMap(o.op["requestBody"]); body != nil {
		for _, ct := range sortedKeys(asMapOfMaps(body["content"])) {
			schema := asMap(asMapOfMaps(body["content"])[ct]["schema"])
			fmt.Fprintf(b, "Takes %s, %s.\n\n", code(ct), article(typeOf(schema)))
			break
		}
	}
	if resp := asMapOfMaps(o.op["responses"]); len(resp) > 0 {
		b.WriteString("Answers:\n\n")
		for _, c := range sortedKeys(resp) {
			r := resp[c]
			line := fmt.Sprintf("- **%s**", c)
			if d := str(r["description"]); d != "" {
				line += ": " + d
			}
			for _, ct := range sortedKeys(asMapOfMaps(r["content"])) {
				if t := typeOf(asMap(asMapOfMaps(r["content"])[ct]["schema"])); t != "" {
					line += ", " + article(t)
				}
				break
			}
			b.WriteString(line + "\n")
		}
	}
}

func writeSchema(b *strings.Builder, name string, s map[string]any) {
	fmt.Fprintf(b, "\n### %s\n\n", name)
	if d := strings.TrimSpace(str(s["description"])); d != "" {
		b.WriteString(d + "\n\n")
	}
	props := asMapOfMaps(s["properties"])
	if len(props) == 0 {
		if t := typeOf(s); t != "" {
			fmt.Fprintf(b, "%s.\n", upperFirst(article(t)))
		}
		return
	}
	required := map[string]bool{}
	for _, r := range list(s["required"]) {
		if n, ok := r.(string); ok {
			required[n] = true
		}
	}
	b.WriteString("| Field | Type | |\n|---|---|---|\n")
	for _, k := range sortedKeys(props) {
		note := str(props[k]["description"])
		if required[k] {
			note = strings.TrimSpace("required. " + note)
		}
		if n, _ := props[k]["nullable"].(bool); n {
			if note != "" && !strings.HasSuffix(note, ".") {
				note += "."
			}
			note = strings.TrimSpace(note + " May be null.")
		}
		fmt.Fprintf(b, "| %s | %s | %s |\n", code(k), typeOf(props[k]), cell(note))
	}
}

var bulletRe = regexp.MustCompile(`(?m)^\s*[*-]\s+`)

// describe makes a description fit a table's cell: a list in it, as
// generators write an enum's values, becomes a run of them.
func describe(d string) string {
	if !bulletRe.MatchString(d) {
		return d
	}
	var items []string
	lead := ""
	for i, part := range bulletRe.Split(d, -1) {
		part = strings.TrimSpace(part)
		if i == 0 {
			lead = strings.TrimRight(part, ": ")
			continue
		}
		if part != "" {
			items = append(items, part)
		}
	}
	list := strings.Join(items, ", ")
	if lead == "" {
		return upperFirst(list)
	}
	return lead + ": " + list
}

func resolveParam(doc openAPI, raw any) map[string]any {
	p := asMap(raw)
	if p == nil {
		return nil
	}
	if ref := str(p["$ref"]); ref != "" {
		return doc.Components.Parameters[refName(ref)]
	}
	return p
}

// typeOf says what a schema is, in a few words: a named shape, a list of
// one, or a plain type.
func typeOf(s map[string]any) string {
	if s == nil {
		return ""
	}
	if ref := str(s["$ref"]); ref != "" {
		return refName(ref)
	}
	for _, k := range []string{"oneOf", "anyOf", "allOf"} {
		if parts := list(s[k]); len(parts) > 0 {
			var names []string
			for _, p := range parts {
				if t := typeOf(asMap(p)); t != "" {
					names = append(names, t)
				}
			}
			sep := " or "
			if k == "allOf" {
				sep = " and "
			}
			return strings.Join(names, sep)
		}
	}
	t := str(s["type"])
	if t == "" {
		if ts := list(s["type"]); len(ts) > 0 {
			var names []string
			for _, x := range ts {
				names = append(names, str(x))
			}
			t = strings.Join(names, " or ")
		}
	}
	switch t {
	case "array":
		if inner := typeOf(asMap(s["items"])); inner != "" {
			return "list of " + inner
		}
		return "list"
	case "string":
		if enum := list(s["enum"]); len(enum) > 0 && len(enum) <= 12 {
			var vals []string
			for _, e := range enum {
				vals = append(vals, fmt.Sprint(e))
			}
			return "one of " + strings.Join(vals, ", ")
		}
		if f := str(s["format"]); f != "" {
			return "string (" + f + ")"
		}
	}
	return t
}

func article(t string) string {
	switch {
	case t == "":
		return "a body"
	case strings.HasPrefix(t, "list"), strings.HasPrefix(t, "one of"):
		return t
	case strings.ContainsAny(t[:1], "aeiouAEIOU"):
		return "an " + t
	}
	return "a " + t
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func securityText(s map[string]any) string {
	switch str(s["type"]) {
	case "http":
		if strings.EqualFold(str(s["scheme"]), "bearer") {
			return "a bearer token in the Authorization header"
		}
		return str(s["scheme"]) + " authentication"
	case "apiKey":
		return fmt.Sprintf("a key in the %s %s", str(s["name"]), str(s["in"]))
	case "oauth2", "openIdConnect":
		return "sign-in (" + str(s["type"]) + ")"
	}
	if d := str(s["description"]); d != "" {
		return d
	}
	return str(s["type"])
}

func refName(ref string) string {
	return ref[strings.LastIndex(ref, "/")+1:]
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func list(v any) []any {
	l, _ := v.([]any)
	return l
}

// asMap reads a YAML mapping. One with a key that isn't a string, as
// responses are when their codes go unquoted (200:), decodes as a map of
// anything, and is read with its keys as text.
func asMap(v any) map[string]any {
	switch m := v.(type) {
	case map[string]any:
		return m
	case map[any]any:
		out := make(map[string]any, len(m))
		for k, x := range m {
			out[fmt.Sprint(k)] = x
		}
		return out
	}
	return nil
}

func asMapOfMaps(v any) map[string]map[string]any {
	out := map[string]map[string]any{}
	for k, x := range asMap(v) {
		if m := asMap(x); m != nil {
			out[k] = m
		}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
