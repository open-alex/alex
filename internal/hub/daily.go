package hub

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

const dailyEnabledKey = "daily-enabled"

type dailyView struct {
	Enabled bool                 `json:"enabled"`
	Report  *store.DailyFeedback `json:"report,omitempty"`
}

// Neither a CLI principal nor a program acting for the owner may read this.
// A read never persists a report, marks messages as seen, or starts a task.
func (h *Hub) dailyFeedback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.ownerBrowserRequest(r) || r.Header.Get("Authorization") != "" || r.Header.Get("X-Alex-Principal") != "" || r.Header.Get("X-Alex-Principal-Token") != "" || !byHisHand(h, r) {
		http.Error(w, say.T("请在本人网页查看用量明细"), http.StatusForbidden)
		return
	}
	ctx := r.Context()
	unavailable := func() {
		http.Error(w, say.T("每日反馈暂时无法读取，请稍后重试"), http.StatusInternalServerError)
	}
	if r.Method == http.MethodPut {
		var body struct {
			Enabled *bool `json:"enabled"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&body) != nil || body.Enabled == nil || decoder.Decode(&struct{}{}) != io.EOF {
			http.Error(w, say.T("请确认是否开启每日反馈"), http.StatusBadRequest)
			return
		}
		var err error
		if *body.Enabled {
			err = h.store.SetSystemState(ctx, dailyEnabledKey, "1")
		} else {
			_, err = h.store.TakeSystemState(ctx, dailyEnabledKey, "1")
		}
		if err != nil {
			unavailable()
			return
		}
		writeJSON(w, http.StatusOK, dailyView{Enabled: *body.Enabled})
		return
	}
	state, err := h.store.GetSystemState(ctx, dailyEnabledKey)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		unavailable()
		return
	}
	if state != "1" {
		writeJSON(w, http.StatusOK, dailyView{})
		return
	}
	report, err := h.store.OwnerDaily(ctx, h.now().Local(), h.cfg.DefaultAgent, feishuOwnerBinding(h.GetFeishuConfig(ctx)))
	if err != nil {
		unavailable()
		return
	}
	for _, list := range [][]store.DailyTopic{report.Recent, report.Repeated, report.Failures} {
		for i := range list {
			list[i].Title = plainLabel(feishu.CleanThreadTitle(list[i].Title), 120)
		}
	}
	for i := range report.Premises {
		report.Premises[i].Title = plainLabel(feishu.CleanThreadTitle(report.Premises[i].Title), 120)
	}
	for i := range report.Inactive {
		report.Inactive[i].Title = plainLabel(report.Inactive[i].Title, 120)
	}
	// A concurrent turn-off takes priority over a slow read.
	if state, err = h.store.GetSystemState(ctx, dailyEnabledKey); err != nil || state != "1" {
		writeJSON(w, http.StatusOK, dailyView{})
		return
	}
	writeJSON(w, http.StatusOK, dailyView{Enabled: true, Report: &report})
}
