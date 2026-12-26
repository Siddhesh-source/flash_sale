package railapi

import (
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/Siddhesh-source/tatkal-booking-engine/web"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

// The app draws every page below from its address, so each of them survives a
// reload. The rush page stands alone, because it also plays a recording from a
// site without a server.
var appPages = []string{"/search", "/trains", "/trains/{id}", "/book/{id}", "/tickets/{ref}", "/trips", "/account"}

func pages(r chi.Router) {
	files, built := web.Files()
	page := func(name string) http.HandlerFunc {
		if !built {
			name = "index.html"
		}
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-cache") // it names the newest scripts
			http.ServeFileFS(w, r, files, name)
		}
	}
	r = r.With(middleware.Compress(5, "text/html", "text/css", "text/javascript"))
	r.Get("/", oldAddress)
	r.Get("/book", oldAddress)
	for _, address := range appPages {
		r.Get(address, page("index.html"))
	}
	r.Get("/trips", oldTrip(page("index.html")))
	r.Get("/rush", page("rush.html"))
	r.Handle("/assets/*", assets(files))
}

// assets have their content's hash in their name, so a browser never needs to
// ask for one again.
func assets(files fs.FS) http.HandlerFunc {
	serve := http.FileServerFS(files)
	return func(w http.ResponseWriter, r *http.Request) {
		if info, err := fs.Stat(files, strings.TrimPrefix(path.Clean(r.URL.Path), "/")); err != nil || info.IsDir() {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		serve.ServeHTTP(w, r)
	}
}

// oldAddress keeps links working that were made before each page had its own
// address: /?run=, /?from=&to= and /book?run=.
func oldAddress(w http.ResponseWriter, r *http.Request) {
	asks := r.URL.Query()
	to := "/search"
	if run := asks.Get("run"); run != "" {
		asks.Del("run")
		to = "/book/" + url.PathEscape(run)
	} else if asks.Has("from") && asks.Has("to") {
		to = "/trains"
	} else {
		asks = nil
	}
	if len(asks) > 0 {
		to += "?" + asks.Encode()
	}
	http.Redirect(w, r, to, http.StatusFound)
}

// oldTrip sends /trips?id= to the ticket's own address.
func oldTrip(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if id := r.URL.Query().Get("id"); id != "" {
			http.Redirect(w, r, "/tickets/"+url.PathEscape(id), http.StatusFound)
			return
		}
		next(w, r)
	}
}

// ownPage keeps the way back on our own pages. Anything else goes to the
// account page, so a link to us can never send someone elsewhere.
func ownPage(next string) string {
	u, err := url.Parse(next)
	if err != nil || u.IsAbs() || u.Host != "" || u.User != nil || path.Clean(u.Path) != u.Path || !isPage(u.Path) {
		return "/account"
	}
	if u.RawQuery == "" {
		return u.EscapedPath()
	}
	return u.EscapedPath() + "?" + u.Query().Encode()
}

func isPage(address string) bool {
	if address == "/" || address == "/book" {
		return true
	}
	parts := strings.Split(address, "/")
	return slices.ContainsFunc(appPages, func(p string) bool {
		pattern := strings.Split(p, "/")
		return len(pattern) == len(parts) && pattern[1] == parts[1]
	})
}
