package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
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
	BegunBy       string                      `json:"begun_by,omitempty"`
	CameFrom      *openedFrom                 `json:"came_from,omitempty"`
	Group         *whichGroup                 `json:"group,omitempty"`
	Project       *whichProject               `json:"project,omitempty"`
	Topic         *store.Topic                `json:"topic,omitempty"`
	NoMatter      bool                        `json:"no_matter,omitempty"`     // it can be put into no topic
	LastOwnerAt   *string                     `json:"last_owner_at,omitempty"` // empty if only automatic activity
	PinnedAt      string                      `json:"pinned_at,omitempty"`     // only the owner is told
}

// whichGroup is where a conversation takes place that is not the owner's own.
type whichGroup struct {
	Name string `json:"name,omitempty"`
	By   string `json:"by,omitempty"` // which of his bots answers there
}

// groupsOf tells which of these conversations take place in a group.
func groupsOf(ctx context.Context, h *Hub, list []domain.Thread) (map[domain.ThreadID]*whichGroup, error) {
	known := map[string]*whichGroup{}
	groups, err := h.store.ListGroups(ctx)
	if err != nil {
		return nil, err
	}
	named, err := botNames(ctx, h)
	if err != nil {
		return nil, err
	}
	for _, g := range groups {
		known[domain.ExternalTrustDomain(feishu.BotKey(g.Bot, g.ChatID))] = &whichGroup{Name: g.Name, By: named(g.ProfileID)}
	}
	chats, err := h.store.ChatsOf(ctx, list)
	if err != nil {
		return nil, err
	}
	out := map[domain.ThreadID]*whichGroup{}
	for _, th := range list {
		if chat := chats[th.ChatID]; domain.InGroup(chat.ExternalChatID) || domain.InGroup(chat.TrustDomain) {
			out[th.ID] = cmp.Or(known[chat.ExternalChatID], &whichGroup{})
		}
	}
	return out, nil
}

