package guiserver

import (
	"embed"
	"io/fs"
)

//go:embed all:webdist
var embeddedWebFS embed.FS

// EmbeddedWebFS returns the compiled web GUI assets sub-filesystem for reuse by native desktop shells.
func EmbeddedWebFS() fs.FS {
	sub, err := fs.Sub(embeddedWebFS, "webdist")
	if err != nil {
		return embeddedWebFS
	}
	return sub
}
