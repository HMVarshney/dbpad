// Package web embeds the built UI (web/dist) into the dbpad binary.
// Build it first with `pnpm --dir web build`.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var distFiles embed.FS

// Dist returns the built UI with dist/ as its root.
func Dist() fs.FS {
	distRoot, err := fs.Sub(distFiles, "dist")
	if err != nil {
		panic(err)
	}
	return distRoot
}
