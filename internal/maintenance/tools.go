package maintenance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"gitea.lan/matthew/fog/internal/config"
	"gitea.lan/matthew/fog/internal/downstream"
	"gitea.lan/matthew/fog/internal/store"
)

// tool is one thing the mechanic can do. Every tool is defined here, in Go:
// what it may touch is decided by which tools exist, never by what the model
// is told — a log line that says "deploy now" finds no tool that deploys.
type tool struct {
	name        string
	description string
	properties  map[string]any
	required    []string
	run         func(ctx context.Context, in json.RawMessage) (string, error)
	// untrusted marks a tool whose output quotes what an app or an outsider
	// wrote (logs, errors, traces); its result is fenced as such.
	untrusted bool
}

func (t tool) param() toolParam {
	return toolParam{
		Name:        t.name,
		Description: t.description,
		InputSchema: inputSchema{Properties: t.properties, Required: t.required, Type: "object"},
	}
}

func str(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
func num(desc string) map[string]any { return map[string]any{"type": "integer", "description": desc} }

// fogReadTools are the tools of fog's own MCP server the mechanic may call:
// reads only. The manage tools (start, stop, deploy) are left out, so the
// mechanic can't change a running app at all; that is what a plan is for.
var fogReadTools = map[string]bool{
	"fog_apps_list": true, "fog_app_get": true, "fog_app_logs": true,
	"fog_issues_list": true, "fog_issues_summary": true, "fog_system_status": true,
	"fog_audit_recent": true, "fog_errors_list": true, "fog_error_get": true,
}

// untrustedFogTools quote what apps wrote.
var untrustedFogTools = map[string]bool{"fog_app_logs": true, "fog_errors_list": true, "fog_error_get": true}

// mcpTools turns an MCP session's tools into the mechanic's, keeping those
// keep allows, named with prefix.
func mcpTools(ctx context.Context, cs *mcp.ClientSession, prefix string, keep func(string) bool, untrusted func(string) bool) ([]tool, error) {
	res, err := cs.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		return nil, err
	}
	var out []tool
	for _, t := range res.Tools {
		if !keep(t.Name) {
			continue
		}
		props, required := schemaParts(t.InputSchema)
		name := t.Name
		out = append(out, tool{
			name: prefix + name, description: t.Description, properties: props, required: required,
			untrusted: untrusted(name),
			run: func(ctx context.Context, in json.RawMessage) (string, error) {
				var args map[string]any
				if len(in) > 0 {
					if err := json.Unmarshal(in, &args); err != nil {
						return "", err
					}
				}
				r, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
				if err != nil {
					return "", err
				}
				text := mcpText(r)
				if r.IsError {
					return "", errors.New(text)
				}
				return text, nil
			},
		})
	}
	return out, nil
}

// schemaParts reads properties and required out of a tool's JSON schema,
// whatever Go type the SDK decoded it into.
func schemaParts(schema any) (map[string]any, []string) {
	raw, err := json.Marshal(schema)
	if err != nil {
		return map[string]any{}, nil
	}
	var s struct {
		Properties map[string]any `json:"properties"`
		Required   []string       `json:"required"`
	}
	json.Unmarshal(raw, &s)
	if s.Properties == nil {
		s.Properties = map[string]any{}
	}
	return s.Properties, s.Required
}

func mcpText(r *mcp.CallToolResult) string {
	if r.StructuredContent != nil {
		if b, err := json.Marshal(r.StructuredContent); err == nil {
			return string(b)
		}
	}
	var parts []string
	for _, c := range r.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			parts = append(parts, t.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// connectFog opens an in-memory session to fog's own MCP server.
func connectFog(ctx context.Context, srv *mcp.Server) (*mcp.ClientSession, func(), error) {
	st, ct := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, st, nil)
	if err != nil {
		return nil, nil, err
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "fog-mechanic", Version: config.Version}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		ss.Close()
		return nil, nil, err
	}
	return cs, func() { cs.Close(); ss.Close() }, nil
}

// bearer adds Glass's token to every request of its MCP session.
type bearer struct {
	token string
	base  http.RoundTripper
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if b.token != "" {
		r.Header.Set("Authorization", "Bearer "+b.token)
	}
	return b.base.RoundTrip(r)
}

