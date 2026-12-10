// Package webui embeds the compiled React + Vite Web UI bundle for single-binary distribution.
package webui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var rawFS embed.FS

// Assets returns the embedded dist/ filesystem rooted at index.html.
func Assets() fs.FS {
	sub, err := fs.Sub(rawFS, "dist")
	if err != nil {
		panic("webui.Assets: invalid embedded dist directory: " + err.Error())
	}
	return sub
}
