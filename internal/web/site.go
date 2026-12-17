package web

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed assets/*
var assets embed.FS

func Assets() (fs.FS, error) {
	return fs.Sub(assets, "assets")
}

func AssetsHandler() http.Handler {
	assetFS, err := Assets()
	if err != nil {
		panic(err)
	}
	return http.FileServer(http.FS(assetFS))
}

func Page(w http.ResponseWriter, r *http.Request) {
	http.ServeFileFS(w, r, assets, "assets/index.html")
}

func AdminPage(w http.ResponseWriter, r *http.Request) {
	http.ServeFileFS(w, r, assets, "assets/admin.html")
}