// connectGlass opens a session to Glass's MCP server. Everything on it is a
// read (Glass's own instructions say so); all of it quotes what apps logged.
func connectGlass(ctx context.Context, url, token string) (*mcp.ClientSession, func(), error) {
	t := &mcp.StreamableClientTransport{Endpoint: url,
		HTTPClient: &http.Client{Timeout: 60 * time.Second, Transport: bearer{token: token, base: http.DefaultTransport}}}
	client := mcp.NewClient(&mcp.Implementation{Name: "fog-mechanic", Version: config.Version}, nil)
	cs, err := client.Connect(ctx, t, nil)
	if err != nil {
		return nil, nil, err
	}
	return cs, func() { cs.Close() }, nil
}

// workspaceTools are the mechanic's hands: reading and changing the case's
// copy of the app's code, running commands in a sandbox with no network,
// and proposing the result as a patch.
func (m *Mechanic) workspaceTools(c *store.Case, ws func(context.Context) (*Workspace, error), proposed *string) []tool {
	type pathIn struct {
		Path string `json:"path"`
		From int    `json:"from"`
		To   int    `json:"to"`
	}
	decode := func(in json.RawMessage, v any) error {
		if err := json.Unmarshal(in, v); err != nil {
			return fmt.Errorf("the tool's input didn't parse: %w", err)
		}
		return nil
	}
	return []tool{
		{name: "ws_list", description: "List the files in the app's code under a directory (\"\" for the root).",
			properties: map[string]any{"path": str("directory, relative to the repository root")},
			run: func(ctx context.Context, in json.RawMessage) (string, error) {
				var p pathIn
				if err := decode(in, &p); err != nil {
					return "", err
				}
				w, err := ws(ctx)
				if err != nil {
					return "", err
				}
				return w.List(ctx, p.Path)
			}},
		{name: "ws_read", description: "Read a file of the app's code, with line numbers; from/to read a range of lines.",
			properties: map[string]any{"path": str("file, relative to the repository root"), "from": num("first line (1-based)"), "to": num("last line")},
			required:   []string{"path"},
			run: func(ctx context.Context, in json.RawMessage) (string, error) {
				var p pathIn
				if err := decode(in, &p); err != nil {
					return "", err
				}
				w, err := ws(ctx)
				if err != nil {
					return "", err
				}
				return w.Read(p.Path, p.From, p.To)
			}},
		{name: "ws_search", description: "Search the app's code with an extended regular expression (git grep).",
			properties: map[string]any{"pattern": str("regular expression"), "path": str("limit to this directory")},
			required:   []string{"pattern"},
			run: func(ctx context.Context, in json.RawMessage) (string, error) {
				var p struct{ Pattern, Path string }
				if err := decode(in, &p); err != nil {
					return "", err
				}
				w, err := ws(ctx)
				if err != nil {
					return "", err
				}
				return w.Search(ctx, p.Pattern, p.Path)
			}},
		{name: "ws_write", description: "Create or replace a whole file in the workspace.",
			properties: map[string]any{"path": str("file, relative to the repository root"), "content": str("the file's full new content")},
			required:   []string{"path", "content"},
			run: func(ctx context.Context, in json.RawMessage) (string, error) {
				var p struct{ Path, Content string }
				if err := decode(in, &p); err != nil {
					return "", err
				}
				w, err := ws(ctx)
				if err != nil {
					return "", err
				}
				return "written", w.Write(p.Path, p.Content)
			}},
		{name: "ws_edit", description: "Replace one exact, unique piece of text in a file.",
			properties: map[string]any{"path": str("file"), "old": str("the exact text to replace; must appear once"), "new": str("its replacement")},
			required:   []string{"path", "old", "new"},
			run: func(ctx context.Context, in json.RawMessage) (string, error) {
				var p struct{ Path, Old, New string }
				if err := decode(in, &p); err != nil {
					return "", err
				}
				w, err := ws(ctx)
				if err != nil {
					return "", err
				}
				return "edited", w.Edit(p.Path, p.Old, p.New)
			}},
		{name: "ws_diff", description: "Show every change made in the workspace so far.",
			properties: map[string]any{},
			run: func(ctx context.Context, _ json.RawMessage) (string, error) {
				w, err := ws(ctx)
				if err != nil {
					return "", err
				}
				return w.Diff(ctx)
			}},
		{name: "ws_run", untrusted: true,
			description: "Run a shell command in a sandbox container over the workspace (/work): the app's declared toolchain image, no network, 10 minutes at most. Use it to run the tests or reproduce the failure.",
			properties:  map[string]any{"command": str("the shell command")},
			required:    []string{"command"},
			run: func(ctx context.Context, in json.RawMessage) (string, error) {
				var p struct{ Command string }
				if err := decode(in, &p); err != nil {
					return "", err
				}
				w, err := ws(ctx)
				if err != nil {
					return "", err
				}
				return w.Run(ctx, p.Command)
			}},
		{name: "propose_patch",
			description: "Finish: propose everything changed in the workspace as one patch to the app, with a subject and a body saying what was wrong, why this fixes it, and how it was checked. The operator reviews it as a plan before anything is deployed. Proposing again replaces the earlier proposal. A change to how the app works (not a fix) is a mod: name it, say its intent in a sentence or two an engineer could re-implement it from, and list the test files that prove it.",
			properties: map[string]any{"subject": str("one line, imperative, like a commit subject"), "body": str("the explanation"),
				"mod": map[string]any{"type": "object", "description": "for a change to how the app works: the mod it belongs to",
					"properties": map[string]any{"name": str("lowercase-with-dashes"), "intent": str("what the mod does and why, so it can be re-made on a new version"),
						"tests": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "paths of the mod's tests"}},
					"required": []string{"name", "intent"}}},
			required: []string{"subject", "body"},
			run: func(ctx context.Context, in json.RawMessage) (string, error) {
				var p struct {
					Subject, Body string
					Mod           *downstream.Mod
				}
				if err := decode(in, &p); err != nil {
					return "", err
				}
				w, err := ws(ctx)
				if err != nil {
					return "", err
				}
				trailers := caseTrailers(m.Store, c)
				if p.Mod == nil && c.Kind == "port" {
					p.Mod = m.portedMod(c)
				}
				if p.Mod != nil {
					if err := downstream.ValidModName(p.Mod.Name); err != nil {
						return "", err
					}
					if strings.TrimSpace(p.Mod.Intent) == "" {
						return "", errors.New("a mod needs its intent")
					}
					trailers = append(trailers, [2]string{"Fog-Mod", p.Mod.Name})
					if err := w.setMod(ctx, *p.Mod); err != nil {
						return "", err
					}
				} else if err := w.clearMod(ctx); err != nil {
					return "", err
				}
				sha, err := w.Commit(ctx, p.Subject, p.Body, trailers)
				if err != nil {
					return "", err
				}
				if err := m.Store.SetCaseProposal(c.ID, sha, w.Base); err != nil {
					return "", err
				}
				*proposed = sha
				return fmt.Sprintf("proposed as %.12s; the operator will review it", sha), nil
			}},
	}
}

