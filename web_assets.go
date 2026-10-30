package main

import (
	"embed"
	"io/fs"
)

// The frontend must be built into web/dist first; this build fails without it.
//
//go:embed all:web/dist
var webDist embed.FS

func frontendFS() (fs.FS, error) {
	return fs.Sub(webDist, "web/dist")
}
