package server

import (
	"embed"
)

//go:embed all:ui
var embeddedUI embed.FS
