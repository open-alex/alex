package server

import (
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
)

// handleSpaceLiveWork returns the deterministic server-computed LiveWork sidebar snapshot
// for a workspace: primary goal (explicitly referenced by active thread first, then most
// recently discussed active/paused goal) with server-computed verified N/M criteria, latest
// decision across goals (using actual decision time) and resolved gates, grouped open work
// items (loaded with a single batched run query), and inbox summary.
func (s *Server) handleSpaceLiveWork(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	w.Header().Set("Cache-Control", "private, no-store")
	spaceID := strings.TrimSpace(r.PathValue("space"))
	if spaceID == "" {
		spaceID = s.engine.ResolveDefaultSpaceID(r.Context(), scope)
	}
	activeThreadID := strings.TrimSpace(r.URL.Query().Get("thread_id"))
	now := time.Now().UTC()

	// 1. Load open matters, threads, and active (non-expired, non-deferred) gates first so
	// goal selection can honor thread reference and recent discussion recency.
	matters, mErr := s.store.Matters().ListMatters(r.Context(), scope, domain.MatterFilter{SpaceID: spaceID, Limit: 200})
	if mErr != nil {
		writeJSONError(w, http.StatusInternalServerError, mErr.Error())
		return
	}
	threads, tErr := s.store.Threads().ListThreads(r.Context(), scope, domain.ThreadFilter{SpaceID: spaceID, Limit: 200})
	if tErr != nil {
		writeJSONError(w, http.StatusInternalServerError, tErr.Error())
		return
	}
	threadByID := make(map[string]domain.Thread, len(threads))
	for _, th := range threads {
		threadByID[th.ID] = th
	}
	var activeMatterID string
	if activeThreadID != "" {
		for _, m := range matters {
			if m.ThreadID == activeThreadID {
				activeMatterID = m.ID
				break
			}
		}
	}

	openGates, ogErr := s.store.Gates().ListOpenGates(r.Context(), scope, spaceID, -1)
	if ogErr != nil {
		writeJSONError(w, http.StatusInternalServerError, ogErr.Error())
		return
	}
	openGateMatters := make(map[string]int, len(openGates))
	for _, g := range openGates {
		if g.ExpiresAt != nil && !g.ExpiresAt.After(now) {
			continue
		}
		if g.DeferredUntil != nil && g.DeferredUntil.After(now) {
			continue
		}
		if g.MatterID != "" {
			openGateMatters[g.MatterID]++
		}
	}

	// 2. Goals: select current goal by (a) explicit active thread/matter reference, then
	// (b) most recently discussed active/paused goal; find most recent true decision timestamp.
	goals, _, gErr := s.engine.GoalOverview(r.Context(), scope, spaceID)
	if gErr != nil {
		writeJSONError(w, statusForDomainErr(gErr), gErr.Error())
		return
	}
	var currentGoal *openapi.LiveWorkGoalDTO
	var bestGoal *domain.GoalRevision
	var bestGoalRef bool
	var bestGoalRank int
	var bestGoalActivity time.Time
	var recentDecision *openapi.LiveWorkDecisionDTO
	var recentDecisionTime time.Time

	for i := range goals {
		g := &goals[i]
		if g.Status == "vision" {
			continue
		}
		if g.Decision != "" {
			decTime := goalDecisionTime(*g)
			if recentDecision == nil || decTime.After(recentDecisionTime) {
				gid := g.Id
				detail := strings.TrimSpace(g.Rationale)
				if detail == "" {
					detail = strings.TrimSpace(g.Reason)
				}
				recentDecisionTime = decTime
				atStr := g.DecisionAt
				if atStr == "" && !decTime.IsZero() {
					atStr = decTime.UTC().Format(time.RFC3339Nano)
				}
				if atStr == "" {
					atStr = g.Recorded
				}
				dec := openapi.LiveWorkDecisionDTO{
					Kind:   openapi.Goal,
					Id:     g.Id,
					Title:  g.Decision,
					At:     atStr,
					GoalId: &gid,
				}
				if detail != "" {
					dec.Detail = &detail
				}
				if g.DecisionSource != "" {
					ts := g.DecisionSource
					dec.ThreadId = &ts
				}
				recentDecision = &dec
			}
		}
		explicitRef := goalMatchesThread(*g, activeThreadID, activeMatterID)
		rank := goalAttentionRank(*g)
		activity := goalDiscussionTime(*g, threadByID)
		if bestGoal == nil ||
			(explicitRef && !bestGoalRef) ||
			(explicitRef == bestGoalRef && rank < bestGoalRank) ||
			(explicitRef == bestGoalRef && rank == bestGoalRank && activity.After(bestGoalActivity)) {
			bestGoal = g
			bestGoalRef = explicitRef
			bestGoalRank = rank
			bestGoalActivity = activity
		}
	}
	if bestGoal != nil {
		verified, total := bestGoal.VerifiedCounts(now)
		next := bestGoal.Next
		standard := bestGoal.Standard
		evidence := bestGoal.Evidence
		blocker := bestGoal.Blocker
		due := bestGoal.Due
		currentGoal = &openapi.LiveWorkGoalDTO{
			Id:            bestGoal.Id,
			Name:          bestGoal.Name,
			Status:        bestGoal.Status,
			Phase:         bestGoal.Phase,
			Next:          &next,
			Standard:      &standard,
			Evidence:      &evidence,
			VerifiedCount: verified,
			TotalCriteria: total,
			Blocker:       &blocker,
			Due:           &due,
		}
	}

	// 3. Recent resolved gate decision (compare parsed timestamps against goal decision).
	if resolvedGates, rErr := s.store.Gates().ListRecentResolvedGates(r.Context(), scope, spaceID, 3); rErr == nil && len(resolvedGates) > 0 {
		g := resolvedGates[0]
		resolvedAt := g.UpdatedAt
		if g.ResolvedAt != nil {
			resolvedAt = *g.ResolvedAt
		}
		resolvedUTC := resolvedAt.UTC()
		if recentDecision == nil || resolvedUTC.After(recentDecisionTime) {
			detail := strings.TrimSpace(g.DecisionNote)
			if detail == "" {
				detail = strings.TrimSpace(g.ChosenOption)
			}
			dec := openapi.LiveWorkDecisionDTO{
				Kind:  openapi.Gate,
				Id:    g.ID,
				Title: g.Title,
				At:    resolvedUTC.Format(time.RFC3339Nano),
			}
			if detail != "" {
				dec.Detail = &detail
			}
			if g.ThreadID != "" {
				tid := g.ThreadID
				dec.ThreadId = &tid
			}
			recentDecision = &dec
		}
	}

	// 4. Open matters -> single batched run query (zero N+1) -> LiveWork items & counts.
	openMatters := make([]domain.Matter, 0, len(matters))
	openMatterIDs := make([]string, 0, len(matters))
	for _, m := range matters {
		if strings.HasPrefix(m.SourceChannel, "system:") {
			continue
		}
		if m.State == domain.MatterStateDone || m.State == domain.MatterStateCanceled {
			continue
		}
		openMatters = append(openMatters, m)
		openMatterIDs = append(openMatterIDs, m.ID)
	}
	runsByMatter := make(map[string][]domain.Run, len(openMatterIDs))
	if len(openMatterIDs) > 0 {
		allRuns, runErr := s.store.Runs().ListRunsByMatters(r.Context(), scope, openMatterIDs)
		if runErr != nil {
			writeJSONError(w, http.StatusInternalServerError, runErr.Error())
			return
		}
		for _, run := range allRuns {
			runsByMatter[run.MatterID] = append(runsByMatter[run.MatterID], run)
		}
	}

	items := make([]openapi.LiveWorkItemDTO, 0, len(openMatters))
	topicSet := make(map[string]struct{})
	counts := openapi.LiveWorkCountsDTO{}
	for _, m := range openMatters {
		th := threadByID[m.ThreadID]
		topic := strings.TrimSpace(th.Topic)
		if topic == "" {
			topic = "独立对话"
		}
		topicSet[topic] = struct{}{}
		var isRunning, isPendingStop, hasRunNeeds bool
		var latestSummary string
		for _, run := range runsByMatter[m.ID] {
			if run.State == domain.RunStateRunning || run.State == domain.RunStateQueued || run.State == domain.RunStateDispatching {
				isRunning = true
			}
			if run.State == domain.RunStateCancelling {
				isPendingStop = true
			}
			if run.State == domain.RunStateAwaitingApproval || run.State == domain.RunStateOutcomeUnknown {
				hasRunNeeds = true
			}
			if strings.TrimSpace(run.Summary) != "" {
				latestSummary = strings.TrimSpace(run.Summary)
			}
		}
		if latestSummary == "" {
			latestSummary = strings.TrimSpace(m.ContextPack.Intent)
		}
		hasActiveGate := openGateMatters[m.ID] > 0
		isNeeds := hasActiveGate || hasRunNeeds || m.State == domain.MatterStateWaitingHuman || (m.State == domain.MatterStateVerifying && !isRunning)
		isWaiting := m.State == domain.MatterStateWaitingExternal
		statusLabel := liveWorkStatusLabel(m.State, isRunning, isPendingStop, hasActiveGate || hasRunNeeds)

		counts.Open++
		if isRunning {
			counts.Working++
		}
		if isNeeds {
			counts.Needs++
		}
		if isWaiting {
			counts.Waiting++
		}
		ch := strings.TrimSpace(m.SourceChannel)
		if ch == "" {
			ch = strings.TrimSpace(th.SourceChannel)
		}
		updatedAt := m.UpdatedAt
		archived := th.State == domain.ThreadStateArchived
		items = append(items, openapi.LiveWorkItemDTO{
			MatterId:       m.ID,
			ThreadId:       m.ThreadID,
			Title:          m.Title,
			Topic:          topic,
			StatusLabel:    statusLabel,
			Summary:        &latestSummary,
			Channel:        &ch,
			UpdatedAt:      &updatedAt,
			Running:        isRunning,
			Needs:          isNeeds,
			Waiting:        isWaiting,
			PendingStop:    isPendingStop,
			ArchivedThread: &archived,
		})
	}
	counts.Topics = len(topicSet)
	sort.Slice(items, func(i, j int) bool {
		ri, rj := liveWorkItemRank(items[i]), liveWorkItemRank(items[j])
		if ri != rj {
			return ri < rj
		}
		if items[i].UpdatedAt != nil && items[j].UpdatedAt != nil && !items[i].UpdatedAt.Equal(*items[j].UpdatedAt) {
			return items[i].UpdatedAt.After(*items[j].UpdatedAt)
		}
		return items[i].MatterId > items[j].MatterId
	})

	// 5. Inbox unread/pending counts.
	var inboxSummary openapi.LiveWorkInboxDTO
	if page, iErr := s.engine.Inbox(r.Context(), scope, spaceID, domain.InboxFilter{Filter: "counts"}); iErr == nil {
		inboxSummary.Unread = page.Unread
		inboxSummary.Pending = page.Pending
	}

	writeJSON(w, http.StatusOK, openapi.LiveWorkSummaryDTO{
		SpaceId:        spaceID,
		CurrentGoal:    currentGoal,
		RecentDecision: recentDecision,
		Counts:         counts,
		Items:          items,
		Inbox:          inboxSummary,
	})
}

