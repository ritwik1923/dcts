// Package web embeds the built React dashboard (Vite output) so the single Go binary
// serves both the API and the UI (frontend-plan.md §"Backend Changes Required").
// The dist/ directory is produced by `npm run build` in the web/ source tree.
package web

import "embed"

//go:embed all:dist
var DistFS embed.FS
