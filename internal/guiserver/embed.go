package guiserver

import "embed"

//go:embed all:webdist
var embeddedWebFS embed.FS
