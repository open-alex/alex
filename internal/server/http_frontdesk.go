package server

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
)

type frontDeskStreamItemDTO struct {
	ID                 string     `json:"id"`
	SpaceID            string     `json:"space_id"`
	Kind               string     `json:"kind"`
	State              string     `json:"state"`
	Title              string     `json:"title"`
	StatusLine         string     `json:"status_line"`
	Group              string     `json:"group"` // "needs_you" | "working" | "active" | "archived"
	OriginMaskID       string     `json:"origin_mask_id,omitempty"`
	MatterID           string     `json:"matter_id,omitempty"`
	MatterState        string     `json:"matter_state,omitempty"`
	OriginThreadID     string     `json:"origin_thread_id,omitempty"`
	ProjectID          string     `json:"project_id,omitempty"`
	ProjectTitle       string     `json:"project_title,omitempty"`
	RepoIDs            []string   `json:"repo_ids,omitempty"`
	RepoNames          []string   `json:"repo_names,omitempty"`
	DispatchMissing    bool       `json:"dispatch_missing,omitempty"`
	OpenGateCount      int        `json:"open_gate_count"`
	ActiveRunUpdatedAt *time.Time `json:"active_run_updated_at,omitempty"`
	ActiveRunStallAt   *time.Time `json:"active_run_stall_at,omitempty"`
	ActiveRunStates    []string   `json:"active_run_states,omitempty"`
	ActiveRunState     string     `json:"active_run_state,omitempty"`
	ActiveNodeID       string     `json:"active_node_id,omitempty"`
	ActiveHarness      string     `json:"active_harness,omitempty"`
	WorktreePath       string     `json:"worktree_path,omitempty"`
	QueuedCount        int        `json:"queued_count"`
	TimerCount         int        `json:"timer_count"`
	NextWakeupAt       *time.Time `json:"next_wakeup_at,omitempty"`
	NextWakeupReason   string     `json:"next_wakeup_reason,omitempty"`
	LastTurnAt         *time.Time `json:"last_turn_at,omitempty"`
	UpdatedAt          time.Time  `json:"updated_at"`
}

// The stored thread preview may describe a previous turn. Keep the status,
// executor and worktree together even when a newer parallel step has finished.
func (item *frontDeskStreamItemDTO) useActiveRun(run domain.Run) {
	item.ActiveRunState = string(run.State)
	item.ActiveRunStallAt = runStallAt(run)
	if !run.UpdatedAt.IsZero() {
		item.ActiveRunUpdatedAt = &run.UpdatedAt
	}
	item.ActiveNodeID, item.ActiveHarness = run.NodeID, run.HarnessInstanceID
	item.WorktreePath = run.WorktreePath
	item.StatusLine = ""
	switch {
	case item.OpenGateCount > 0 || item.MatterState == string(domain.MatterStateWaitingHuman):
		// The gate title takes priority in the attention group below.
	case run.State == domain.RunStateAwaitingApproval:
		item.StatusLine = "等待你的确认"
	case run.State == domain.RunStateOutcomeUnknown:
		item.StatusLine = "执行结果待核对，等待节点回传记录"
	case run.State == domain.RunStateQueued:
		item.StatusLine = "已排队"
	case run.State == domain.RunStateCancelling:
		item.StatusLine = "正在停止"
	case run.State == domain.RunStateDispatching:
		item.StatusLine = "正在派发到 " + run.NodeID
	default:
		item.StatusLine = fmt.Sprintf("%s @%s 执行中…", run.HarnessInstanceID, run.NodeID)
	}
}

type frontDeskStreamsResponseDTO struct {
	MainActivity *frontDeskStreamItemDTO  `json:"main_activity,omitempty"`
	MainThreadID string                   `json:"main_thread_id"`
	Streams      []frontDeskStreamItemDTO `json:"streams"`
}

