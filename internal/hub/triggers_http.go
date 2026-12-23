package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// taskView is a scheduled task for the page and the command line.
type taskView struct {
	domain.Trigger
	Waiting string    `json:"waiting,omitempty"` // it is time, but something is missing
	LastRun *taskPast `json:"last_run,omitempty"`
}

type taskPast struct {
	Thread domain.ThreadID `json:"thread_id"`
	Status string          `json:"status"` // running, queued, offline, done, failed, interrupted or unknown
	Words  string          `json:"words"`
	At     time.Time       `json:"at"`
}

func showTrigger(ctx context.Context, h *Hub, tr domain.Trigger) (v taskView, err error) {
	now := h.now()
	if goesByClock(tr) && !tr.NextRunAt.After(now) && tr.State.Waits != "" {
		at := tr.NextRunAt.Local().Format("15:04")
		if day := tr.NextRunAt.Local().Format("01-02 "); day != now.Local().Format("01-02 ") {
			at = day + at
		}
		v.Waiting = say.T("该在 %s 跑，先等着：%s。24 小时内会补上", at, tr.State.Waits)
	}
	// Carry the Hub's UTC offset: the page shows this clock time whatever the browser's zone is.
	tr.NextRunAt = tr.NextRunAt.Local()
	tr.Enabled = tr.Enabled && (byClock(tr.Kind) || tr.Kind == "condition")
	v.Trigger = tr
	runs, err := h.store.TriggerRuns(ctx, tr.ID)
	if err != nil || len(runs) == 0 {
		return v, err
	}
	r := runs[0]
	v.LastRun = &taskPast{Thread: r.Thread, Status: r.Status, At: r.At.Local()}
	switch {
	case r.Live:
		th, err := h.store.GetThread(ctx, r.Thread)
		if err != nil {
			return v, err
		}
		v.LastRun.Status, v.LastRun.Words = whereAt(ctx, h, th)
	case r.Status == "done":
		v.LastRun.Words = say.T("做完了")
	case r.Status == "interrupted":
		v.LastRun.Words = say.T("你停下了它")
	case r.Status == "failed":
		v.LastRun.Words, _, _ = stopWords(r.Status, r.Failure)
	default:
		v.LastRun.Status = "unknown"
		v.LastRun.Words, _, _ = stopWords(string(domain.SessionOutcomeUnknown), "")
	}
	return v, nil
}

// readTrigger overlays what the caller sent on tr, as far as it is his to change.
// The rest he may send along as he got it. A field that is misspelt must not pass
// for one that was saved.
func readTrigger(body io.Reader, tr *domain.Trigger) error {
	d := json.NewDecoder(body)
	d.DisallowUnknownFields()
	sent := taskView{Trigger: *tr}
	sent.LastRunAt = nil // or it would be written over in place
	if err := d.Decode(&sent); err != nil {
		return say.Errorf("这个请求读不懂：%w", err)
	}
	tr.Name, tr.Kind, tr.ScheduleExpr, tr.Prompt, tr.Tier, tr.TargetNode = sent.Name, sent.Kind, sent.ScheduleExpr, sent.Prompt, sent.Tier, sent.TargetNode
	tr.Mode, tr.CoalesceKey, tr.ProjectID, tr.Report, tr.Enabled = sent.Mode, sent.CoalesceKey, sent.ProjectID, sent.Report, sent.Enabled
	return nil
}

// canRun refuses a task that no waiting can mend. A device may be away now and
// back in time.
func canRun(ctx context.Context, h *Hub, tr domain.Trigger) error {
	tier := cmp.Or(tr.Tier, defaultTaskTier)
	if !slices.ContainsFunc(h.GetModelTiers(ctx), func(t domain.ModelTier) bool { return t.ID == tier || t.IsDefault && tier == "default" }) {
		return say.Errorf("没有叫「%s」的档位。换一个再保存", tier)
	}
	if to := nodeNamed(ctx, h, tr.TargetNode); to != "" {
		if _, err := h.store.GetNode(ctx, to); errors.Is(err, sql.ErrNoRows) {
			return say.Errorf("没有叫「%s」的设备。换一台再保存", tr.TargetNode)
		}
	}
	return nil
}

