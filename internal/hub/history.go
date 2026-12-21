package hub

import (
	"fmt"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/open-alex/alex/internal/history"
)

// The archive is not on any dispatch, context assembly, MCP or approval path.
// The remote spectator endpoint must never disclose the owner's history.
func (h *Hub) historyHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "history is read-only", http.StatusMethodNotAllowed)
		return
	}
	a := h.cfg.History
	if a == nil || !h.historyOwner(r) {
		if r.URL.Path == "/api/v1/history" {
			writeJSON(w, http.StatusOK, map[string]any{"threads": []history.Row{}, "stats": history.Stats{}})
			return
		}
		http.NotFound(w, r)
		return
	}
	switch {
	case r.URL.Path == "/api/v1/history":
		query := r.URL.Query().Get("q")
		if len(query) > 512 {
			http.Error(w, "query too long", http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"threads": a.Rows(query), "stats": a.Stats()})
	case r.URL.Path == "/api/v1/history/records":
		writeJSON(w, http.StatusOK, map[string]any{"files": a.Files, "records": a.Other})
	case strings.HasPrefix(r.URL.Path, "/api/v1/history/files/"):
		file, ok := a.FindFile(strings.TrimPrefix(r.URL.Path, "/api/v1/history/files/"))
		if !ok {
			http.NotFound(w, r)
			return
		}
		b, e := a.FileBytes(file)
		if e != nil {
			http.Error(w, "historical attachment unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": file.Name}))
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Length", strconv.Itoa(len(b)))
		if r.Method == http.MethodGet {
			_, _ = w.Write(b)
		}
	default:
		t := a.Thread(strings.TrimPrefix(r.URL.Path, "/api/v1/history/threads/"))
		if t == nil {
			http.NotFound(w, r)
			return
		}
		ids := map[string]bool{}
		for _, x := range t.Turns {
			for _, id := range x.Files {
				ids[id] = true
			}
		}
		files := []history.File{}
		for _, f := range a.Files {
			if f.Thread == t.ID || ids[f.ID] {
				files = append(files, f)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"thread": t, "files": files})
	}
}

func (h *Hub) historyOwner(r *http.Request) bool {
	return h.ownerWorkspace(r)
}

func historyLabel(row history.Row) string {
	return fmt.Sprintf("旧版 · %s", plainLabel(row.Title, 90))
}
