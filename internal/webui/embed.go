package webui

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed all:dist
var distFS embed.FS

// Handler serves the embedded React SPA bundle, falling back to index.html
// for client-side routes (/c/*, /missions/*, /nodes, /telemetry).
func Handler() http.Handler {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		return http.NotFoundHandler()
	}
	fileServer := http.FileServer(http.FS(sub))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := path.Clean(r.URL.Path)
		if p == "/" || p == "." {
			serveIndex(w, sub)
			return
		}
		trimmed := strings.TrimPrefix(p, "/")
		if f, err := sub.Open(trimmed); err == nil {
			stat, sErr := f.Stat()
			_ = f.Close()
			if sErr == nil && !stat.IsDir() {
				if strings.HasPrefix(trimmed, "assets/") { // named by what is in it
					w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
				}
				fileServer.ServeHTTP(w, r)
				return
			}
		}
		// Never swallow API/WS/MCP/health paths as SPA fallback.
		if strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/ws/") || p == "/mcp" || strings.HasPrefix(p, "/mcp/") || p == "/healthz" {
			http.NotFound(w, r)
			return
		}
		serveIndex(w, sub)
	})
}

func serveIndex(w http.ResponseWriter, fsys fs.FS) {
	b, err := fs.ReadFile(fsys, "index.html")
	if err != nil {
		http.Error(w, "webui not built", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}

// Review serves only files in the dedicated reader build. No SPA fallback.
func Review(w http.ResponseWriter, r *http.Request, name string) {
	if !fs.ValidPath(name) {
		http.NotFound(w, r)
		return
	}
	sub, err := fs.Sub(distFS, "dist/review")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	http.ServeFileFS(w, r, sub, name)
}
