package hub

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

func tierRoutes(h *Hub, mux *http.ServeMux) {
	mux.HandleFunc("/api/v1/tiers", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, http.StatusOK, tiersPage(r.Context(), h))
	})

	mux.HandleFunc("PATCH /api/v1/tiers/choices", modelChoiceHandler(h))
	mux.HandleFunc("/api/v1/tiers/", func(w http.ResponseWriter, r *http.Request) {
		tierID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/tiers/"), "/")
		if tierID == "" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPut && r.Method != http.MethodPatch {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var patch domain.ModelTier
		if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		tiers, err := h.UpdateModelTier(r.Context(), tierID, patch)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"tiers": spoken(tiers)})
	})
}
