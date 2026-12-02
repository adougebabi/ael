// Package webui embeds the built dashboard. `npm --prefix web run build`
// writes dist/; the committed placeholder keeps the API-only build working.
package webui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var files embed.FS

// FS returns the dashboard files rooted at dist.
func FS() fs.FS {
	sub, err := fs.Sub(files, "dist")
	if err != nil {
		panic(err)
	}
	return sub
}