// checkTrigger refuses what could not work when it is time.
func checkTrigger(ctx context.Context, h *Hub, tr domain.Trigger) error {
	if !slices.Contains([]string{"", "web", "feishu"}, tr.Report) {
		return say.Errorf("做完后只能选 web（只在网页看）或 feishu（发到飞书私聊），没有 %q", tr.Report)
	}
	if err := canRun(ctx, h, tr); err != nil || tr.ProjectID == "" {
		return err
	}
	var may spots
	if to := nodeNamed(ctx, h, tr.TargetNode); to != "" {
		may = anyOf([]domain.NodeID{to})
	}
	if _, err := inProject(ctx, h, may, tr.ProjectID); !errors.Is(err, ErrNoCapable) { // a device can be away now and back in time
		return err
	}
	return nil
}

// startOver is for a task the owner has changed or turned on. What went wrong
// before was with the one it used to be. Where an answer goes is settled when
// there is one, so a run that goes on is not counted with those before.
func startOver(ctx context.Context, h *Hub, was, tr domain.Trigger) (domain.Trigger, error) {
	runs, err := h.store.TriggerRuns(ctx, was.ID)
	var last, answered int64
	if len(runs) > 0 {
		last = runs[0].Row
	}
	if i := slices.IndexFunc(runs, func(r store.TriggerRun) bool { return !r.Live }); i >= 0 {
		answered = runs[i].Row
	}
	if tr.Enabled || was.Enabled {
		tr.State.Counted, tr.State.Fault, tr.State.Waits, tr.State.Skipped, tr.LastError = last, nil, "", 0, ""
	}
	if tr.ProjectID != was.ProjectID {
		tr.State.Anew = last
	}
	if tr.Report != was.Report {
		tr.State.Told = answered
	}
	return tr, err
}

// ownersOnly tells whether only the owner may deal with a task: it writes to him
// or works in his projects.
func ownersOnly(tr domain.Trigger) bool { return tr.Report == "feishu" || tr.ProjectID != "" }

func refuseGuest(w http.ResponseWriter) {
	http.Error(w, say.T("结果发到飞书的、在项目里跑的定时任务，请在本人网页里设置和运行"), http.StatusForbidden)
}

