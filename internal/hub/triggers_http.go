package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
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
	When    string    `json:"when"`              // when it goes off, in words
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
	past, err := h.store.TriggerPast(ctx, tr.ID)
	if err != nil {
		return v, err
	}
	runs := past.Runs
	waits, err := waitsToBegin(ctx, h, tr, past)
	if err != nil {
		return v, err
	}
	if tr, err = triedAgain(ctx, h, tr, runs); err != nil {
		return v, err
	}
	now := h.now()
	paused, err := triggersPaused(ctx, h)
	if err != nil {
		return v, err
	}
	if goesByClock(tr) && !tr.NextRunAt.After(now) && tr.State.Waits != "" && !paused {
		at := tr.NextRunAt.Local().Format("15:04")
		if day := tr.NextRunAt.Local().Format("01-02 "); day != now.Local().Format("01-02 ") {
			at = day + at
		}
		v.Waiting = say.T("该在 %s 跑，先等着：%s。24 小时内会补上", at, tr.State.Waits)
	}
	// Carry the Hub's UTC offset: the page shows this clock time whatever the browser's zone is.
	tr.NextRunAt = tr.NextRunAt.Local()
	tr.Enabled = tr.Enabled && (byClock(tr.Kind) || tr.Kind == "condition")
	if tr.Kind == "once" { // its time is used up, but there may still be something to turn off
		on := func(run domain.MessageID) bool { return tr.State.Retry != domain.TriggerRetry{Run: run, Over: true} }
		tr.Enabled = tr.Enabled || waits != nil && on(waits.run) || len(runs) > 0 && runs[0].Live && on(runs[0].Message)
	}
	v.Trigger, v.When = tr, sayPlan(tr, now)
	if tr.Action == domain.Remind {
		if tr.LastRunAt != nil {
			v.LastRun = &taskPast{Thread: tr.Thread, Status: "done", Words: say.T("提醒过了"), At: tr.LastRunAt.Local()}
		}
		return v, nil
	}
	if waits != nil {
		v.LastRun = &waits.taskPast
		return v, nil
	}
	if len(runs) == 0 {
		return v, nil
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
		if r.Said != taskSays(tr, nil).Prompt {
			v.LastRun.Words = say.T("%s，这次按原来的内容跑", v.LastRun.Words)
		}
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
// for one that was saved. Whether the task is to be on is left to the caller, and nil
// if nothing is said about that.
func readTrigger(body io.Reader, tr *domain.Trigger) (on *bool, err error) {
	d := json.NewDecoder(body)
	d.DisallowUnknownFields()
	var sent struct {
		taskView
		Enabled *bool `json:"enabled"`
	}
	sent.Trigger = *tr
	sent.LastRunAt = nil // or it would be written over in place
	if err := d.Decode(&sent); err != nil {
		return nil, say.Errorf("这个请求读不懂：%w", err)
	}
	tr.Name, tr.Kind, tr.ScheduleExpr, tr.Prompt, tr.Tier, tr.TargetNode = sent.Name, sent.Kind, sent.ScheduleExpr, sent.Prompt, sent.Tier, sent.TargetNode
	tr.Mode, tr.CoalesceKey, tr.ProjectID, tr.Report = sent.Mode, sent.CoalesceKey, sent.ProjectID, sent.Report
	if tr.ID == "" {
		tr.MissionID = sent.MissionID
	}
	return sent.Enabled, nil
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
	if !slices.Contains([]string{"", "web", "feishu"}, tr.Report) && (tr.Report != domain.ReportBack || tr.AskedIn == "") {
		return say.Errorf("做完后只能选 web（只在网页看）或 feishu（发到飞书私聊），没有 %q", tr.Report)
	}
	if tr.Action == domain.Remind {
		return nil
	}
	if err := canRun(ctx, h, tr); err != nil || tr.ProjectID == "" {
		return err
	}
	var may spots
	if to := nodeNamed(ctx, h, tr.TargetNode); to != "" {
		may = anyOf([]domain.NodeID{to})
	}
	if _, err := inProject(ctx, h, may, tr.ProjectID, false); !errors.Is(err, ErrNoCapable) { // a device can be away now and back in time
		return err
	}
	return nil
}

// changeTrigger works out what the owner makes of a task, and what it was. He goes by
// what the page shows: a reminder is on as long as anything may still come of it. One that
// is over is off only because its time is used up, so another time turns it on.
func changeTrigger(ctx context.Context, h *Hub, tr domain.Trigger, body io.Reader) (was, now domain.Trigger, off bool, err error) {
	shown, err := showTrigger(ctx, h, tr)
	runs, e := h.store.TriggerRuns(ctx, tr.ID)
	if err = cmp.Or(err, e); err != nil {
		return tr, tr, false, err
	}
	if was, err = triedAgain(ctx, h, tr, runs); err != nil {
		return tr, tr, false, err
	}
	now = was
	on, err := readTrigger(body, &now)
	moved := now.Kind != was.Kind || now.ScheduleExpr != was.ScheduleExpr
	if off = on != nil && !*on; off {
		now.Enabled = false
	} else if on != nil && !shown.Enabled || moved && (shown.Enabled || was.Kind == "once" || now.Kind == "once") {
		now.Enabled = true
	}
	return was, now, off, err
}

// startOver is for a task the owner has changed. What went wrong before was with the one
// it used to be. Where an answer goes is settled when there is one, so a run that goes
// on is not counted with those before. With over the run before that is not wanted any
// more: it is not tried again, nor does it wait to begin.
func startOver(ctx context.Context, h *Hub, was, tr domain.Trigger, over bool) (domain.Trigger, error) {
	past, err := h.store.TriggerPast(ctx, was.ID)
	if err != nil {
		return tr, err
	}
	runs, kept := past.Runs, past.Kept
	var last, answered int64
	if len(runs) > 0 {
		last = runs[0].Row
	}
	if i := slices.IndexFunc(runs, func(r store.TriggerRun) bool { return !r.Live }); i >= 0 {
		answered = runs[i].Row
	}
	if (tr.Enabled || was.Enabled) && (over || !isTriedAgain(tr)) {
		tr.State.Counted, tr.State.Fault, tr.State.Waits, tr.State.Skipped, tr.State.Held, tr.LastError = last, nil, "", 0, time.Time{}, ""
	}
	if over {
		tr.State.Counted = last // a run that is taken back does not bring up the one before
		if len(kept) > 0 {
			tr.State.Retry = domain.TriggerRetry{Run: kept[0].Message, Over: true}
		} else if len(runs) > 0 {
			tr.State.Retry = domain.TriggerRetry{Run: runs[0].Message, Over: true}
		}
	}
	if tr.ProjectID != was.ProjectID {
		tr.State.Anew = last
	}
	if tr.Report != was.Report {
		tr.State.Told = answered
	}
	return tr, nil
}

func refuseWith(w http.ResponseWriter, err error, code int) {
	why, known := plainly(err)
	if !known {
		fmt.Fprintf(os.Stderr, "alex triggers: %v\n", err)
	}
	http.Error(w, why, code)
}

func triggerRoutes(h *Hub, mux *http.ServeMux) {
	show := func(w http.ResponseWriter, r *http.Request, tr domain.Trigger) {
		v, err := showTrigger(r.Context(), h, tr)
		if err != nil {
			refuseWith(w, err, http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, v)
	}
	save := func(w http.ResponseWriter, r *http.Request, was, tr domain.Trigger, off bool) {
		over := ""
		if off {
			over = say.T("你停用了这个任务")
		} else if (was.Kind == "once" || tr.Kind == "once") && (tr.Kind != was.Kind || tr.ScheduleExpr != was.ScheduleExpr) { // it is not wanted for the time before
			over = say.T("你给这个任务换了时间")
		}
		tr, err := startOver(r.Context(), h, was, tr, over != "")
		if err == nil {
			err = h.store.UpdateTrigger(r.Context(), tr)
		}
		if err == nil && over != "" {
			_, err = callOff(context.WithoutCancel(r.Context()), h, tr.ID, over)
		} else if err == nil && pack(taskSays(tr, nil)) != pack(taskSays(was, nil)) {
			err = askAnew(context.WithoutCancel(r.Context()), h, tr)
		}
		if err != nil {
			refuseWith(w, err, http.StatusInternalServerError)
			return
		}
		h.bus.Publish("trigger.updated", map[string]any{"trigger_id": tr.ID})
		show(w, r, tr)
	}

	mux.HandleFunc("/api/v1/triggers", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			list, err := h.store.ListTriggers(r.Context())
			if r.FormValue("all") == "" {
				// What waits for a condition is shown with the work it belongs to, and stays on record for good.
				list = slices.DeleteFunc(list, func(tr domain.Trigger) bool { return tr.Kind == "condition" })
			}
			views := make([]taskView, len(list))
			for i := 0; i < len(list) && err == nil; i++ {
				views[i], err = showTrigger(r.Context(), h, list[i])
			}
			if err != nil {
				refuseWith(w, err, http.StatusInternalServerError)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"triggers": views})
		case http.MethodPost:
			var req domain.Trigger
			on, err := readTrigger(r.Body, &req)
			if err == nil {
				req.Enabled = on != nil && *on
				err = checkTrigger(r.Context(), h, req)
			}
			if err == nil {
				req.NextRunAt, err = computeInitialNextRun(req.Kind, req.ScheduleExpr, h.now())
			}
			if err != nil {
				refuseWith(w, err, http.StatusBadRequest)
				return
			}
			if req.Report == "" {
				req.Report = "web"
				if req.Kind == "once" { // a reminder is no good on a page nobody looks at
					req.Report = "feishu"
				}
			}
			ag, _, err := h.EnsureDefaults(r.Context())
			if err != nil {
				refuseWith(w, err, http.StatusInternalServerError)
				return
			}
			req.AgentID = ag.ID
			_, known := madeByExecutor(r) // the door has turned away those that are known
			req.State.Unproved = !known
			if req.Name == "" {
				req.Name = req.Kind + ":" + req.ScheduleExpr
			}
			created, err := h.store.CreateTrigger(r.Context(), req)
			if err != nil {
				refuseWith(w, err, http.StatusInternalServerError)
				return
			}
			h.bus.Publish("trigger.updated", map[string]any{"trigger_id": created.ID})
			show(w, r, created)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})

	triggerPauseRoutes(h, mux)

	// The page has no clock of the Hub's own and shows what it would do.
	mux.HandleFunc("GET /api/v1/triggers/next", func(w http.ResponseWriter, r *http.Request) {
		next, err := computeInitialNextRun(r.FormValue("kind"), r.FormValue("expr"), h.now())
		if err != nil {
			refuseWith(w, err, http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"next_run_at": next.Local()})
	})

	mux.HandleFunc("/api/v1/triggers/", func(w http.ResponseWriter, r *http.Request) {
		at := append(strings.SplitN(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/triggers/"), "/"), "/", 2), "")
		tid := domain.TriggerID(at[0])
		if tid == "" || !slices.Contains([]string{"", "fire", "resume"}, at[1]) || at[1] != "" && r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		if at[1] != "fire" && r.Method != http.MethodGet {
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
		was := tr
		switch {
		case at[1] == "fire":
			tr, skipped, err := h.FireTriggerByID(r.Context(), tid)
			if err != nil {
				refuseWith(w, err, http.StatusBadRequest)
				return
			}
			v, _ := showTrigger(r.Context(), h, tr)
			writeJSON(w, http.StatusOK, map[string]any{"trigger": v, "coalesced": skipped, "again": skipped && runsAgain(r.Context(), h, tr)})
		case at[1] == "resume":
			tr.Enabled, tr.PausedByRestore = true, false
			if tr.NextRunAt, err = computeInitialNextRun(tr.Kind, tr.ScheduleExpr, h.now()); err != nil {
				refuseWith(w, err, http.StatusBadRequest)
				return
			}
			if err = cmp.Or(checkTrigger(r.Context(), h, tr), goalIsOpen(r.Context(), h, tr)); err != nil {
				refuseWith(w, err, http.StatusBadRequest)
				return
			}
			save(w, r, was, tr, false)
		case r.Method == http.MethodGet:
			show(w, r, tr)
		case r.Method == http.MethodPatch || r.Method == http.MethodPut:
			was, tr, off, err := changeTrigger(r.Context(), h, tr, r.Body)
			moved := tr.Kind != was.Kind || tr.ScheduleExpr != was.ScheduleExpr || tr.Enabled && !was.Enabled
			if err == nil && (tr.Enabled || tr.Tier != was.Tier || tr.TargetNode != was.TargetNode || tr.ProjectID != was.ProjectID || tr.Report != was.Report) {
				err = checkTrigger(r.Context(), h, tr)
			}
			if err == nil && tr.Enabled && !was.Enabled {
				err = goalIsOpen(r.Context(), h, tr)
			}
			if err == nil && moved {
				tr.NextRunAt, err = computeInitialNextRun(tr.Kind, tr.ScheduleExpr, h.now())
			}
			if err != nil {
				refuseWith(w, err, http.StatusBadRequest)
				return
			}
			save(w, r, was, tr, off)
		case r.Method == http.MethodDelete:
			tr.Enabled = false
			err := putAway(r.Context(), h, &tr)
			if err == nil {
				tr, err = startOver(r.Context(), h, was, tr, true)
			}
			if err == nil { // from here on nothing of it begins any more
				err = h.store.UpdateTrigger(r.Context(), tr)
			}
			if err == nil {
				_, err = callOff(context.WithoutCancel(r.Context()), h, tid, say.T("你删掉了这个任务"))
			}
			if err == nil {
				err = h.store.DeleteTrigger(r.Context(), tid)
			}
			if err != nil {
				refuseWith(w, err, http.StatusInternalServerError)
				return
			}
			h.bus.Publish("trigger.updated", map[string]any{"trigger_id": tid, "deleted": true})
			writeJSON(w, http.StatusOK, map[string]any{"deleted": tid})
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})
}
