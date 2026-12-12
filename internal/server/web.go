package server

import (
	"embed"
	"net/http"
)

//go:embed web/index.html web/app.js web/style.css
var webFS embed.FS

// webRoutes serves the small page to queue a label from a phone. The three files are
// static and carry no secret: the token is typed in the page and kept in the browser.
func (s *Server) webRoutes(m *http.ServeMux) {
	serve := func(file, ctype string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			b, err := webFS.ReadFile("web/" + file)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", ctype)
			w.Write(b)
		}
	}
	m.HandleFunc("GET /{$}", serve("index.html", "text/html; charset=utf-8"))
	m.HandleFunc("GET /app.js", serve("app.js", "text/javascript; charset=utf-8"))
	m.HandleFunc("GET /style.css", serve("style.css", "text/css; charset=utf-8"))
}