type frontDeskSendRequestDTO struct {
	SpaceID           string                   `json:"space_id,omitempty"`
	Prompt            string                   `json:"prompt"`
	Attachments       []domain.InputAttachment `json:"attachments,omitempty"`
	ViewedTurnID      string                   `json:"viewed_turn_id,omitempty"`
	TargetThreadID    string                   `json:"target_thread_id,omitempty"`
	HarnessInstanceID string                   `json:"harness_instance_id,omitempty"`
	Model             string                   `json:"model,omitempty"`
	ReasoningEffort   string                   `json:"reasoning_effort,omitempty"`
	Workdir           string                   `json:"workdir,omitempty"`
	RepoDir           string                   `json:"repo_dir,omitempty"`
	ProjectID         string                   `json:"project_id,omitempty"`
	RepoIDs           []string                 `json:"repo_ids,omitempty"`
	RepoAccessMode    string                   `json:"repo_access_mode,omitempty"`
	ReadOnly          bool                     `json:"readonly,omitempty"`
	ExplicitNodeID    string                   `json:"explicit_node_id,omitempty"`
	PreferredNodeID   string                   `json:"preferred_node_id,omitempty"`
}

type resolveDisambiguationRequestDTO struct {
	ThreadID string `json:"thread_id"`
}

type reassignFrontDeskTurnRequestDTO struct {
	TargetThreadID string `json:"target_thread_id"`
}

type triageSettingsDTO struct {
	Mode                  domain.TriageMode            `json:"mode"`
	JevURL                string                       `json:"jev_url"`
	JevModel              string                       `json:"jev_model"`
	LocalURL              string                       `json:"local_url"`
	LocalModel            string                       `json:"local_model"`
	TimeoutMS             int                          `json:"timeout_ms"`
	DisambiguateThreshold float64                      `json:"disambiguate_threshold"`
	AutoCrystallizeTurns  int                          `json:"auto_crystallize_turns"`
	Rules                 []domain.TriageRule          `json:"rules"`
	SpaceModes            map[string]domain.TriageMode `json:"space_modes,omitempty"`
	JevKeyConfigured      bool                         `json:"jev_key_configured"`
	LocalKeyConfigured    bool                         `json:"local_key_configured"`
}

type updateTriageSettingsRequestDTO struct {
	Mode                  *domain.TriageMode            `json:"mode,omitempty"`
	JevURL                *string                       `json:"jev_url,omitempty"`
	JevModel              *string                       `json:"jev_model,omitempty"`
	LocalURL              *string                       `json:"local_url,omitempty"`
	LocalModel            *string                       `json:"local_model,omitempty"`
	TimeoutMS             *int                          `json:"timeout_ms,omitempty"`
	DisambiguateThreshold *float64                      `json:"disambiguate_threshold,omitempty"`
	AutoCrystallizeTurns  *int                          `json:"auto_crystallize_turns,omitempty"`
	Rules                 *[]domain.TriageRule          `json:"rules,omitempty"`
	SpaceModes            *map[string]domain.TriageMode `json:"space_modes,omitempty"`
	JevAPIKey             *string                       `json:"jev_api_key,omitempty"`
	ClearJevAPIKey        bool                          `json:"clear_jev_api_key,omitempty"`
	LocalAPIKey           *string                       `json:"local_api_key,omitempty"`
	ClearLocalAPIKey      bool                          `json:"clear_local_api_key,omitempty"`
}

