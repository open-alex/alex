package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/say"
)

func patrolRoutes(h *Hub, mux *http.ServeMux) {
	// Self-checks never dispatch or approve work.
	mux.HandleFunc("POST /api/v1/rsi/review", func(w http.ResponseWriter, r *http.Request) {
		changePatrolReview(h, w, r)
	})
	mux.HandleFunc("/api/v1/rsi/proposals", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Query().Get("review") == "1" {
			showPatrolReview(h, w, r)
			return
		}
		list, err := h.ListRSIProposals(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"proposals": list})
	})
	mux.HandleFunc("/api/v1/rsi/patrol", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		created, err := h.RunRSIPatrol(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"created": created})
	})
	mux.HandleFunc("/api/v1/rsi/proposals/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		path := strings.TrimPrefix(r.URL.Path, "/api/v1/rsi/proposals/")
		parts := strings.Split(strings.Trim(path, "/"), "/")
		if len(parts) != 2 || parts[1] != "resolve" {
			http.NotFound(w, r)
			return
		}
		var req struct {
			Approved bool   `json:"approved"`
			Resolver string `json:"resolver"`
			Note     string `json:"note"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		p, err := h.ResolveRSIProposal(r.Context(), parts[0], req.Approved, req.Resolver, req.Note)
		if err != nil {
			code := http.StatusBadRequest
			if strings.Contains(err.Error(), "not found") {
				code = http.StatusNotFound
			}
			http.Error(w, err.Error(), code)
			return
		}
		writeJSON(w, http.StatusOK, p)
	})
}

func showPatrolReview(h *Hub, w http.ResponseWriter, r *http.Request) {
	if !h.ownerWorkspace(r) || !onHisPage(h, r) {
		http.Error(w, say.T(ownerOnly), http.StatusForbidden)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	ctx := r.Context()
	h.rsiMu.Lock()
	shown, quiet, err := patrolNotices(ctx, h)
	h.rsiMu.Unlock()
	if err != nil {
		http.Error(w, say.T("暂时无法读取巡检记录。"), http.StatusInternalServerError)
		return
	}
	groups, tracked, err := patrolGroups(ctx, h)
	if err != nil {
		http.Error(w, say.T("暂时无法读取巡检记录。"), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"proposals": shown, "acknowledged": quiet, "failures": groups, "tracked": tracked})
}

var errPatrolChanged = errors.New("patrol changed")

type patrolChange struct {
	Action  string `json:"action"`
	ID      string `json:"id"`
	Version string `json:"version"`
}

func changePatrolReview(h *Hub, w http.ResponseWriter, r *http.Request) {
	var change patrolChange
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&change); err != nil || change.ID == "" || change.Version == "" ||
		!slices.Contains([]string{"record", "acknowledge", "restore"}, change.Action) {
		http.Error(w, say.T("无法识别这次巡检操作。"), http.StatusBadRequest)
		return
	}
	h.rsiMu.Lock()
	id, err := applyPatrolChange(r.Context(), h, change)
	h.rsiMu.Unlock()
	switch {
	case errors.Is(err, errPatrolChanged):
		http.Error(w, say.T("巡检结果已更新，请刷新后再试。"), http.StatusConflict)
	case err != nil:
		http.Error(w, say.T("没有保存这次操作，请重试。"), http.StatusInternalServerError)
	default:
		writeJSON(w, http.StatusOK, map[string]any{"mission_id": id})
	}
}
