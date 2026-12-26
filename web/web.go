// Package web holds the pages of the site. Vite builds them from this directory
// into dist/app. Without that build, as after a plain go build, a stand-in page
// says how to make them, and the API works as always.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// Files returns the built site. built is false for the stand-in, which is an
// index.html alone.
func Files() (files fs.FS, built bool) {
	name := "dist/app"
	if _, err := fs.Stat(dist, name+"/index.html"); err != nil {
		name = "dist"
	}
	files, err := fs.Sub(dist, name)
	if err != nil {
		panic(err) // the name is valid
	}
	return files, name != "dist"
}
