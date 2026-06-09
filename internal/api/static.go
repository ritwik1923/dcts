package api

import (
	"io/fs"
	"net/http"
	"strings"

	"dcts/internal/web"
)

// spa serves the embedded React build. Real files are served directly; any unknown
// path falls back to index.html so client-side routing works (frontend-plan.md).
func spa() http.Handler {
	sub, err := fs.Sub(web.DistFS, "dist")
	if err != nil {
		panic(err) // dist is embedded at compile time; absence is a build error
	}
	fileServer := http.FileServer(http.FS(sub))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p == "" {
			p = "index.html"
		}
		if f, err := sub.Open(p); err == nil {
			f.Close()
			fileServer.ServeHTTP(w, r)
			return
		}
		// SPA fallback: serve index.html for unmatched routes.
		r.URL.Path = "/"
		fileServer.ServeHTTP(w, r)
	})
}

// cors permits the Vite dev server (separate origin) to call the API; harmless in
// the embedded single-origin deployment (frontend-plan.md §CORS).
func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
