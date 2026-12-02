package dashboard

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed dist
var distFS embed.FS

// ServeIndex writes the embedded React workflow dashboard HTML shell.
func ServeIndex(w http.ResponseWriter, _ *http.Request) {
	indexHTML, err := distFS.ReadFile("dist/index.html")
	if err != nil {
		http.Error(w, "dashboard index not found", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(indexHTML)
}

// AssetsHandler serves embedded hashed CSS and JS assets built by Vite under /assets/.
func AssetsHandler() http.Handler {
	sub, err := fs.Sub(distFS, "dist/assets")
	if err != nil {
		return http.NotFoundHandler()
	}
	fileServer := http.StripPrefix("/assets/", http.FileServer(http.FS(sub)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		fileServer.ServeHTTP(w, r)
	})
}

// RegisterRoutes mounts the dashboard shell and static assets on mux.
func RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /{$}", ServeIndex)
	mux.HandleFunc("GET /dashboard", ServeIndex)
	mux.Handle("GET /assets/", AssetsHandler())
}