// handleListFrontDeskStreams returns the unified calm Stream rail payload (all non-main threads
// grouped by attention: needs_you / working / active / archived) in one lightweight call.
func (s *Server) handleListFrontDeskStreams(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	spaceID := strings.TrimSpace(r.URL.Query().Get("space_id"))
	if spaceID == "" {
		spaceID = s.engine.ResolveDefaultSpaceID(r.Context(), scope)
	}
	mainTh, err := s.engine.EnsureMainThread(r.Context(), scope, spaceID)
	if err != nil {
		writeFrontDeskErr(w, err)
		return
	}
	threads, err := s.store.Threads().ListThreads(r.Context(), scope, domain.ThreadFilter{
		SpaceID: spaceID,
		Limit:   80, FrontDesk: true,
	})
	if err != nil {
		writeFrontDeskErr(w, err)
		return
	}
	openGates, gErr := s.store.Gates().ListOpenGates(r.Context(), scope, spaceID, -1)
	if gErr != nil {
		writeFrontDeskErr(w, gErr)
		return
	}
	gatesByThread := make(map[string]int, len(openGates))
	gatesByMatter := make(map[string]int, len(openGates))
	gateTitleByMatter := make(map[string]string, len(openGates))
	now := time.Now()
	for _, g := range openGates {
		if g.ExpiresAt != nil && !g.ExpiresAt.After(now) {
			continue
		}
		if g.DeferredUntil != nil && g.DeferredUntil.After(now) {
			continue
		}
		if g.ThreadID != "" {
			gatesByThread[g.ThreadID]++
		}
		if g.MatterID != "" {
			gatesByMatter[g.MatterID]++
			if gateTitleByMatter[g.MatterID] == "" {
				gateTitleByMatter[g.MatterID] = g.Title
			}
		}
	}

	timers, tErr := s.engine.ListThreadTimers(r.Context(), scope, "")
	if tErr != nil {
		writeFrontDeskErr(w, tErr)
		return
	}
	timersByThread := make(map[string]int, len(timers))
	nextWakeup := make(map[string]engine.ThreadTimerView, len(timers))
	for _, tm := range timers {
		if tm.Timer.State == domain.TimerStatePaused {
			continue
		}
		if tm.Payload.ThreadID != "" {
			id := tm.Payload.ThreadID
			timersByThread[id]++
			if prev, exists := nextWakeup[id]; !exists || tm.Timer.FireAt.Before(prev.Timer.FireAt) {
				nextWakeup[id] = tm
			}
		}
	}

	projectTitleByID := make(map[string]string)
	if projs, pErr := s.store.Projects().ListProjectsBySpace(r.Context(), scope, spaceID, true); pErr == nil {
		for _, p := range projs {
			title := strings.TrimSpace(p.Title)
			if title == "" {
				title = p.Slug
			}
			projectTitleByID[p.ID] = title
		}
	}
	repoNameByID := make(map[string]string)
	if repos, rErr := s.store.Repositories().ListRepositoriesBySpace(r.Context(), scope, spaceID); rErr == nil {
		for _, rp := range repos {
			name := strings.TrimSpace(rp.Name)
			if name == "" {
				name = rp.Slug
			}
			repoNameByID[rp.ID] = name
		}
	}

	items := make([]frontDeskStreamItemDTO, 0, len(threads))
	for _, th := range threads {
		if th.ID == mainTh.ID || th.Kind == domain.ThreadKindMain {
			continue
		}
		item := frontDeskStreamItemDTO{
			ID:           th.ID,
			SpaceID:      th.SpaceID,
			Kind:         string(th.Kind),
			State:        string(th.State),
			Title:        th.Title,
			StatusLine:   strings.TrimSpace(th.StatusLine),
			Group:        "active",
			OriginMaskID: th.OriginMaskID,
			ProjectID:    strings.TrimSpace(th.ProjectID),
			RepoIDs:      append([]string(nil), th.RepoIDs...),
			TimerCount:   timersByThread[th.ID],
			LastTurnAt:   th.LastTurnAt,
			UpdatedAt:    th.UpdatedAt,
		}
		if next, ok := nextWakeup[th.ID]; ok {
			item.NextWakeupAt = &next.Timer.FireAt
			item.NextWakeupReason = truncateText(strings.TrimSpace(next.Payload.Reason), 96)
		}
		if item.Title == "" {
			item.Title = "未命名话题"
		}
		gateCount := gatesByThread[th.ID]
		var firstGateTitle string
		if m, found, mErr := s.store.Matters().GetMatterByThread(r.Context(), scope, th.ID); mErr != nil {
			writeFrontDeskErr(w, mErr)
			return
		} else if found {
			item.MatterID = m.ID
			item.MatterState = string(m.State)
			item.OriginThreadID = strings.TrimSpace(m.OriginThreadID)
			if item.OriginThreadID == "" && strings.TrimSpace(m.ParentMatterID) != "" {
				if pm, pErr := s.store.Matters().GetMatter(r.Context(), scope, strings.TrimSpace(m.ParentMatterID)); pErr == nil {
					item.OriginThreadID = strings.TrimSpace(pm.ThreadID)
				}
			}
			if item.ProjectID == "" {
				item.ProjectID = strings.TrimSpace(m.ProjectID)
			}
			if gm := gatesByMatter[m.ID]; gm > gateCount {
				gateCount = gm
			}
			firstGateTitle = gateTitleByMatter[m.ID]
			if m.State == domain.MatterStateDone || m.State == domain.MatterStateCanceled {
				item.Group = "archived"
			}
		}
		if item.ProjectID != "" {
			item.ProjectTitle = projectTitleByID[item.ProjectID]
		}
		if len(item.RepoIDs) > 0 {
			names := make([]string, 0, len(item.RepoIDs))
			for _, rid := range item.RepoIDs {
				if rn := repoNameByID[rid]; rn != "" {
					names = append(names, rn)
				}
			}
			if len(names) > 0 {
				item.RepoNames = names
			}
		}
		item.OpenGateCount = gateCount

		runs, rErr := s.store.Runs().ListRunsByThread(r.Context(), scope, th.ID)
		if rErr != nil {
			writeFrontDeskErr(w, rErr)
			return
		}
		if item.MatterID != "" {
			mRuns, err := s.store.Runs().ListRunsByMatter(r.Context(), scope, item.MatterID)
			if err != nil {
				writeFrontDeskErr(w, err)
				return
			}
			runs = mergeRunsByID(runs, mRuns)
		}
		var latestRun *domain.Run
		for _, rObj := range slices.Backward(runs) {

			if latestRun == nil {
				cp := rObj
				latestRun = &cp
			}
			if item.ActiveRunState == "" && item.ActiveHarness == "" {
				item.ActiveHarness = rObj.HarnessInstanceID
				item.ActiveNodeID = rObj.NodeID
			}
			if item.ActiveRunState == "" && item.WorktreePath == "" && rObj.WorktreePath != "" {
				item.WorktreePath = rObj.WorktreePath
			}
			if domain.IsActiveRunState(rObj.State) {
				item.ActiveRunStates = append(item.ActiveRunStates, string(rObj.State))
				if item.ActiveRunState == "" {
					item.useActiveRun(rObj)
				}
			}
		}
		queued, qErr := s.store.Threads().ListQueuedThreadInbox(r.Context(), scope, th.ID, 32)
		if qErr != nil {
			writeFrontDeskErr(w, qErr)
			return
		}
		item.QueuedCount = len(queued)

		// Clear stale transient dispatch status lines once no run is actually active.
		if item.ActiveRunState == "" && isTransientDispatchStatusLine(item.StatusLine) {
			item.StatusLine = ""
		}

		var planHaltedSummary string
		if item.MatterID != "" && item.ActiveRunState == "" && item.Group != "archived" {
			if steps, stErr := s.store.Runs().ListStepsByMatter(r.Context(), scope, item.MatterID); stErr != nil {
				writeFrontDeskErr(w, stErr)
				return
			} else if len(steps) > 0 {
				var doneCount, activeCount, haltedCount int
				for _, st := range steps {
					switch st.State {
					case domain.StepStateSucceeded, domain.StepStateSkipped:
						doneCount++
					case domain.StepStatePending, domain.StepStateReady, domain.StepStateRunning, domain.StepStateBlocked:
						activeCount++
					case domain.StepStateFailed, domain.StepStateCanceled:
						haltedCount++
					}
				}
				if activeCount == 0 && haltedCount > 0 {
					planHaltedSummary = fmt.Sprintf("推进计划已中断（%d/%d 已完成，可点击恢复）", doneCount, len(steps))
				}
			}
		}

		latestRunFailed := latestRun != nil && (latestRun.State == domain.RunStateFailedFatal ||
			latestRun.State == domain.RunStateFailedTransient ||
			latestRun.State == domain.RunStateFailedQuota ||
			latestRun.State == domain.RunStateOutcomeUnknown)
		latestRunCanceled := latestRun != nil && latestRun.State == domain.RunStateCanceled

		// Determine attention group deterministically.
		switch {
		case item.OpenGateCount > 0 || item.MatterState == string(domain.MatterStateWaitingHuman):
			item.Group = "needs_you"
			if item.StatusLine == "" {
				if firstGateTitle != "" {
					item.StatusLine = "待拍板：" + firstGateTitle
				} else {
					item.StatusLine = "等待你的确认"
				}
			}
		case item.ActiveRunState == string(domain.RunStateAwaitingApproval) || item.ActiveRunState == string(domain.RunStateOutcomeUnknown):
			item.Group = "needs_you"
		case item.ActiveRunStallAt != nil && !now.Before(*item.ActiveRunStallAt):
			item.Group = "needs_you"
			item.StatusLine = "长时间没有收到执行进展，请核对运行记录"
		case item.ActiveRunState != "":
			item.Group = "working"
		case item.MatterState == string(domain.MatterStateVerifying):
			item.Group = "needs_you"
			item.StatusLine = "待验收"
		case item.Group == "archived" || (th.State == domain.ThreadStateArchived && item.MatterID == ""):
			item.Group = "archived"
			if item.StatusLine == "" {
				item.StatusLine = "已沉降归档"
			}
		case item.MatterState == string(domain.MatterStateActive) && latestRunCanceled:
			item.Group = "active"
			item.StatusLine = "上次执行已取消，事项尚未关闭"
		case item.QueuedCount > 0 && item.MatterState != string(domain.MatterStateWaitingExternal):
			item.Group = "needs_you"
			item.StatusLine = "补充消息仍在排队，尚未派发。请在会话中核对队列和执行条件。"
		case latestRun == nil && item.QueuedCount == 0 && item.TimerCount == 0 && item.MatterID == "" && th.EmptyFrontDeskTarget():
			item.Group = "active"
			item.DispatchMissing = true
			if item.StatusLine == "" {
				item.StatusLine = "未启动 · 没有执行或排队记录"
			}
		case latestRunFailed:
			item.Group = "needs_you"
			if item.StatusLine == "" {
				errMsg := strings.TrimSpace(latestRun.ErrorMessage)
				if errMsg != "" {
					item.StatusLine = "执行异常：" + truncateText(stripInlineMarkdown(errMsg), 72)
				} else {
					item.StatusLine = "最近一轮执行失败，点击查看"
				}
			}
		case planHaltedSummary != "":
			item.Group = "needs_you"
			if item.StatusLine == "" {
				item.StatusLine = planHaltedSummary
			}
		default:
			item.Group = "active"
			if item.StatusLine == "" && latestRunCanceled {
				item.StatusLine = "本轮执行已取消（可补充指令继续）"
			}
			if item.StatusLine == "" {
				if turns, tErr := s.store.Threads().ListTurnsByThread(r.Context(), scope, th.ID, 200); tErr == nil && len(turns) > 0 {
					last := turns[len(turns)-1]
					preview := strings.TrimSpace(last.AssistantText)
					if preview == "" {
						preview = strings.TrimSpace(last.UserText)
					}
					item.StatusLine = truncateText(stripInlineMarkdown(preview), 84)
				}
			}
			if item.StatusLine == "" {
				item.StatusLine = "就绪"
			}
		}
		items = append(items, item)
	}

	// Main activity participates in totals but must never appear as a child of itself.
	runs, err := s.store.Threads().ActiveThreadRuns(r.Context(), scope, mainTh.ID)
	if err != nil {
		writeFrontDeskErr(w, err)
		return
	}
	var main *frontDeskStreamItemDTO
	if len(runs) > 0 {
		main = &frontDeskStreamItemDTO{ID: mainTh.ID, SpaceID: spaceID, Kind: string(mainTh.Kind), State: string(mainTh.State), Title: "总台 · 主对话", Group: "working", UpdatedAt: mainTh.UpdatedAt, OpenGateCount: gatesByThread[mainTh.ID]}
		main.useActiveRun(runs[0])
		for _, run := range runs {
			main.ActiveRunStates = append(main.ActiveRunStates, string(run.State))
			if run.State == domain.RunStateAwaitingApproval || run.State == domain.RunStateOutcomeUnknown || main.OpenGateCount > 0 {
				main.Group = "needs_you"
			}
		}
	}
	writeJSON(w, http.StatusOK, frontDeskStreamsResponseDTO{
		MainActivity: main,
		MainThreadID: mainTh.ID,
		Streams:      items,
	})
}

