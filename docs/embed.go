// Package docs is fog's own documentation, built into fogd so the docs it
// serves are always the ones for the version running (docs/docs-contract.md).
package docs

import "embed"

// FS is every page at the top of docs/. Proposals and design notes are
// left out by whoever reads it, by name.
//
//go:embed *.md
var FS embed.FS
