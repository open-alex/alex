package server

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/reactor"
)

// HandleGoalChanged never includes goal content in a tenant-wide event.
func (s *Server) HandleGoalChanged(ctx context.Context, task domain.OutboxTask) error {
	var n engine.GoalNotice
	if err := json.Unmarshal(task.PayloadJSON, &n); err != nil {
		return err
	}
	if n.Turn == "" {
		s.broker.Publish(task.TenantID, engine.OutboxGoalChanged, map[string]bool{"refresh": true})
		return nil
	}
	scope := domain.AuthScope{TenantID: task.TenantID, UserID: n.User}
	main, err := s.store.Threads().GetMainThread(ctx, scope, n.Space)
	if err != nil {
		return err
	}
	turn, err := s.store.Threads().GetTurn(ctx, scope, n.Turn)
	if err != nil {
		return err
	}
	if main.OwnerUserID != n.User || turn.ThreadID != main.ID {
		return domain.ErrForbidden
	}
	now := time.Now().UTC()
	decision := s.goalPolicy.Evaluate(reactor.NotificationRequest{UserID: n.User, MatterID: n.Matter, DedupKey: task.IdempotencyKey, Priority: domain.GatePriorityNormal, Kind: engine.OutboxGoalChanged}, now)
	data := map[string]any{"refresh": true, "notice": true, "escalate_external": decision.Deliver, "presence_reason": decision.Reason}
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	err = s.store.Events().AppendEvent(ctx, scope, domain.Event{ID: task.ID, Source: "presence", Visibility: domain.VisibilityPrivate, Kind: "decision.presence.evaluated", SpaceID: n.Space, ThreadID: main.ID, MatterID: n.Matter, Summary: decision.Reason, PayloadJSON: raw, TraceID: task.TraceID, OccurredAt: now})
	if errors.Is(err, domain.ErrConflict) {
		return nil
	}
	if err != nil {
		return err
	}
	s.broker.Publish(task.TenantID, engine.OutboxGoalChanged, data)
	return nil
}