// stackTools read the app's local patches and mods: what this box already
// changes, which a new change should know about and a port re-makes.
func (m *Mechanic) stackTools(c *store.Case) []tool {
	repo := func() (*downstream.Repo, error) {
		if r := m.Engine.Builder.Downstream.Get(component(c.App)); r != nil {
			return r, nil
		}
		return nil, errors.New(c.App + " has no local patches")
	}
	return []tool{
		{name: "stack_list", description: "List the app's local patches (oldest first) and its mods with their intent and tests.",
			properties: map[string]any{},
			run: func(ctx context.Context, _ json.RawMessage) (string, error) {
				r, err := repo()
				if err != nil {
					return err.Error(), nil
				}
				patches, err := r.Patches(ctx)
				if err != nil {
					return "", err
				}
				b, _ := json.MarshalIndent(map[string]any{"base": r.Base(ctx), "patches": patches, "mods": r.Mods(ctx)}, "", " ")
				return string(b), nil
			}},
		{name: "stack_show", description: "Show one of the app's local patches as a diff.",
			properties: map[string]any{"sha": str("the patch's commit, from stack_list")}, required: []string{"sha"},
			run: func(ctx context.Context, in json.RawMessage) (string, error) {
				var p struct{ SHA string }
				if err := json.Unmarshal(in, &p); err != nil {
					return "", err
				}
				r, err := repo()
				if err != nil {
					return "", err
				}
				return r.Show(ctx, p.SHA)
			}},
	}
}

// caseTrailers are the trailers a case's patch carries: the case, and the
// error it fixes when it started from one.
func caseTrailers(st *store.Store, c *store.Case) [][2]string {
	t := [][2]string{{"Fog-Case", fmt.Sprint(c.ID)}, {"Upstream-Status", "local"}}
	if id, ok := strings.CutPrefix(c.Source, PatchSourcePrefix); ok {
		t = append(t, [2]string{downstream.TrailerPatch, id})
	}
	if id, ok := strings.CutPrefix(c.Source, "error:"); ok {
		var gid int64
		fmt.Sscan(id, &gid)
		if g, err := st.ErrorGroupByID(gid); err == nil {
			t = append(t, [2]string{"Fixes-Error", "flare:" + g.Fingerprint})
		}
	}
	return t
}
