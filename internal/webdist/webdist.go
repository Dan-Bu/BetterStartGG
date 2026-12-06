// Package webdist embeds the built Angular app.
//
// scripts/build.mjs copies web/dist/web/browser into ./dist before `go build`.
// Without a UI build, a placeholder page is served instead.
package webdist

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var files embed.FS

// FS returns the embedded UI files rooted at the app's index.html.
func FS() fs.FS {
	sub, err := fs.Sub(files, "dist")
	if err != nil {
		panic(err)
	}
	return sub
}

// Built reports whether a UI build was embedded.
func Built() bool {
	_, err := fs.Stat(FS(), "index.html")
	return err == nil
}
