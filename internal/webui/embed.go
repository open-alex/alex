package webui

import (
	"embed"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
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
	return pages(sub)
}

func pages(built fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := path.Clean(r.URL.Path)
		name := strings.TrimPrefix(p, "/")
		if stat, err := fs.Stat(built, name); err == nil && !stat.IsDir() {
			send(w, r, built, name)
			return
		}
		// Never swallow API/WS/MCP/health paths as SPA fallback. Nor a part of the page: one that
		// was opened before a release asks for parts by names that are gone, and has to hear that.
		if strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/ws/") || p == "/mcp" || strings.HasPrefix(p, "/mcp/") || p == "/healthz" || strings.HasPrefix(p, "/assets/") {
			http.NotFound(w, r)
			return
		}
		serveIndex(w, built)
	})
}

// send answers with one built file. What is under assets/ is named by what is in it and may be
// kept. A release has the files of the first load next to themselves, compressed as far as they go.
func send(w http.ResponseWriter, r *http.Request, built fs.FS, name string) {
	if strings.HasPrefix(name, "assets/") {
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	}
	if strings.Contains(r.Header.Get("Accept-Encoding"), "br") {
		if small, err := fs.ReadFile(built, name+".br"); err == nil {
			w.Header().Set("Content-Type", mime.TypeByExtension(path.Ext(name)))
			w.Header().Set("Content-Encoding", "br")
			w.Header().Set("Content-Length", strconv.Itoa(len(small)))
			_, _ = w.Write(small)
			return
		}
	}
	http.ServeFileFS(w, r, built, name)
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
	send(w, r, sub, name)
}
