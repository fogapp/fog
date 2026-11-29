// Package ui embeds the built frontend. Vite builds into dist/app
// (gitignored, wiped by every build); the tracked placeholder at
// dist/index.html keeps the Go tree compiling — and honestly explaining
// itself — when no frontend build has run. The build stores text files as
// name.gz only (spa.Handler serves them). Unknown paths get index.html
// (SPA fallback) so client-side routing works on refresh.
package ui

import (
	"embed"
	"net/http"

	"gitea.lan/matthew/fog/internal/spa"
)

//go:embed all:dist
var distFS embed.FS

func Handler() http.Handler { return spa.FromDist(distFS) }
