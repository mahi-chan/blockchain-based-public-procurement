package main

import (
	"embed"
	"io/fs"
)

//go:embed ui web
var uiEmbed embed.FS

func uiFS() fs.FS {
	sub, err := fs.Sub(uiEmbed, "ui")
	if err != nil {
		panic(err) // the directory is embedded at build time
	}
	return sub
}
