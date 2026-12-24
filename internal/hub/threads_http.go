package hub

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

type threadLatestSessionSummary struct {
	SessionID      domain.SessionID      `json:"session_id"`
	NodeID         domain.NodeID         `json:"node_id"`
	NodeName       string                `json:"node_name,omitempty"`
	Harness        domain.HarnessKind    `json:"harness"`
	Model          string                `json:"model,omitempty"`
	Effort         string                `json:"effort,omitempty"`
	PermissionMode domain.PermissionMode `json:"permission_mode,omitempty"`
	CWD            string                `json:"cwd,omitempty"`
	WorktreePath   string                `json:"worktree_path,omitempty"`
	Status         domain.SessionStatus  `json:"status"`
}

type threadListItem struct {
	domain.Thread
	LatestSession *threadLatestSessionSummary `json:"latest_session,omitempty"`
}

func threadHandlers(h *Hub, mux *http.ServeMux) {
	mux.HandleFunc("/api/v1/threads", func(w http.ResponseWriter, r *http.Request) {
		list, err := listedThreads(r, h.store)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		nodeNames := make(map[domain.NodeID]string)
		if nodes, nErr := h.store.ListNodes(r.Context()); nErr == nil {
			for _, n := range nodes {
				nodeNames[n.ID] = n.Name
			}
		}
		items := make([]threadListItem, 0, len(list))
		for _, th := range list {
			th.Title = cleanThreadTitle(th.Title)
			item := threadListItem{Thread: th}
			if sess, sErr := h.store.GetLatestSessionByThread(r.Context(), th.ID); sErr == nil {
				item.LatestSession = &threadLatestSessionSummary{
					SessionID:      sess.ID,
					NodeID:         sess.NodeID,
					NodeName:       nodeNames[sess.NodeID],
					Harness:        sess.Harness,
					Model:          sess.Model,
					Effort:         sess.Effort,
					PermissionMode: asLeft(r.Context(), h, sess),
					CWD:            sess.CWD,
					WorktreePath:   sess.WorktreePath,
					Status:         sess.Status,
				}
			}
			items = append(items, item)
		}
		writeJSON(w, http.StatusOK, map[string]any{"threads": items})
	})

	mux.HandleFunc("/api/v1/threads/", func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/api/v1/threads/")
		parts := strings.Split(strings.Trim(path, "/"), "/")
		if len(parts) == 0 || parts[0] == "" {
			http.NotFound(w, r)
			return
		}
		tid := domain.ThreadID(parts[0])
		if len(parts) == 1 && r.Method == http.MethodGet {
			th, err := h.store.GetThread(r.Context(), tid)
			if err != nil {
				http.Error(w, err.Error(), http.StatusNotFound)
				return
			}
			th.Title = cleanThreadTitle(th.Title)
			// The status before the messages: an answer is saved first and its
			// turn marked finished after, so finished always comes with it.
			var latestSess *domain.Session
			if s, sErr := h.store.GetLatestSessionByThread(r.Context(), tid); sErr == nil {
				s.PermissionMode = asLeft(r.Context(), h, s)
				latestSess = &s
			}
			msgs, older, newer, _ := h.store.MessageWindow(r.Context(), tid, 100, r.URL.Query().Get("reply"))
			restoreAnswers(r.Context(), h, msgs)
			h.labelPriorControlMessages(r.Context(), th, msgs)
			allAprs, _ := h.store.ListApprovals(r.Context(), "")
			draft, _ := h.store.OpenDraft(r.Context(), tid, "")
			payload := map[string]any{
				"thread":              th,
				"messages":            msgs,
				"stops":               explainStops(msgs, newer || atWork(th)),
				"older_messages":      older,
				"newer_messages":      newer,
				"session":             latestSess,
				"approvals":           approvalViews(h, allAprs, tid),
				"asking_again":        askingAgain(h, latestSess),
				"live_draft":          draft.Text,
				"live_draft_id":       draft.ID,
				"live_draft_revision": draft.Revision,
				"stop_note":           stopNote(r.Context(), h, tid),
				"where":               placeOf(r.Context(), h, th),
				"work_dir":            workDirOf(r.Context(), h, latestSess),
				"routes":              routesIn(r.Context(), h, tid),
				"followups":           followupsIn(r.Context(), h, tid),
				"hears_now":           latestSess != nil && hearsNow(r.Context(), h, *latestSess),
				"permission_mode":     conversationTier(r.Context(), h, th),
			}
			if h.ownerWorkspace(r) && h.localProfileAllowed(r.Context(), th) {
				if report, err := h.coverageReport(r.Context(), tid); err == nil && report != "" {
					payload["coverage"] = report
				}
			}
			if latestSess != nil {
				shown := *latestSess
				shown.PermissionMode = asLeft(r.Context(), h, shown)
				if own, err := goesOnIn(r.Context(), h, SendRequest{by: speaker{Name: theOwner}}, shown); err == nil {
					shown.CLIResumeCmd = own.CLIResumeCmd // whoever takes the conversation over goes on where the owner was
				}
				payload["session"] = shown
				extras := h.BuildThreadExtras(r.Context(), *latestSess)
				payload["tool_runs"] = extras.ToolRuns
				payload["worktree"] = extras.Worktree
				payload["undo_refs"] = extras.UndoRefs
				payload["permission_actual"] = tierInEffect(r.Context(), h, *latestSess)
				if usageSummary, uErr := h.store.GetThreadUsageSummary(r.Context(), tid, latestSess.ID); uErr == nil {
					payload["session_usage"] = usageSummary
				}
			}
			writeJSON(w, http.StatusOK, payload)
			return
		}
		if len(parts) == 2 && parts[1] == "detach" && r.Method == http.MethodPost {
			var body struct {
				Reason string `json:"reason"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			latest, err := h.store.GetLatestSessionByThread(r.Context(), tid)
			if err != nil {
				http.Error(w, "session not found for thread", http.StatusNotFound)
				return
			}
			sess, err := h.DetachSession(r.Context(), latest.ID, body.Reason)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			writeJSON(w, http.StatusOK, sess)
			return
		}
		if len(parts) == 2 && parts[1] == "interrupt" && r.Method == http.MethodPost {
			interruptThread(h, w, r, tid)
			return
		}
		if len(parts) == 2 && parts[1] == "seen" && r.Method == http.MethodPost {
			seenThread(h, w, r, tid)
			return
		}
		http.NotFound(w, r)
	})
}