func threadHandlers(h *Hub, mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/branches/{message}", branchPage(h))
	mux.HandleFunc("/api/v1/threads", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		limit, _ := strconv.Atoi(q.Get("limit"))
		if limit <= 0 {
			limit = 50
		}
		words := strings.TrimSpace(q.Get("q"))
		if utf8.RuneCountInString(words) > longestTitle {
			http.Error(w, say.T("搜索词太长，最多 %d 个字", longestTitle), http.StatusBadRequest)
			return
		}
		owner := h.ownerWorkspace(r)
		// The home page is where the desk is talked to. While it works it is also listed, as
		// whatever is under way.
		var exclude domain.ThreadID
		if d := readDesk(r.Context(), h); d.On && h.AtRest(r.Context(), d.Thread) {
			exclude = d.Thread
		}
		sidebar := owner && q.Get("pinned") == "1"
		page, err := h.store.ListThreadPage(r.Context(), store.ThreadFilter{
			Exclude: exclude,
			Words:   words, Node: domain.NodeID(q.Get("node")), Archived: q.Get("archived") == "1", Groups: q.Get("groups"),
			Before: q.Get("before"), Limit: min(limit, 200), KeepUnreadReplies: owner, KeepPinned: sidebar,
			KeepRecent: sidebar && words == "" && q.Get("node") == "" && q.Get("archived") != "1" && q.Get("groups") == "",
		})
		if errors.Is(err, store.ErrNoSuchPlace) {
			http.Error(w, say.T("列表里没有这个位置，请从头再看"), http.StatusBadRequest)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		latest, err := h.store.LatestSessions(r.Context(), page.Threads)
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
		items := make([]threadListItem, 0, len(page.Threads))
		begun := originsOf(r.Context(), h, page.Threads)
		var groups map[domain.ThreadID]*whichGroup
		var projects map[domain.ThreadID]*whichProject
		var topics map[domain.ThreadID]*store.Topic
		var noMatter map[domain.ThreadID]bool
		var unread map[domain.ThreadID]domain.MessageID
		var pinned, spoken map[domain.ThreadID]string
		if owner { // as in groupRoutes
			if groups, err = groupsOf(r.Context(), h, page.Threads); err == nil {
				projects, err = projectsOf(r.Context(), h, page.Threads, latest)
			}
			if err == nil {
				topics, err = topicsOf(r.Context(), h, numbersOf(page.Threads)...)
			}
			if err == nil {
				noMatter, err = h.store.OfNoMatter(r.Context(), numbersOf(page.Threads))
			}
			if err == nil {
				unread, err = h.store.UnreadReplies(r.Context(), numbersOf(page.Threads))
			}
			if err == nil {
				pinned, err = h.store.PinnedThreads(r.Context(), numbersOf(page.Threads))
			}
			if err == nil && sidebar {
				spoken, err = h.store.LastOwnerTimes(r.Context(), numbersOf(page.Threads))
			}
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		origins := cameFrom(r.Context(), h, begun, topics, owner && onHisPage(h, r))
		for _, th := range page.Threads {
			th.Title = feishu.CleanThreadTitle(th.Title)
			th.Unread = th.Unread || unread[th.ID] != ""
			origin := origins[th.ID]
			item := threadListItem{Thread: th, BegunBy: begun[th.ID].By, CameFrom: origin.from, Group: groups[th.ID], Project: projects[th.ID], Topic: origin.topic, NoMatter: noMatter[th.ID], PinnedAt: pinned[th.ID]}
			if sidebar {
				stamp := spoken[th.ID]
				item.LastOwnerAt = &stamp
			}
			if sess, ok := latest[th.ID]; ok {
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
		writeJSON(w, http.StatusOK, map[string]any{"threads": items, "total": page.Total, "next": page.Next})
	})

	mux.HandleFunc("GET /api/v1/steps/{step}", stepShown(h))
	mux.HandleFunc("PUT /api/v1/threads/{thread}/pin", pinThread(h, true))
	mux.HandleFunc("DELETE /api/v1/threads/{thread}/pin", pinThread(h, false))
	mux.HandleFunc("PUT /api/v1/threads/{thread}/project", fileInProject(h))
	mux.HandleFunc("/api/v1/threads/", func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/api/v1/threads/")
		parts := strings.Split(strings.Trim(path, "/"), "/")
		if len(parts) == 0 || parts[0] == "" {
			http.NotFound(w, r)
			return
		}
		tid := domain.ThreadID(parts[0])
		if len(parts) == 1 && r.Method == http.MethodGet {
			view, err := h.store.ThreadSnapshot(r.Context(), tid, 100, r.URL.Query().Get("reply"))
			if errors.Is(err, sql.ErrNoRows) {
				http.Error(w, err.Error(), http.StatusNotFound)
				return
			}
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			th, latestSess, window := view.Thread, view.Session, view.Window
			th.Title = feishu.CleanThreadTitle(th.Title)
			if latestSess != nil {
				latestSess.FollowsDefault = followsDefault(r.Context(), h, latestSess.ID)
				latestSess.PermissionMode = asLeft(r.Context(), h, *latestSess)
			}
			msgs, older, newer := window.Messages, window.Older, window.Newer
			restoreAnswers(r.Context(), h, msgs)
			for i, m := range msgs {
				msgs[i].Content = displayReceipt(m)
			}
			h.labelPriorControlMessages(r.Context(), th, msgs)
			asked, _ := h.store.ThreadApprovals(r.Context(), tid)
			var goal *threadGoal
			if h.ownerWorkspace(r) {
				goal = goalOfThread(r.Context(), h, th)
			}
			draft := window.Draft
			followups := followupsIn(r.Context(), h, tid)
			payload := map[string]any{
				"thread":              th,
				"goal":                goal,
				"messages":            msgs,
				"stops":               stopsIn(r.Context(), h, tid, msgs, newer || atWork(th)),
				"older_messages":      older,
				"newer_messages":      newer,
				"session":             latestSess,
				"approvals":           approvalViews(h, asked),
				"asking_again":        askingAgain(h, latestSess),
				"live_draft":          draft.Text,
				"live_draft_id":       draft.ID,
				"live_draft_revision": draft.Revision,
				"current_input":       window.CurrentInput,
				"reply_inputs":        window.ReplyInputs,
				"stop_note":           stopNote(r.Context(), h, tid),
				"where":               placeOf(r.Context(), h, th),
				"work_dir":            workDirOf(r.Context(), h, latestSess),
				"routes":              routesIn(r.Context(), h, tid),
				"followups":           followups,
				"copies":              copiesOf(r.Context(), h, tid),
				"hears_now":           latestSess != nil && hearsNow(r.Context(), h, *latestSess),
				"permission_mode":     conversationTier(r.Context(), h, th),
			}
			if len(window.Cuts) != 0 {
				payload["cuts"] = window.Cuts
			}
			if !draft.Began.IsZero() {
				payload["live_draft_at"] = draft.Began
			}
			if err := notOfAGroup(r.Context(), h.store, tid); errors.Is(err, errOfAGroup) {
				payload["read_only"] = err.Error()
			}
			showCarried(msgs)
			if none, err := h.store.OfNoMatter(r.Context(), []domain.ThreadID{tid}); err == nil && none[tid] && h.ownerWorkspace(r) {
				payload["no_matter"] = true
			}
			if away, err := h.store.Archived(r.Context(), tid); err == nil && away {
				payload["archived"] = true
			}
			if h.ownerWorkspace(r) && h.localProfileAllowed(r.Context(), th) {
				if onHisPage(h, r) {
					if pinned, err := h.store.PinnedThreads(r.Context(), []domain.ThreadID{tid}); err == nil && pinned[tid] != "" {
						payload["pinned_at"] = pinned[tid]
					}
					if wait, _ := directoryQueue(r.Context(), h, th); wait != nil {
						payload["directory_wait"] = wait
					}
					if task := deskTaskView(r.Context(), h, tid, msgs); task != nil {
						payload["desk_task"] = task
					}
					for i, v := range followups {
						if v.MovedTo != "" {
							followups[i].MovedTitle = apartTitle(r.Context(), h, v.MovedTo)
						}
					}
					if flows := flowsFor(r.Context(), h, th, msgs, newer); len(flows) > 0 {
						payload["flows"] = flows
					}
				}
				if marks, err := h.store.UnreadReplies(r.Context(), []domain.ThreadID{tid}); err == nil && marks[tid] != "" {
					payload["unread_reply"] = marks[tid]
				}
				if report, err := h.coverageReport(r.Context(), tid); err == nil && report != "" {
					payload["coverage"] = report
				}
				if v, err := handoverView(r.Context(), h, tid); err == nil && v.State != "" {
					payload["handover"] = v
				}
				if asked, err := choicesIn(r.Context(), h, tid); err == nil && len(asked) > 0 {
					payload["choices"] = asked
				}
				if made, err := h.store.ProductsIn(r.Context(), tid); err == nil && len(made) > 0 {
					payload["products"] = made
				}
				begun := originsOf(r.Context(), h, []domain.Thread{th})
				topics, _ := topicsOf(r.Context(), h, tid)
				origin := cameFrom(r.Context(), h, begun, topics, onHisPage(h, r))[tid]
				if origin.from != nil {
					payload["came_from"] = origin.from
				}
				if before := beforeBranch(r.Context(), h, begun[tid].At); before != nil && onHisPage(h, r) {
					payload["branch"] = before
				}
				if origin.topic != nil {
					payload["topic"] = origin.topic
				}
				latest := map[domain.ThreadID]domain.Session{}
				if latestSess != nil {
					latest[tid] = *latestSess
				}
				if in, err := projectsOf(r.Context(), h, []domain.Thread{th}, latest); err == nil && in[tid] != nil {
					payload["project"] = in[tid]
				} else if err == nil && payload["no_matter"] == nil && payload["read_only"] == nil {
					if some := guessesFor(r.Context(), h, tid); len(some) > 0 {
						payload["project_guesses"] = some
					}
				}
			}
			if latestSess != nil {
				shown := *latestSess
				shown.PermissionMode = asLeft(r.Context(), h, shown)
				his := shown.ID
				if own, err := goesOnIn(r.Context(), h, SendRequest{by: speaker{Name: theOwner}}, shown); err == nil {
					his = own.ID
					shown.CLIResumeCmd = own.CLIResumeCmd // whoever takes the conversation over goes on where the owner was
				}
				payload["session"] = shown
				if onHisPage(h, r) {
					payload["terminal"] = map[string]any{"access": h.nodes.way(shown.NodeID, protocol.WayTerminal), "open": h.nodes.terminals.of(shown.NodeID, his)}
					payload["browser"] = h.nodes.way(shown.NodeID, protocol.WayBrowser)
				}
				runs := h.windowTools(r.Context(), *latestSess, window)
				if r.URL.Query().Get("steps") == "brief" {
					runs = briefSteps(runs, turnBegan(th, window))
				}
				payload["tool_runs"] = runs
				payload["permission_actual"] = tierInEffect(r.Context(), h, *latestSess)
				if usageSummary, uErr := h.store.GetThreadUsageSummary(r.Context(), tid, latestSess.ID); uErr == nil {
					payload["session_usage"] = usageSummary
				}
			}
			writeJSON(w, http.StatusOK, payload)
			return
		}
		if len(parts) == 1 && r.Method == http.MethodPatch {
			changeThread(h, w, r, tid)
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
		if len(parts) == 2 && parts[1] == "handover" && r.Method == http.MethodPost {
			handoverHTTP(h, w, r, tid)
			return
		}
		if len(parts) == 2 && parts[1] == "use-copy" && r.Method == http.MethodPost {
			useCopy(h, w, r, tid)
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

// pinThread moves a conversation to the top of the owner's list or back. It is no
// news about the conversation, so only the lists are read again.
func pinThread(h *Hub, on bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := domain.ThreadID(r.PathValue("thread"))
		err := h.store.PinThread(r.Context(), id, on)
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, say.T("没有找到，请刷新后再试"), http.StatusNotFound)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		h.bus.Publish("thread.pinned", map[string]any{"thread_id": id})
		writeJSON(w, http.StatusOK, map[string]bool{"pinned": on})
	}
}

const longestTitle = 200

// changeThread gives a conversation another name, puts it away or brings it back.
func changeThread(h *Hub, w http.ResponseWriter, r *http.Request, id domain.ThreadID) {
	var change struct {
		Title     *string          `json:"title"`
		Archived  *bool            `json:"archived"`
		Settle    string           `json:"settle"`
		Remainder string           `json:"remainder_id"`
		Version   string           `json:"remainder_version"`
		Input     domain.MessageID `json:"input"`

		// What other conversations wait for and was shown in the same line.
		Same []store.DeskSource `json:"same"`
	}
	if !isOwner(h, r) {
		http.Error(w, say.T("对话的名字和归档只有本人能改"), http.StatusForbidden)
		return
	}
	if err := json.NewDecoder(r.Body).Decode(&change); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	th, err := h.store.GetThread(r.Context(), id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	if change.Settle != "" {
		if !h.ownerWorkspace(r) || !h.localProfileAllowed(r.Context(), th) {
			http.Error(w, say.T("请在本人网页处理"), http.StatusForbidden)
			return
		}
		for _, d := range change.Same {
			if of, err := h.store.GetThread(r.Context(), d.Thread); err != nil || !h.localProfileAllowed(r.Context(), of) {
				http.Error(w, store.ErrStaleControl.Error(), http.StatusConflict)
				return
			}
		}
		if change.Remainder != "" {
			err = h.store.SettleRemainders(r.Context(), change.Settle, append([]store.DeskSource{{Thread: id, ID: change.Remainder, Version: change.Version}}, change.Same...)...)
		} else {
			err = h.store.SettleThread(r.Context(), id, change.Input, change.Settle)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		h.bus.Publish("thread.updated", map[string]any{"thread_id": id})
		for _, d := range change.Same {
			h.bus.Publish("thread.updated", map[string]any{"thread_id": d.Thread})
		}
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}
	title := ""
	if change.Title != nil {
		title = feishu.CleanThreadTitle(*change.Title)
		switch {
		case title == "":
			http.Error(w, say.T("名字不能是空的"), http.StatusBadRequest)
			return
		case utf8.RuneCountInString(title) > longestTitle:
			http.Error(w, say.T("名字太长，最多 %d 个字", longestTitle), http.StatusBadRequest)
			return
		}
	}
	if change.Archived != nil && *change.Archived {
		var why string
		if why, err = busyWith(r.Context(), h, id); err == nil && why != "" {
			http.Error(w, why, http.StatusConflict)
			return
		}
	}
	if err == nil {
		err = h.store.ChangeThread(r.Context(), id, title, change.Archived)
		if err == nil && change.Archived != nil && *change.Archived && isDesk(r.Context(), h, id) {
			_, err = deskThread(context.WithoutCancel(r.Context()), h)
		}
	}
	switch {
	case errors.Is(err, sql.ErrNoRows): // it began to work just now
		http.Error(w, say.T("这条对话还在做，做完或停下后再归档"), http.StatusConflict)
	case err != nil:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	default:
		h.bus.Publish("thread.updated", map[string]any{"thread_id": id})
		if change.Archived != nil && th.MissionID != "" {
			h.bus.Publish("mission.updated", map[string]any{"mission_id": th.MissionID})
		}
		writeJSON(w, http.StatusOK, map[string]any{})
	}
}

// busyWith says why a conversation cannot be put away. What did not get done
// may go: putting it away is an answer to it.
func busyWith(ctx context.Context, h *Hub, id domain.ThreadID) (string, error) {
	p, err := h.progress(ctx)
	if err != nil {
		return "", err
	}
	in := func(list []ProgressItem, settled func(ProgressItem) bool) bool {
		return slices.ContainsFunc(list, func(x ProgressItem) bool { return x.Thread == id && !settled(x) })
	}
	never := func(ProgressItem) bool { return false }
	switch {
	case in(p.Doing, never):
		return say.T("这条对话还在做，做完或停下后再归档"), nil
	case in(p.Owner, func(x ProgressItem) bool {
		return x.Phase == phaseCopy || x.Phase == "failed" || x.Phase == "paused" || x.Phase == "review" || x.Phase == "confirm" || x.Phase == phaseChoice && x.Mission == ""
	}):
		return say.T("这条对话在等你，先处理再归档"), nil
	case in(p.Waiting, func(x ProgressItem) bool { return x.Limit != "" }):
		return say.T("这条对话在等条件，取消等待后再归档"), nil
	case in(p.Interrupted, func(x ProgressItem) bool { return x.Mission == "" }):
		return say.T("这条对话的事项还没做完，先处理事项再归档"), nil
	}
	return "", nil
}
