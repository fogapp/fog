// Package mcpserver is fogd's MCP (Model Context Protocol) surface: a
// streamable-HTTP server that lets an AI client manage the box — app
// statuses and lifecycle, logs, the issues inbox, update checks — through
// the same service layer the web UI uses. Read plus safe-manage only:
// nothing destructive (delete, restore, reboot, self-update, exec) is
// exposed here; those stay behind the UI. fogd adds Maintenance's tools to
// this server from package server (server/mcp_maintenance.go).
//
// Auth is the operator's MCP bearer token, enforced by the HTTP layer
// (server.mcpAuthed) before a request ever reaches this handler. Two rights
// beyond that are per token and off unless the operator chose them at
// creation: Drive reads that reach Apps/ and dotfiles (tools_files.go), and
// Maintenance changes to what an app runs (CanMaintain). They ride the
// context (actor.go).
package mcpserver

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"runtime/debug"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/config"
	"gitea.lan/matthew/fog/internal/dockerx"
	"gitea.lan/matthew/fog/internal/files"
	"gitea.lan/matthew/fog/internal/issues"
	"gitea.lan/matthew/fog/internal/metrics"
	"gitea.lan/matthew/fog/internal/store"
	"gitea.lan/matthew/fog/internal/updates"
)

// Deps mirrors server.Deps for the subsystems the tools touch. Everything
// but Store and Log may be nil (tests, partial wiring); each tool guards
// what it needs and reports a plain error instead of panicking.
type Deps struct {
	Store   *store.Store
	Engine  *apps.Engine
	Docker  *dockerx.Client
	Issues  *issues.Scanner
	Updates *updates.Checker
	Metrics *metrics.Sampler
	// Files is fog's own file tree; nil means the files tools report
	// themselves unavailable.
	Files *files.Manager
	Log   *slog.Logger
}

type server struct {
	Deps
}

// Handler serves an MCP server over streamable HTTP, as fogd mounts it.
// Stateless + JSON responses: every call is a self-contained POST, so there
// are no long-lived streams to reason about during shutdown and no session
// table to leak.
func Handler(srv *mcp.Server, log *slog.Logger) http.Handler {
	return mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, Logger: log},
	)
}

// NewServer is the MCP server itself, every tool registered, for a caller
// in fogd that talks to it over an in-memory transport — the Maintenance
// mechanic reads fog through the same tools any client gets.
func NewServer(deps Deps) *mcp.Server {
	s := &server{deps}
	srv := mcp.NewServer(&mcp.Implementation{Name: "fog", Version: config.Version}, &mcp.ServerOptions{Instructions: instructions})
	s.addReadTools(srv)
	s.addManageTools(srv)
	s.addFilesTools(srv)
	s.addErrorTools(srv)
	return srv
}

// instructions are what an agent is told before its first call. Most of
// it is where the manuals are, because every app's is laid out the same
// way (docs/docs-contract.md): the index is the same for every server and
// every version, so it can be said here once, and a short index the agent
// always has does more than docs it has to think to look for.
const instructions = `Fog runs this household's apps: it deploys them, signs people in to them, backs them up and connects them to each other. These tools read and manage fog and its apps.

Before changing an app, read its manual. fog_docs_search searches every manual and fog's own pages; fog_docs_read reads a page, or one section of it. Every app's manual has the same places:
- overview: what it is and how it fits with the other apps
- troubleshooting: symptoms, why, and the fix; search it first when something is wrong
- tasks/...: how to do things in it
- reference/running, reference/environment, reference/fog: how fog runs it, what it is given, and what it is connected to, written by fog from what it runs now
- reference/api: its API, when it has one
Not every app has written the first three; every app has the reference. Fog's own pages are the manual called fog.

A page says which commit it was read from; it describes the version running. If what a page says doesn't match what you find, say so with fog_docs_report, and say what is true instead.`

var (
	errNoEngine  = errors.New("the app engine is not available")
	errNoDocker  = errors.New("docker is not available")
	errNoIssues  = errors.New("the issues scanner is not running")
	errNoUpdates = errors.New("the update checker is not available")
)

// detach runs tool-initiated work that outlives the call (deploys, sweeps)
// with its own generous deadline and a recover wrapper — the panic story
// from server.goSafe, which this package can't reach.
func (s *server) detach(task string, fn func(ctx context.Context)) {
	go func() {
		defer func() {
			if v := recover(); v != nil {
				s.Log.Error("panic in mcp background task",
					"task", task, "panic", v, "stack", string(debug.Stack()))
			}
		}()
		// Same ceiling as the UI's detached deploys (deployCtx): generous
		// enough for slow image pulls, bounded so nothing leaks forever.
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		fn(ctx)
	}()
}
