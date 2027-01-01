package hub

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// usageOfDay is what each executor used in the last 24 hours. Every page shows it all
// the time, so it is no more than that.
func usageOfDay(h *Hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		used, err := h.store.HarnessUsageSince(r.Context(), h.now().Add(-24*time.Hour))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"by_harness": used})
	}
}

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
