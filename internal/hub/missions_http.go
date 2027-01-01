package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// Do not let JSON null select the first criterion by decoding it as int(0).
type reviewSelection []int

func (f *reviewSelection) UnmarshalJSON(raw []byte) error {
	var indices []*int
	if err := json.Unmarshal(raw, &indices); err != nil {
		return err
	}
	*f = make(reviewSelection, len(indices))
	for n, i := range indices {
		if i == nil {
			return store.ErrStaleControl
		}
		(*f)[n] = *i
	}
	return nil
}

func (r MissionInstructRequest) review() bool {
	return r.Revision != 0 || r.ResultID != "" || r.Failed != nil || r.RetryOf != ""
}

func (h *Hub) canReview(ctx context.Context, m domain.Mission, it store.MissionMailboxItem) bool {
	if it.Others || it.ThreadID == "" || it.Status != "done" && (it.Status != "failed" || it.ResultID == "") {
		return false
	}
	th, err := h.store.GetThread(ctx, it.ThreadID)
	return err == nil && h.localProfileAllowed(ctx, th) && h.store.CanReview(ctx, m.ID, m.CurrentRevisionNo, it)
}

type taskSession struct {
	ThreadID  domain.ThreadID    `json:"thread_id"`
	SessionID domain.SessionID   `json:"session_id"`
	Harness   domain.HarnessKind `json:"harness,omitempty"`
	NodeID    domain.NodeID      `json:"node_id,omitempty"`
	Model     string             `json:"model,omitempty"`
	ReplyID   domain.MessageID   `json:"reply_id,omitempty"`
	SourceID  domain.MessageID   `json:"source_id,omitempty"`
}

// An advance creates the task before dispatch and fills in its report only
// after settlement. Use the exact work receipt, never the thread's latest
// session or an arbitrary transcript reference. A withdrawn reply invalidates
// the link, unlike a stopped turn which never had a reply.
func (h *Hub) taskSessions(ctx context.Context, mid domain.MissionID, tasks []domain.Task, mailbox []store.MissionMailboxItem) map[domain.TaskID]taskSession {
	rows, err := h.store.Reader().QueryContext(ctx, `
SELECT t.id, th.id, s.id, s.harness, s.node_id, s.model, coalesce(r.id,''), m.id, c.trust_domain,
 i.id, m.recalled OR coalesce(r.recalled,0)
FROM instructions i
JOIN instructions a ON a.id=json_extract(i.item,'$.advance.run') AND a.mission_id=i.mission_id
 AND a.source='mission' AND json_extract(a.item,'$.advance.phase')='review'
 AND json_extract(a.item,'$.author_id')='owner' AND coalesce(json_extract(a.item,'$.others'),0)=0
 AND json_extract(a.item,'$.advance.revision')=json_extract(i.item,'$.advance.revision')
JOIN tasks t ON t.mission_id=i.mission_id AND t.id=json_extract(i.item,'$.advance.task_id')
 AND t.title=json_extract(i.item,'$.instruction') AND t.acceptance_criteria=json_extract(i.item,'$.advance.check')
JOIN threads th ON th.mission_id=t.mission_id AND th.id=json_extract(i.item,'$.thread_id')
 AND th.archived_at='' AND (t.thread_id='' OR t.thread_id=th.id)
JOIN chats c ON c.id=th.chat_id AND c.channel='mission' AND c.external_chat_id='mission-'||t.mission_id
JOIN sessions s ON s.thread_id=th.id AND s.id=i.session_id AND s.node_id=i.node_id
 AND (t.owner_node_id='' OR t.owner_node_id=s.node_id)
JOIN messages m ON m.id=json_extract(i.item,'$.input_message_id') AND m.thread_id=th.id AND m.chat_id=c.id
 AND m.sender_type='user' AND m.sender_id='mission' AND (m.content=t.title OR (m.recalled=1 AND m.content=''))
 AND (m.session_id='' OR m.session_id=s.id)
LEFT JOIN messages r ON r.id=json_extract(i.item,'$.reply_message_id') AND r.thread_id=th.id
 AND r.session_id=s.id AND r.sender_type='assistant' AND (r.recalled=1 OR (r.unfinished=0 AND r.truncated=0))
WHERE i.source='mission' AND i.mission_id=? AND i.mission_id=json_extract(i.item,'$.mission_id')
 AND i.id=json_extract(i.item,'$.id') AND i.id=json_extract(i.item,'$.command_id') AND i.delivery<>''
 AND json_extract(i.item,'$.advance.phase')='work' AND json_extract(i.item,'$.author_id')='coordinator'
 AND coalesce(json_extract(i.item,'$.others'),0)=0
 AND ((r.id=t.transcript_ref AND i.status IN ('done','failed')) OR
      (json_extract(i.item,'$.reply_message_id') IS NULL AND t.transcript_ref='' AND i.status<>'done'))
 AND NOT EXISTS (SELECT 1 FROM system_state WHERE key='history-thread:'||th.id)
GROUP BY t.id HAVING count(*)=1`, mid)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()
	out := make(map[domain.TaskID]taskSession)
	withdrawn := make(map[domain.TaskID]string)
	for rows.Next() {
		var id domain.TaskID
		var s taskSession
		var trust, instruction string
		var recalled bool
		if rows.Scan(&id, &s.ThreadID, &s.SessionID, &s.Harness, &s.NodeID, &s.Model, &s.ReplyID, &s.SourceID, &trust, &instruction, &recalled) != nil {
			return nil
		}
		if recalled {
			withdrawn[id] = instruction
		} else if !domain.IsExternalTrustDomain(trust) {
			out[id] = s
		}
	}
	if rows.Err() != nil {
		return nil
	}
	// Suppress only the copies made by the withdrawn work receipt in this
	// response. A missing link alone says nothing about an older report.
	if len(withdrawn) > 0 {
		for i := range tasks {
			if _, ok := withdrawn[tasks[i].ID]; ok {
				tasks[i].ReportSummary = ""
			}
		}
		for i := range mailbox {
			it := &mailbox[i]
			if a := it.Advance; a != nil && it.ID != "" && withdrawn[a.TaskID] == it.ID {
				a.Summary, a.Evidence = "", ""
				it.Result, it.ResultIncomplete = "", false
			}
		}
	}
	return out
}

