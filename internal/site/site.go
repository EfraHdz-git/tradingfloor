// Package site serves the public landing page and the logo.
package site

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed landing.html scoreboard.html console.html assets
var files embed.FS

// The web app (web/, built by Vite into app/dist). A binary built without it
// serves app/placeholder.html.
//
//go:embed all:app
var app embed.FS

const appCSP = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; " +
	"connect-src 'self'; font-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

// appRoutes serves the web app at /app: hashed assets cached for a year,
// every other path gets index.html (the app routes in the browser).
func appRoutes(mux *http.ServeMux) {
	dist, err := fs.Sub(app, "app/dist")
	index, ierr := fs.ReadFile(app, "app/dist/index.html")
	if err != nil || ierr != nil {
		index, _ = fs.ReadFile(app, "app/placeholder.html")
		dist = nil
	}
	serve := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", appCSP)
		rel := strings.TrimPrefix(path.Clean(r.URL.Path), "/app")
		rel = strings.TrimPrefix(rel, "/")
		if strings.HasPrefix(rel, "assets/") {
			if dist == nil {
				http.NotFound(w, r)
				return
			}
			if _, err := fs.Stat(dist, rel); err != nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			http.ServeFileFS(w, r, dist, rel)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(index)
	}
	mux.HandleFunc("GET /app", serve)
	mux.HandleFunc("GET /app/", serve)
}

// Routes adds / (landing) and /assets/*.
func Routes(mux *http.ServeMux, publicURL string) {
	page, _ := files.ReadFile("landing.html")
	page = []byte(strings.ReplaceAll(string(page), "{{MCP_URL}}", strings.TrimRight(publicURL, "/")+"/mcp"))
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=300")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src 'self'; frame-ancestors 'none'")
		_, _ = w.Write(page)
	})
	board, _ := files.ReadFile("scoreboard.html")
	mux.HandleFunc("GET /scoreboard", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=300")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src 'self'; connect-src 'self'; frame-ancestors 'none'")
		_, _ = w.Write(board)
	})
	console, _ := files.ReadFile("console.html")
	mux.HandleFunc("GET /console", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src 'self'; connect-src 'self'; frame-ancestors 'none'")
		_, _ = w.Write(console)
	})
	mux.Handle("GET /assets/", http.FileServerFS(files))
	appRoutes(mux)
	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/assets/logo.svg", http.StatusMovedPermanently)
	})
}
