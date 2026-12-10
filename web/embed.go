// Package web embeds the built Ember single-page app into the koroku binary.
package web

import (
	"embed"
	"io/fs"
)

// dist holds what `make web` writes to embedded/: the output of `pnpm build`
// with its text files gzip-compressed as <name>.gz. Only a placeholder is
// tracked in git, so a binary built without running `make web` serves no UI.
//
//go:embed all:embedded
var dist embed.FS

// Dist returns the built frontend with index.html (or index.html.gz) at the
// root.
func Dist() fs.FS {
	sub, err := fs.Sub(dist, "embedded")
	if err != nil {
		// Unreachable: "embedded" is a valid path and is always embedded.
		panic(err)
	}
	return sub
}