func (s *Server) handleGoals(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	w.Header().Set("Cache-Control", "private, no-store")
	space := r.PathValue("space")
	if r.Method == http.MethodGet {
		q := r.URL.Query()
		before, err := strconv.Atoi(q.Get("before"))
		if q.Get("before") != "" && (err != nil || before < 1) {
			writeJSONError(w, 400, "历史游标无效")
			return
		}
		var rows []domain.GoalRevision
		var work map[string]domain.GoalWork
		if id := q.Get("goal"); id == "" {
			rows, work, err = s.engine.GoalOverview(r.Context(), scope, space)
		} else {
			rows, err = s.engine.Goals(r.Context(), scope, space, id, before)
		}
		if err != nil {
			writeJSONError(w, statusForDomainErr(err), "无法读取目标")
			return
		}
		var applied map[string][]int
		if turn := q.Get("import_turn"); turn != "" {
			applied, err = s.store.Goals().GoalImportRows(r.Context(), scope, space, turn)
			if err != nil {
				writeJSONError(w, 500, "无法核对已录入的来源")
				return
			}
		}
		out := make([]openapi.GoalRevision, 0, len(rows))
		for _, g := range rows {
			dto := mapGoalRevision(g)
			dto.ImportedRows = applied[g.Id]
			if w, ok := work[g.Id]; ok {
				dto.Work = &openapi.GoalWork{OriginThread: w.OriginThread, OriginEntry: w.OriginEntry, MatterThread: w.MatterThread, MatterState: w.MatterState, GateState: w.GateState, PendingGates: w.PendingGates, GateAt: w.GateAt, RunCreatedAt: w.RunCreatedAt}
				if len(w.ActiveRunStates) > 0 {
					dto.Work.ActiveRunStates = &w.ActiveRunStates
				}
				if w.Execution != nil {
					dto.Work.Execution = executionDTO(*w.Execution)
				}
			}
			out = append(out, dto)
		}
		writeJSON(w, 200, out)
		return
	}
	var req openapi.GoalBatch
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, 400, "目标请求格式无效")
		return
	}
	if len(req.Changes) == 1 && req.Changes[0].Action == "request_next" {
		c := req.Changes[0]
		if err := s.engine.RequestGoalNext(r.Context(), scope, space, c.Id, c.Version); err != nil {
			writeJSONError(w, statusForDomainErr(err), "当前步骤、版本或授权已变化，请回查总台和原事项。")
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	changes := make([]domain.GoalChange, 0, len(req.Changes))
	for _, c := range req.Changes {
		changes = append(changes, mapGoalChange(c))
	}
	if err := s.engine.ChangeGoals(r.Context(), scope, space, req.Key, changes); err != nil {
		writeJSONError(w, statusForDomainErr(err), "未写入。请核对版本、来源、阶段状态及有效证据，刷新后重试。")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
func mapGoalChange(x openapi.GoalChange) domain.GoalChange {
	y := domain.GoalChange{ImportRow: x.ImportRow, Criterion: x.Criterion, Cursor: x.Cursor, ProjectIDs: x.ProjectIds, RelatedThreads: x.RelatedThreads, RequiredChildren: x.RequiredChildren,
		Action:   x.Action,
		Id:       x.Id,
		Version:  x.Version,
		Name:     x.Name,
		Vision:   x.Vision,
		Parent:   x.Parent,
		Cycle:    x.Cycle,
		Due:      x.Due,
		Standard: x.Standard,
		Next:     x.Next,
		Blocker:  x.Blocker,
		Note:     x.Note,
		Reason:   x.Reason,
		Evidence: x.Evidence,
		Expires:  x.Expires,
		Thread:   x.Thread,
		Matter:   x.Matter,
		Turn:     x.Turn,
		Entry:    x.Entry,
		Owner:    x.Owner,
		Kind:     x.Kind,
	}
	for _, r := range x.Reviews {
		review := domain.GoalEntryReview{Entry: r.Entry, Role: r.Role, Reason: r.Reason}
		for _, p := range r.Plans {
			review.Plans = append(review.Plans, domain.TopicPlan{Thread: p.Thread, Title: p.Title, Next: p.Next, Standard: p.Standard, Matter: p.Matter, Questions: p.Questions})
		}
		y.Reviews = append(y.Reviews, review)
	}
	if x.Metrics != nil {
		y.Metrics = make([]domain.GoalMetric, 0, len(x.Metrics))
		for _, m := range x.Metrics {
			y.Metrics = append(y.Metrics, domain.GoalMetric{Name: m.Name, Unit: m.Unit, Direction: m.Direction, Baseline: m.Baseline, Current: m.Current, Target: m.Target})
		}
	}
	return y
}
func mapGoalRevision(x domain.GoalRevision) openapi.GoalRevision {
	y := openapi.GoalRevision{FollowStep: x.FollowStep, ShareRole: x.ShareRole, Metrics: []openapi.GoalMetric{},
		Id:             x.Id,
		Version:        x.Version,
		Name:           x.Name,
		Vision:         x.Vision,
		Parent:         x.Parent,
		Cycle:          x.Cycle,
		Due:            x.Due,
		Standard:       x.Standard,
		Next:           x.Next,
		Blocker:        x.Blocker,
		Note:           x.Note,
		Reason:         x.Reason,
		Evidence:       x.Evidence,
		Expires:        x.Expires,
		Thread:         x.Thread,
		Matter:         x.Matter,
		Turn:           x.Turn,
		Entry:          x.Entry,
		Owner:          x.Owner,
		Kind:           x.Kind,
		Phase:          x.Phase,
		Status:         x.Status,
		Decision:       x.Decision,
		DecisionAt:     x.DecisionAt,
		Previous:       x.Previous,
		Rationale:      x.Rationale,
		Action:         x.Action,
		Recorded:       x.Recorded,
		Source:         x.Source,
		Pending:        x.Pending,
		DecisionSource: x.DecisionSource,
		ProofSource:    x.ProofSource,
	}
	for _, check := range x.Checklist() {
		y.Checks = append(y.Checks, openapi.GoalCheck{Criterion: check.Criterion, Evidence: check.Evidence, Expires: check.Expires, Thread: check.Thread, Version: check.Version})
	}
	y.ImportThread, y.ImportTurn = x.ImportThread, x.ImportTurn
	y.Started = x.Started
	y.Topics = x.Topics
	if x.ProjectIDs != nil {
		y.ProjectIds = &x.ProjectIDs
	}
	if x.RelatedThreads != nil {
		y.RelatedThreads = &x.RelatedThreads
	}
	if x.RequiredChildren != nil {
		y.RequiredChildren = &x.RequiredChildren
	}
	for _, m := range x.Metrics {
		y.Metrics = append(y.Metrics, openapi.GoalMetric{Name: m.Name, Unit: m.Unit, Direction: m.Direction, Baseline: m.Baseline, Current: m.Current, Target: m.Target})
	}
	return y
}
