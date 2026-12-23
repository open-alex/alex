package hub

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

func triggerRoutes(h *Hub, mux *http.ServeMux) {
	mux.HandleFunc("/api/v1/triggers", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			list, err := h.store.ListTriggers(r.Context())
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			for i := range list {
				// Carry the Hub's UTC offset: the page shows this clock time whatever the browser's zone is.
				list[i].NextRunAt = list[i].NextRunAt.Local()
				list[i].Enabled = list[i].Enabled && (byClock(list[i].Kind) || list[i].Kind == "condition")
			}
			writeJSON(w, http.StatusOK, map[string]any{"triggers": list})
		case http.MethodPost:
			var req domain.Trigger
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Kind) == "" {
				http.Error(w, "kind required", http.StatusBadRequest)
				return
			}
			ag, _, err := h.EnsureDefaults(r.Context())
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			req.AgentID = ag.ID
			nextRun, err := computeInitialNextRun(req.Kind, req.ScheduleExpr, h.now())
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			req.NextRunAt = nextRun
			if req.Name == "" {
				req.Name = req.Kind + ":" + req.ScheduleExpr
			}
			created, err := h.store.CreateTrigger(r.Context(), req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			h.bus.Publish("trigger.updated", map[string]any{"trigger_id": created.ID})
			writeJSON(w, http.StatusOK, created)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})

	mux.HandleFunc("/api/v1/triggers/", func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/api/v1/triggers/")
		parts := strings.Split(strings.Trim(path, "/"), "/")
		if len(parts) == 0 || parts[0] == "" {
			http.NotFound(w, r)
			return
		}
		tid := domain.TriggerID(parts[0])
		if r.Method != http.MethodGet {
			if tr, e := h.store.GetTrigger(r.Context(), tid); e == nil && tr.Kind == "condition" {
				http.Error(w, say.T("请在事项进度里处理该等待"), http.StatusConflict)
				return
			}
		}
		if len(parts) == 1 {
			switch r.Method {
			case http.MethodGet:
				tr, err := h.store.GetTrigger(r.Context(), tid)
				if err != nil {
					http.Error(w, "trigger not found", http.StatusNotFound)
					return
				}
				writeJSON(w, http.StatusOK, tr)
			case http.MethodPatch, http.MethodPut:
				existing, err := h.store.GetTrigger(r.Context(), tid)
				if err != nil {
					http.Error(w, "trigger not found", http.StatusNotFound)
					return
				}
				was := existing
				var patch struct {
					Name         *string `json:"name"`
					Kind         *string `json:"kind"`
					ScheduleExpr *string `json:"schedule_expr"`
					Prompt       *string `json:"prompt"`
					Tier         *string `json:"tier"`
					TargetNode   *string `json:"target_node"`
					Mode         *string `json:"mode"`
					CoalesceKey  *string `json:"coalesce_key"`
					Enabled      *bool   `json:"enabled"`
				}
				if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
					http.Error(w, "invalid json", http.StatusBadRequest)
					return
				}
				if patch.Name != nil {
					existing.Name = *patch.Name
				}
				if patch.Kind != nil {
					existing.Kind = *patch.Kind
				}
				if patch.ScheduleExpr != nil {
					existing.ScheduleExpr = *patch.ScheduleExpr
				}
				if patch.Prompt != nil {
					existing.Prompt = *patch.Prompt
				}
				if patch.Tier != nil {
					existing.Tier = *patch.Tier
				}
				if patch.TargetNode != nil {
					existing.TargetNode = *patch.TargetNode
				}
				if patch.Mode != nil {
					existing.Mode = *patch.Mode
				}
				if patch.CoalesceKey != nil {
					existing.CoalesceKey = *patch.CoalesceKey
				}
				if patch.Enabled != nil {
					existing.Enabled = *patch.Enabled
				}
				if existing.Kind != was.Kind || existing.ScheduleExpr != was.ScheduleExpr || existing.Enabled && !was.Enabled {
					if existing.NextRunAt, err = computeInitialNextRun(existing.Kind, existing.ScheduleExpr, h.now()); err != nil {
						http.Error(w, err.Error(), http.StatusBadRequest)
						return
					}
				}
				if err := h.store.UpdateTrigger(r.Context(), existing); err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				h.bus.Publish("trigger.updated", map[string]any{"trigger_id": tid})
				writeJSON(w, http.StatusOK, existing)
			case http.MethodDelete:
				if err := h.store.DeleteTrigger(r.Context(), tid); err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				h.bus.Publish("trigger.updated", map[string]any{"trigger_id": tid, "deleted": true})
				writeJSON(w, http.StatusOK, map[string]any{"deleted": tid})
			default:
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			}
			return
		}
		if len(parts) == 2 && parts[1] == "fire" && r.Method == http.MethodPost {
			tr, coalesced, err := h.FireTriggerByID(r.Context(), tid)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"trigger": tr, "coalesced": coalesced})
			return
		}
		if len(parts) == 2 && parts[1] == "resume" && r.Method == http.MethodPost {
			tr, err := h.store.GetTrigger(r.Context(), tid)
			if err != nil {
				http.Error(w, "trigger not found", http.StatusNotFound)
				return
			}
			tr.Enabled, tr.PausedByRestore = true, false
			if tr.NextRunAt, err = computeInitialNextRun(tr.Kind, tr.ScheduleExpr, h.now()); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if err := h.store.UpdateTrigger(r.Context(), tr); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			h.bus.Publish("trigger.updated", map[string]any{"trigger_id": tid})
			writeJSON(w, http.StatusOK, tr)
			return
		}
		http.NotFound(w, r)
	})
}