func (s *Server) handleFrontDeskSend(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req frontDeskSendRequestDTO
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := s.engine.SendFrontDeskMessage(r.Context(), scope, engine.SendFrontDeskInput{
		SpaceID:           req.SpaceID,
		Prompt:            req.Prompt,
		Attachments:       req.Attachments,
		ViewedTurnID:      req.ViewedTurnID,
		TargetThreadID:    req.TargetThreadID,
		HarnessInstanceID: req.HarnessInstanceID,
		Model:             req.Model,
		ReasoningEffort:   req.ReasoningEffort,
		Workdir:           req.Workdir,
		RepoDir:           req.RepoDir,
		ProjectID:         req.ProjectID,
		RepoIDs:           req.RepoIDs,
		RepoAccessMode:    domain.RepoAccessMode(strings.TrimSpace(req.RepoAccessMode)),
		ReadOnly:          req.ReadOnly,
		ExplicitNodeID:    req.ExplicitNodeID,
		PreferredNodeID:   req.PreferredNodeID,
		SourceChannel:     "web",
		Origin:            "web",
	})
	if err != nil {
		writeFrontDeskErr(w, err)
		return
	}
	if s.broker != nil {
		s.broker.Publish(scope.TenantID, "frontdesk.triaged", map[string]any{
			"main_thread_id": res.MainThreadID,
			"lane":           string(res.Lane),
		})
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleResolveFrontDeskDisambiguation(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	id := r.PathValue("id")
	var req resolveDisambiguationRequestDTO
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.ThreadID) == "" {
		writeJSONError(w, http.StatusBadRequest, "thread_id required")
		return
	}
	res, err := s.engine.ResolveFrontDeskDisambiguation(r.Context(), scope, id, strings.TrimSpace(req.ThreadID))
	if err != nil {
		writeFrontDeskErr(w, err)
		return
	}
	if s.broker != nil {
		s.broker.Publish(scope.TenantID, "frontdesk.triaged", map[string]any{
			"main_thread_id": res.MainThreadID,
			"lane":           string(res.Lane),
		})
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleReassignFrontDeskTurn(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	turnID := r.PathValue("id")
	var req reassignFrontDeskTurnRequestDTO
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.TargetThreadID) == "" {
		writeJSONError(w, http.StatusBadRequest, "target_thread_id required")
		return
	}
	res, err := s.engine.ReassignFrontDeskTurn(r.Context(), scope, turnID, strings.TrimSpace(req.TargetThreadID))
	if err != nil {
		writeFrontDeskErr(w, err)
		return
	}
	if s.broker != nil {
		s.broker.Publish(scope.TenantID, "frontdesk.triaged", map[string]any{
			"main_thread_id": res.MainThreadID,
			"lane":           string(res.Lane),
		})
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handlePromoteOneShotTurn(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	turnID := r.PathValue("id")
	created, err := s.engine.PromoteOneShotTurnToStream(r.Context(), scope, turnID)
	if err != nil {
		writeFrontDeskErr(w, err)
		return
	}
	if s.broker != nil {
		s.broker.Publish(scope.TenantID, "frontdesk.triaged", map[string]any{
			"thread_id": created.ID,
			"lane":      "promoted",
		})
	}
	writeJSON(w, http.StatusCreated, toThreadDTO(created))
}

func (s *Server) handleGetTriageSettings(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	writeJSON(w, http.StatusOK, s.buildTriageSettingsDTO(r, scope))
}

func (s *Server) handleUpdateTriageSettings(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req updateTriageSettingsRequestDTO
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	cfg := s.engine.TriageConfig()
	if req.Mode != nil {
		if err := domain.ValidateTriageMode(*req.Mode); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid triage mode")
			return
		}
		cfg.Mode = *req.Mode
	}
	if req.JevURL != nil {
		clean := strings.TrimSpace(*req.JevURL)
		if clean != "" {
			if err := validateHTTPURL(clean); err != nil {
				writeJSONError(w, http.StatusBadRequest, "invalid jev_url: "+err.Error())
				return
			}
		}
		cfg.JevURL = clean
	}
	if req.JevModel != nil {
		cfg.JevModel = strings.TrimSpace(*req.JevModel)
	}
	if req.LocalURL != nil {
		clean := strings.TrimSpace(*req.LocalURL)
		if clean != "" {
			if err := validateHTTPURL(clean); err != nil {
				writeJSONError(w, http.StatusBadRequest, "invalid local_url: "+err.Error())
				return
			}
		}
		cfg.LocalURL = clean
	}
	if req.LocalModel != nil {
		cfg.LocalModel = strings.TrimSpace(*req.LocalModel)
	}
	if req.TimeoutMS != nil {
		if *req.TimeoutMS < 200 || *req.TimeoutMS > 30000 {
			writeJSONError(w, http.StatusBadRequest, "timeout_ms must be between 200 and 30000")
			return
		}
		cfg.TimeoutMS = *req.TimeoutMS
	}
	if req.DisambiguateThreshold != nil {
		if *req.DisambiguateThreshold < 0.40 || *req.DisambiguateThreshold > 0.95 {
			writeJSONError(w, http.StatusBadRequest, "disambiguate_threshold must be between 0.40 and 0.95")
			return
		}
		cfg.DisambiguateThreshold = *req.DisambiguateThreshold
	}
	if req.AutoCrystallizeTurns != nil {
		if *req.AutoCrystallizeTurns < 0 || *req.AutoCrystallizeTurns > 20 {
			writeJSONError(w, http.StatusBadRequest, "auto_crystallize_turns must be between 0 and 20")
			return
		}
		v := *req.AutoCrystallizeTurns
		cfg.AutoCrystallizeTurns = &v
	}
	if req.Rules != nil {
		cleanRules := make([]domain.TriageRule, 0, len(*req.Rules))
		for _, rule := range *req.Rules {
			rule.ID = strings.TrimSpace(rule.ID)
			if rule.ID == "" {
				rule.ID = domain.NewID()
			}
			rule.Name = strings.TrimSpace(rule.Name)
			rule.MatchValue = strings.TrimSpace(rule.MatchValue)
			rule.TargetThread = strings.TrimSpace(rule.TargetThread)
			rule.TargetSpace = strings.TrimSpace(rule.TargetSpace)
			rule.TargetCapabilityID = strings.TrimSpace(rule.TargetCapabilityID)
			if err := domain.ValidateTriageRule(rule); err != nil {
				writeJSONError(w, http.StatusBadRequest, err.Error())
				return
			}
			cleanRules = append(cleanRules, rule)
		}
		cfg.Rules = cleanRules
	}
	if req.SpaceModes != nil {
		cleanMap := make(map[string]domain.TriageMode, len(*req.SpaceModes))
		for k, v := range *req.SpaceModes {
			if err := domain.ValidateTriageMode(v); err != nil {
				writeJSONError(w, http.StatusBadRequest, "invalid space mode for "+k)
				return
			}
			if strings.TrimSpace(k) != "" && v != "" {
				cleanMap[strings.TrimSpace(k)] = v
			}
		}
		cfg.SpaceModes = cleanMap
	}

	// Persist API keys encrypted in Vault (never in config.toml or logs).
	if s.secrets != nil {
		if req.ClearJevAPIKey {
			if dErr := s.secrets.DeleteSecret(r.Context(), scope, engine.TriageSecretSpace, engine.SecretNameJevAPIKey); dErr != nil && !errors.Is(dErr, domain.ErrNotFound) {
				writeJSONError(w, http.StatusInternalServerError, "clear jev api key failed")
				return
			}
		} else if req.JevAPIKey != nil && strings.TrimSpace(*req.JevAPIKey) != "" {
			if err := s.secrets.PutSecret(r.Context(), scope, engine.TriageSecretSpace, engine.SecretNameJevAPIKey, "TypeSafe Jev System-1 API Key", []byte(strings.TrimSpace(*req.JevAPIKey))); err != nil {
				writeJSONError(w, http.StatusInternalServerError, "store jev api key failed")
				return
			}
		}
		if req.ClearLocalAPIKey {
			if dErr := s.secrets.DeleteSecret(r.Context(), scope, engine.TriageSecretSpace, engine.SecretNameLocalLLMAPIKey); dErr != nil && !errors.Is(dErr, domain.ErrNotFound) {
				writeJSONError(w, http.StatusInternalServerError, "clear local llm api key failed")
				return
			}
		} else if req.LocalAPIKey != nil && strings.TrimSpace(*req.LocalAPIKey) != "" {
			if err := s.secrets.PutSecret(r.Context(), scope, engine.TriageSecretSpace, engine.SecretNameLocalLLMAPIKey, "Local/OpenAI-compatible Triage LLM API Key", []byte(strings.TrimSpace(*req.LocalAPIKey))); err != nil {
				writeJSONError(w, http.StatusInternalServerError, "store local llm api key failed")
				return
			}
		}
	}

	if s.settingsPersister != nil {
		if err := s.settingsPersister.SaveTriageConfig(cfg); err != nil {
			writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("persist triage config: %v", err))
			return
		}
	}
	s.engine.SetTriageConfig(cfg)
	writeJSON(w, http.StatusOK, s.buildTriageSettingsDTO(r, scope))
}

func (s *Server) handleTestTriageSettings(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	res := s.engine.TestTriageBackends(r.Context(), scope)
	writeJSON(w, http.StatusOK, res)
}

func writeFrontDeskErr(w http.ResponseWriter, err error) {
	if errors.Is(err, domain.ErrNodeNotOnline) {
		writeJSONError(w, http.StatusServiceUnavailable, "没有符合要求的在线设备，请在「能力 → Hub 与节点」检查连接和可用执行器。")
		return
	}
	if errors.Is(err, domain.ErrCapacityFull) {
		writeJSONError(w, http.StatusConflict, "设备都在忙，请在「统计 → 运行与诊断」查看当前工作。")
		return
	}
	writeTopologyErr(w, err)
}

func (s *Server) buildTriageSettingsDTO(r *http.Request, scope domain.AuthScope) triageSettingsDTO {
	cfg := s.engine.TriageConfig()
	mode := cfg.Mode
	if mode == "" {
		mode = domain.TriageModeAuto
	}
	jevURL := cfg.JevURL
	if jevURL == "" {
		jevURL = engine.DefaultJevEndpoint
	}
	jevModel := cfg.JevModel
	if jevModel == "" {
		jevModel = engine.DefaultJevModel
	}
	timeoutMS := cfg.TimeoutMS
	if timeoutMS <= 0 {
		timeoutMS = engine.DefaultTriageTimeoutMS
	}
	jevSet, localSet := s.engine.TriageSecretStatus(r.Context(), scope)
	rules := cfg.Rules
	if rules == nil {
		rules = []domain.TriageRule{}
	}
	return triageSettingsDTO{
		Mode:                  mode,
		JevURL:                jevURL,
		JevModel:              jevModel,
		LocalURL:              cfg.LocalURL,
		LocalModel:            cfg.LocalModel,
		TimeoutMS:             timeoutMS,
		DisambiguateThreshold: cfg.EffectiveDisambiguateThreshold(),
		AutoCrystallizeTurns:  cfg.EffectiveAutoCrystallizeTurns(),
		Rules:                 rules,
		SpaceModes:            cfg.SpaceModes,
		JevKeyConfigured:      jevSet,
		LocalKeyConfigured:    localSet,
	}
}

func validateHTTPURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("must be a valid http:// or https:// URL")
	}
	return nil
}

var (
	mdLinkPattern  = regexp.MustCompile(`\[([^\]]+)\]\([^)]+\)`)
	mdNoisePattern = regexp.MustCompile("[`*_~#>]+")
)

func stripInlineMarkdown(raw string) string {
	s := mdLinkPattern.ReplaceAllString(raw, "$1")
	s = mdNoisePattern.ReplaceAllString(s, "")
	return strings.Join(strings.Fields(s), " ")
}

func truncateText(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "…"
}

func isTransientDispatchStatusLine(raw string) bool {
	s := strings.TrimSpace(raw)
	switch s {
	case "正在后台调度执行…", "正在后台执行…", "已收到你的指令，正在推进…",
		"已收到补充指令，推进中…", "已按你的确认收到新指令，推进中…",
		"已恢复推进计划，正在重新调度…":
		return true
	}
	return strings.HasPrefix(s, "推进计划：正在执行「")
}
