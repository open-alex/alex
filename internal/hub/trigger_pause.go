package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

const triggersPausedKey = "triggers-paused"

// triggersPaused tells whether the owner has stopped all scheduled tasks at once. That
// is kept apart from the switch of each, so they are as they were when they go on. What
// he asked Alex to wait for is no scheduled task and goes on meanwhile.
func triggersPaused(ctx context.Context, h *Hub) (bool, error) {
	v, err := h.store.GetSystemState(ctx, triggersPausedKey)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return v != "", err
}

func pauseTriggers(ctx context.Context, h *Hub, pause bool) error {
	line := inLine(h, triggersPausedKey)
	line.Lock()
	defer line.Unlock()
	was, err := triggersPaused(ctx, h)
	if err != nil || was == pause {
		return err
	}
	value := ""
	if pause {
		value = h.now().UTC().Format("2006-01-02T15:04:05Z")
	} else {
		// They are still held here. If this breaks off, the next try goes on with it.
		list, err := h.store.ListSchedules(ctx)
		if err != nil {
			return err
		}
		for _, tr := range list {
			if err := skipPaused(ctx, h, tr.ID); err != nil {
				return err
			}
		}
	}
	if err := h.store.SetSystemState(ctx, triggersPausedKey, value); err != nil {
		return err
	}
	h.bus.Publish("trigger.updated", map[string]any{"paused": pause})
	return nil
}

// skipPaused lets go of the time a task came due for while all were stopped. One that
// comes round again waits for its next time. One for a single time is over, and says so.
func skipPaused(ctx context.Context, h *Hub, id domain.TriggerID) error {
	line := ownTrigger(h, id)
	line.Lock()
	defer line.Unlock()
	tr, err := h.store.GetTrigger(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	now := h.now()
	if err != nil || !goesByClock(tr) || tr.NextRunAt.After(now) {
		return err
	}
	if tr.Kind == "once" {
		tr = didNotRun(tr, "missed", say.T("那时定时任务全部暂停着"), now)
		tr.Enabled = false
	} else if next, err := computeInitialNextRun(tr.Kind, tr.ScheduleExpr, now); err == nil { // or it says so when it is due
		tr.NextRunAt, tr.State.Waits = next, ""
	}
	return h.store.UpdateTrigger(ctx, tr)
}

func triggerPauseRoutes(h *Hub, mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/triggers/paused", func(w http.ResponseWriter, r *http.Request) {
		paused, err := triggersPaused(r.Context(), h)
		if err != nil {
			refuseWith(w, err, http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"paused": paused})
	})
	mux.HandleFunc("PUT /api/v1/triggers/paused", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Paused *bool `json:"paused"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Paused == nil {
			http.Error(w, say.T("请写明 paused 是 true 还是 false"), http.StatusBadRequest)
			return
		}
		if err := pauseTriggers(context.WithoutCancel(r.Context()), h, *req.Paused); err != nil {
			refuseWith(w, err, http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"paused": *req.Paused})
	})
}
