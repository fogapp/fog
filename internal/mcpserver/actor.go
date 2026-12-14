// Who a tool call is acting as. Each MCP token is named for the client
// holding it, and that name rides the request context from the auth layer
// down to the audit log — so "restart Jellyfin" reads as mcp:claude-code or
// mcp:openclaw, not as an anonymous "mcp" shared by every connected client.
package mcpserver

import (
	"context"

	"gitea.lan/matthew/fog/internal/store"
)

type actorCtxKey struct{}

// callerToken is what a tool may know about the token behind its call.
type callerToken struct {
	name            string
	canReadAllFiles bool
	canMaintain     bool
}

// ActorPrefix marks every MCP-made change in the audit log. Kept as a prefix
// (mcp:<token name>) so a filter on "mcp" still finds all of them.
const ActorPrefix = "mcp"

// WithToken labels ctx with the token that authenticated the request.
// server.mcpAuthed calls this; tools read it back with actorFor, so none
// has to look the token up again.
func WithToken(ctx context.Context, tok *store.MCPToken) context.Context {
	if tok == nil || tok.Name == "" {
		return ctx
	}
	return context.WithValue(ctx, actorCtxKey{}, callerToken{name: tok.Name, canReadAllFiles: tok.CanReadAllFiles, canMaintain: tok.CanMaintain})
}

func tokenFor(ctx context.Context) (callerToken, bool) {
	t, ok := ctx.Value(actorCtxKey{}).(callerToken)
	return t, ok
}

// actorFor is the audit identity for this call. An unlabelled context — a
// direct handler test, a caller that bypassed mcpAuthed — is still honestly
// "some MCP client", so it degrades to the bare prefix rather than lying
// about which one.
func actorFor(ctx context.Context) string { return Actor(ctx) }

// Actor is actorFor for tools registered outside this package (fogd's
// Maintenance tools, which live beside the handlers they share).
func Actor(ctx context.Context) string {
	if t, ok := tokenFor(ctx); ok {
		return ActorPrefix + ":" + t.name
	}
	return ActorPrefix
}

// canReadAllFiles reports whether the calling token's Drive tools reach
// Apps/ and dotfiles. An unlabelled context never does: the narrow reach is
// the default, and a caller that skipped mcpAuthed has proved nothing.
func canReadAllFiles(ctx context.Context) bool {
	t, ok := tokenFor(ctx)
	return ok && t.canReadAllFiles
}

// CanMaintain reports whether the calling token's Maintenance tools may
// change what an app runs. As with Drive, an unlabelled context never may:
// the Maintenance mechanic's own in-memory session carries no token, and a
// caller that skipped mcpAuthed has proved nothing.
func CanMaintain(ctx context.Context) bool {
	t, ok := tokenFor(ctx)
	return ok && t.canMaintain
}