func missionHandlers(h *Hub, mux *http.ServeMux) {
	mux.HandleFunc("/api/v1/missions", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			q := r.URL.Query()
			limit, _ := strconv.Atoi(q.Get("limit"))
			if limit <= 0 {
				limit = 50
			}
			page, err := h.store.ListMissionPage(r.Context(), strings.TrimSpace(q.Get("q")), q.Get("before"), min(limit, 200))
			if err == nil {
				err = nameMissions(r.Context(), h, page.Missions)
			}
			if errors.Is(err, store.ErrNoSuchPlace) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if page.Missions == nil {
				page.Missions = []domain.Mission{}
			}
			writeJSON(w, http.StatusOK, map[string]any{"missions": page.Missions, "total": page.Total, "next": page.Next})
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			ThreadID    domain.ThreadID `json:"thread_id"`
			ProjectID   string          `json:"project_id"`
			Title       string          `json:"title"`
			Goal        string          `json:"goal"`
			Constraints []string        `json:"constraints"`
			Milestones  []string        `json:"milestones"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Goal) == "" {
			http.Error(w, "goal required", http.StatusBadRequest)
			return
		}
		if strings.TrimSpace(req.Title) == "" {
			req.Title = feishu.LegacyTitle(req.Goal)
			if req.Title == "" {
				http.Error(w, "goal required", http.StatusBadRequest)
				return
			}
		}
		ag, _, err := h.EnsureDefaults(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if (req.ThreadID != "" || req.ProjectID != "") && !h.ownerWorkspace(r) {
			http.Error(w, say.T("请在本人网页关联"), http.StatusForbidden)
			return
		}
		if req.ThreadID != "" {
			th, e := h.store.GetThread(r.Context(), req.ThreadID)
			if e != nil || !h.localProfileAllowed(r.Context(), th) {
				http.Error(w, say.T("无法关联外部或未核验的对话"), http.StatusForbidden)
				return
			}
		}
		m, rev, err := h.store.CreateLinkedMission(r.Context(), domain.Mission{AgentID: ag.ID, Title: req.Title}, req.Goal, req.Constraints, req.Milestones, author(h, r), req.ProjectID, req.ThreadID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if h.ownerWorkspace(r) {
			if err := h.store.SetUpResult(r.Context(), m, req.ThreadID, h.now()); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			h.bus.Publish("results.updated", map[string]any{})
		}
		h.bus.Publish("mission.updated", map[string]any{"mission_id": m.ID, "revision_no": rev.RevisionNo})
		writeJSON(w, http.StatusOK, map[string]any{"mission": m, "revision": rev})
	})

	mux.HandleFunc("/api/v1/progress/seen", h.markSeen)
	timelineHandlers(h, mux)
	topicHandlers(h, mux)
	resultRoutes(h, mux)
	planRoutes(h, mux)

	mux.HandleFunc("/api/v1/missions/", func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/api/v1/missions/")
		parts := strings.Split(strings.Trim(path, "/"), "/")
		if len(parts) == 0 || parts[0] == "" {
			http.NotFound(w, r)
			return
		}
		mid := domain.MissionID(parts[0])
		if len(parts) == 2 && (parts[1] == "wait" || parts[1] == "answer" || parts[1] == "cancel-wait") {
			h.controlMission(w, r, mid, parts[1])
			return
		}
		if len(parts) == 2 && (parts[1] == "advance" || parts[1] == "pause") && r.Method == http.MethodPost {
			h.advanceMission(w, r, mid, parts[1])
			return
		}
		if len(parts) == 2 && parts[1] == "workspace" && r.Method == http.MethodPost {
			h.changeMission(w, r, mid)
			return
		}
		if len(parts) == 1 && r.Method == http.MethodGet {
			m, revs, err := h.store.GetMission(r.Context(), mid)
			if err != nil {
				http.Error(w, err.Error(), http.StatusNotFound)
				return
			}
			threads, err := h.store.ListMissionThreads(r.Context(), mid)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if threads == nil {
				threads = []domain.Thread{}
			}
			workspace, err := h.store.MissionWorkspace(r.Context(), mid, m.CurrentRevisionNo)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			tasks, _ := h.store.ListTasksByMission(r.Context(), mid)
			mailbox, err := h.store.ListMissionMailbox(r.Context(), mid)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			var latest string
			var sessions map[domain.TaskID]taskSession
			if h.ownerWorkspace(r) && len(mailbox) > 0 {
				for i, it := range mailbox {
					if it.ReplyID != "" {
						mailbox[i].Result, mailbox[i].ResultIncomplete = h.store.MissionReplyPreview(r.Context(), it)
					}
				}
				if len(tasks) > 0 {
					sessions = h.taskSessions(r.Context(), mid, tasks, mailbox)
				}
				it := mailbox[len(mailbox)-1]
				latest = it.Result
				// Compatibility for older rows which have no command/reply IDs.
				if it.CommandID == "" && it.ReplyID == "" && it.Status == "done" && it.StartedAt != nil && it.ProcessedAt != nil {
					_ = h.store.Reader().QueryRowContext(r.Context(), `SELECT content, truncated OR unfinished FROM messages WHERE thread_id=? AND session_id=? AND sender_type='assistant' AND recalled=0 AND created_at>=? AND created_at<=? ORDER BY rowid DESC LIMIT 1`, it.ThreadID, it.SessionID, it.StartedAt.UTC().Format(time.RFC3339Nano), it.ProcessedAt.UTC().Format(time.RFC3339Nano)).Scan(&latest, &mailbox[len(mailbox)-1].ResultIncomplete)
					latest = store.RedactAndBoundPreview(latest, 1200)
				}
			}
			mailbox, prompts := displayRounds(mailbox, h.ownerWorkspace(r))
			if len(mailbox) > 0 && mailbox[len(mailbox)-1].BoundedRound > 0 {
				latest = mailbox[len(mailbox)-1].Result
			}
			if !h.ownerWorkspace(r) {
				redactAdvance(mailbox, tasks)
			}
			failures, _ := h.store.GetMissionFailureCount(r.Context(), mid)
			// Fail closed: an unreadable receipt leaves the mission unverified
			// rather than hiding the rest of its detail.
			delivery := MissionDelivery{}
			if f, e := h.deliveryFacts(r.Context(), m); e == nil {
				delivery = f.public(h.ownerWorkspace(r))
			}
			named := []domain.Mission{m}
			if err := nameMissions(r.Context(), h, named); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			out := map[string]any{
				"mission": named[0], "workspace": workspace, "latest_result": latest,
				"delivery":             delivery,
				"revisions":            revs,
				"threads":              threads,
				"tasks":                tasks,
				"mailbox":              mailbox,
				"consecutive_failures": failures,
			}
			if h.ownerWorkspace(r) {
				if views, e := milestoneViews(r.Context(), h, []domain.MissionID{mid}); e != nil {
					deviceLog.Printf("mission reports: %v", e)
				} else if views[mid] != nil {
					out["standards"] = views[mid]
				}
				if len(sessions) > 0 {
					out["task_sessions"] = sessions
				}
				if trial := continuationForOwner(r.Context(), h, m, prompts); trial != nil {
					out["continuation"] = trial
				}
			}
			if len(mailbox) > 0 && len(revs) > 0 && h.ownerWorkspace(r) {
				it := mailbox[len(mailbox)-1]
				head := revs[len(revs)-1]
				box := store.SummarizeMailbox(mailbox, m.CurrentRevisionNo, head.CreatedAt)
				if head.RevisionNo != m.CurrentRevisionNo || box.Latest == nil || box.Latest.ID != it.ID {
					out["latest_result"] = ""
				} else if h.canReview(r.Context(), m, it) {
					review := map[string]any{"thread_id": it.ThreadID, "result_id": it.ReplyID}
					if it.Status == "failed" {
						review["result_id"] = it.ResultID
						review["retry"] = map[string]any{"failed": it.Failed, "instruction": it.RepairNote, "request_id": it.RequestID}
					}
					out["review"] = review
				}
			}
			writeJSON(w, http.StatusOK, out)
			return
		}
		if len(parts) == 2 && parts[1] == "threads" && r.Method == http.MethodPost {
			if !h.ownerWorkspace(r) {
				http.Error(w, say.T("请在本人网页关联对话"), http.StatusForbidden)
				return
			}
			var req struct {
				ThreadID domain.ThreadID `json:"thread_id"`
			}
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.ThreadID == "" {
				http.Error(w, "thread_id required", http.StatusBadRequest)
				return
			}
			th, err := h.store.GetThread(r.Context(), req.ThreadID)
			if err != nil {
				http.Error(w, say.T("找不到对话"), http.StatusNotFound)
				return
			}
			if !h.localProfileAllowed(r.Context(), th) {
				http.Error(w, say.T("不能关联外部或未核验对话"), http.StatusForbidden)
				return
			}
			ok, err := h.store.LinkMissionThread(r.Context(), mid, th.ID)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if !ok {
				http.Error(w, say.T("对话正在执行、已有归属或事项不可用"), http.StatusConflict)
				return
			}
			result := map[string]any{"thread_id": th.ID, "mission_id": mid}
			h.bus.Publish("mission.updated", result)
			h.bus.Publish("thread.updated", result)
			writeJSON(w, http.StatusOK, result)
			return
		}
		if len(parts) == 3 && parts[1] == "review" && r.Method == http.MethodPost {
			if !h.ownerWorkspace(r) {
				http.Error(w, say.T("请在本人网页核对执行记录"), http.StatusForbidden)
				return
			}
			h.missionMu.Lock()
			err := h.reviewRun(r.Context(), mid, parts[2])
			h.missionMu.Unlock()
			if err != nil {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			payload := map[string]any{"mission_id": mid, "item_id": parts[2]}
			h.bus.Publish("mission.updated", payload)
			writeJSON(w, http.StatusOK, payload)
			return
		}
		if len(parts) == 2 && parts[1] == "instruct" && r.Method == http.MethodPost {
			var req MissionInstructRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !req.review() && strings.TrimSpace(req.Instruction) == "" {
				http.Error(w, "instruction required", http.StatusBadRequest)
				return
			}
			if h.ownerWorkspace(r) {
				if paused, _ := h.IsBudgetPaused(r.Context()); paused {
					http.Error(w, say.T("预算保护已暂停执行，请先在可观测页检查预算"), http.StatusConflict)
					return
				}
				req.ownerEntry, req.proved = "web", byHisHand(h, r)
			}
			req.AuthorID, req.others = author(h, r), !mayRevise(h, r, mid)
			switch {
			case req.review() && (req.ownerEntry == "" || req.others):
				http.Error(w, say.T("请在本人网页管理事项"), http.StatusForbidden)
				return
			case req.others && strings.TrimSpace(req.Goal) != "":
				http.Error(w, say.T(notYourGoal), http.StatusForbidden)
				return
			case req.others && req.Resume:
				http.Error(w, say.T(notYoursToResume), http.StatusForbidden)
				return
			}
			res, err := h.InstructMission(r.Context(), mid, req)
			if req.others && errors.Is(err, ErrMissionPaused) {
				http.Error(w, say.T(notYoursToResume), http.StatusConflict)
				return
			}
			if err != nil {
				if errors.Is(err, store.ErrStaleControl) || errors.Is(err, store.ErrMissionReview) || strings.Contains(err.Error(), "request_id") || strings.Contains(err.Error(), ErrMissionPaused.Error()) {
					http.Error(w, err.Error(), http.StatusConflict)
					return
				}
				if strings.Contains(err.Error(), "no rows") {
					http.Error(w, err.Error(), http.StatusNotFound)
					return
				}
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			writeJSON(w, http.StatusOK, res)
			return
		}
		if len(parts) == 2 && parts[1] == "revise" && r.Method == http.MethodPost {
			var req struct {
				Goal        string   `json:"goal"`
				Constraints []string `json:"constraints"`
				Milestones  []string `json:"milestones"`
				Reason      string   `json:"reason"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Goal == "" {
				http.Error(w, "goal required", http.StatusBadRequest)
				return
			}
			if !mayRevise(h, r, mid) {
				http.Error(w, say.T(notYourGoal), http.StatusForbidden)
				return
			}
			m, rev, err := h.store.ReviseMission(r.Context(), mid, req.Goal, req.Constraints, req.Milestones, author(h, r), req.Reason)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			h.bus.Publish("mission.updated", map[string]any{"mission_id": m.ID, "revision_no": rev.RevisionNo})
			writeJSON(w, http.StatusOK, map[string]any{"mission": m, "revision": rev})
			return
		}
		http.NotFound(w, r)
	})
}