func triggerRoutes(h *Hub, mux *http.ServeMux) {
	show := func(w http.ResponseWriter, r *http.Request, tr domain.Trigger) {
		v, err := showTrigger(r.Context(), h, tr)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, v)
	}
	save := func(w http.ResponseWriter, r *http.Request, was, tr domain.Trigger) {
		tr, err := startOver(r.Context(), h, was, tr)
		if err == nil {
			err = h.store.UpdateTrigger(r.Context(), tr)
		}
		switch { // one that is off because its time is used up may still wait to run by hand
		case err != nil:
		case was.Enabled && !tr.Enabled:
			err = callOff(context.WithoutCancel(r.Context()), h, tr.ID)
		case strings.TrimSpace(was.CoalesceKey) != strings.TrimSpace(tr.CoalesceKey):
			err = h.store.LeaveLine(r.Context(), tr.ID)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		h.bus.Publish("trigger.updated", map[string]any{"trigger_id": tr.ID})
		show(w, r, tr)
	}

	mux.HandleFunc("/api/v1/triggers", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			list, err := h.store.ListTriggers(r.Context())
			views := make([]taskView, len(list))
			for i := 0; i < len(list) && err == nil; i++ {
				views[i], err = showTrigger(r.Context(), h, list[i])
			}
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"triggers": views})
		case http.MethodPost:
			var req domain.Trigger
			err := readTrigger(r.Body, &req)
			req.State.Guest = !h.ownerWorkspace(r)
			if err == nil && req.State.Guest && ownersOnly(req) {
				refuseGuest(w)
				return
			}
			if err == nil && strings.TrimSpace(req.Kind) == "" {
				err = errors.New("kind required")
			}
			if err == nil {
				err = checkTrigger(r.Context(), h, req)
			}
			if err == nil {
				req.NextRunAt, err = computeInitialNextRun(req.Kind, req.ScheduleExpr, h.now())
			}
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if req.Report == "" {
				req.Report = "web"
				if req.Kind == "once" && !req.State.Guest { // a reminder is no good on a page nobody looks at
					req.Report = "feishu"
				}
			}
			ag, _, err := h.EnsureDefaults(r.Context())
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			req.AgentID = ag.ID
			if req.Name == "" {
				req.Name = req.Kind + ":" + req.ScheduleExpr
			}
			created, err := h.store.CreateTrigger(r.Context(), req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			h.bus.Publish("trigger.updated", map[string]any{"trigger_id": created.ID})
			show(w, r, created)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})

	// The page has no clock of the Hub's own and shows what it would do.
	mux.HandleFunc("GET /api/v1/triggers/next", func(w http.ResponseWriter, r *http.Request) {
		next, err := computeInitialNextRun(r.FormValue("kind"), r.FormValue("expr"), h.now())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"next_run_at": next.Local()})
	})

	mux.HandleFunc("/api/v1/triggers/", func(w http.ResponseWriter, r *http.Request) {
		id, action, _ := strings.Cut(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/triggers/"), "/"), "/")
		tid := domain.TriggerID(id)
		if tid == "" || !slices.Contains([]string{"", "fire", "resume"}, action) || action != "" && r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		if action != "fire" && r.Method != http.MethodGet {
			line := ownTrigger(h, tid)
			line.Lock()
			defer line.Unlock()
		}
		tr, err := h.store.GetTrigger(r.Context(), tid)
		if err != nil {
			http.Error(w, "trigger not found", http.StatusNotFound)
			return
		}
		if tr.Kind == "condition" && r.Method != http.MethodGet {
			http.Error(w, say.T("请在事项进度里处理该等待"), http.StatusConflict)
			return
		}
		was, guest := tr, r.Method != http.MethodGet && !h.ownerWorkspace(r)
		if guest && ownersOnly(tr) {
			refuseGuest(w)
			return
		}
		switch {
		case action == "fire":
			tr, skipped, err := h.FireTriggerByID(r.Context(), tid)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			v, _ := showTrigger(r.Context(), h, tr)
			writeJSON(w, http.StatusOK, map[string]any{"trigger": v, "coalesced": skipped})
		case action == "resume":
			tr.Enabled, tr.PausedByRestore = true, false
			if tr.NextRunAt, err = computeInitialNextRun(tr.Kind, tr.ScheduleExpr, h.now()); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if err = checkTrigger(r.Context(), h, tr); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			save(w, r, was, tr)
		case r.Method == http.MethodGet:
			show(w, r, tr)
		case r.Method == http.MethodPatch || r.Method == http.MethodPut:
			err := readTrigger(r.Body, &tr)
			if err == nil && guest && ownersOnly(tr) {
				refuseGuest(w)
				return
			}
			tr.State.Guest = guest
			if err == nil && (tr.Enabled || tr.Tier != was.Tier || tr.TargetNode != was.TargetNode || tr.ProjectID != was.ProjectID || tr.Report != was.Report) {
				err = checkTrigger(r.Context(), h, tr)
			}
			if err == nil && (tr.Kind != was.Kind || tr.ScheduleExpr != was.ScheduleExpr || tr.Enabled && !was.Enabled) {
				tr.NextRunAt, err = computeInitialNextRun(tr.Kind, tr.ScheduleExpr, h.now())
			}
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			save(w, r, was, tr)
		case r.Method == http.MethodDelete:
			err := callOff(context.WithoutCancel(r.Context()), h, tid)
			if err == nil {
				err = h.store.DeleteTrigger(r.Context(), tid)
			}
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			h.bus.Publish("trigger.updated", map[string]any{"trigger_id": tid, "deleted": true})
			writeJSON(w, http.StatusOK, map[string]any{"deleted": tid})
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})
}
