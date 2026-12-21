// Package site serves the public landing page and the logo.
package site

import (
	"embed"
	"net/http"
	"strings"
)

//go:embed landing.html scoreboard.html console.html assets
var files embed.FS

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
	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/assets/logo.svg", http.StatusMovedPermanently)
	})
}