func goalMatchesThread(g domain.GoalRevision, threadID, matterID string) bool {
	if threadID != "" {
		if g.Thread == threadID || g.DecisionSource == threadID || g.ProofSource == threadID || slices.Contains(g.RelatedThreads, threadID) {
			return true
		}
	}
	if matterID != "" && g.Matter == matterID {
		return true
	}
	return false
}

func goalDiscussionTime(g domain.GoalRevision, threadByID map[string]domain.Thread) time.Time {
	best := parseISOOrZero(g.Recorded)
	considerThread := func(tid string) {
		if tid == "" {
			return
		}
		th, ok := threadByID[tid]
		if !ok {
			return
		}
		if th.LastTurnAt != nil && th.LastTurnAt.After(best) {
			best = th.LastTurnAt.UTC()
		}
		if th.UpdatedAt.After(best) {
			best = th.UpdatedAt.UTC()
		}
	}
	considerThread(g.Thread)
	considerThread(g.DecisionSource)
	considerThread(g.ProofSource)
	for _, tid := range g.RelatedThreads {
		considerThread(tid)
	}
	return best
}

func goalDecisionTime(g domain.GoalRevision) time.Time {
	if t := parseISOOrZero(g.DecisionAt); !t.IsZero() {
		return t
	}
	if g.DecisionOrder != "" {
		prefix, _, _ := strings.Cut(g.DecisionOrder, ":")
		if ns, err := strconv.ParseInt(strings.TrimLeft(prefix, "0"), 10, 64); err == nil && ns > 0 {
			return time.Unix(0, ns).UTC()
		}
	}
	if g.Action == "decision" || (g.Action == "share" && g.ShareRole == "conclusion") {
		return parseISOOrZero(g.Recorded)
	}
	return time.Time{}
}

func parseISOOrZero(raw string) time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC()
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC()
	}
	return time.Time{}
}

func goalAttentionRank(g domain.GoalRevision) int {
	switch g.Status {
	case "active":
		return 0
	case "paused":
		return 1
	case "done":
		return 3
	default:
		return 2
	}
}

func liveWorkItemRank(it openapi.LiveWorkItemDTO) int {
	switch {
	case it.Needs:
		return 0
	case it.Running:
		return 1
	case it.Waiting:
		return 2
	case it.PendingStop:
		return 3
	default:
		return 4
	}
}

func liveWorkStatusLabel(state domain.MatterState, running, pendingStop, hasGate bool) string {
	switch {
	case pendingStop:
		return "正在停止"
	case hasGate || state == domain.MatterStateWaitingHuman:
		return "待确认"
	case state == domain.MatterStateVerifying:
		return "待验收"
	case running:
		return "执行中"
	case state == domain.MatterStateWaitingExternal:
		return "等待外部"
	default:
		return "进行中"
	}
}
