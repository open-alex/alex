package server

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/open-alex/alex/api/gen/nodepb"
	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
)

func (s *Server) handleThreadCatalog(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	q := r.URL.Query()
	filter := domain.ThreadFilter{Catalog: true, IncludeSystem: q.Get("include_system") == "true", ExcludeArchived: q.Get("exclude_archived") == "true", SpaceID: q.Get("space_id"), Topic: strings.TrimSpace(q.Get("topic")), Search: strings.TrimSpace(q.Get("q")), Cursor: q.Get("cursor"), Limit: 60}
	if filter.SpaceID == "" || len(filter.Search) > 512 {
		writeJSONError(w, 400, "请选择空间，并缩短搜索内容")
		return
	}
	threads, err := s.store.Threads().ListThreads(r.Context(), scope, filter)
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), "读取会话目录失败")
		return
	}
	rows := make([]openapi.ThreadDTO, 0, len(threads))
	for _, t := range threads {
		rows = append(rows, toThreadDTO(t))
	}
	writeJSON(w, 200, rows)
}

// Step runs belong to the matter's discussion, never to its originating thread.
func (s *Server) reviewRun(ctx context.Context, scope domain.AuthScope, space, threadID, id string) (domain.Run, error) {
	thread, err := s.store.Threads().GetThread(ctx, scope, threadID)
	if err != nil {
		return domain.Run{}, err
	}
	if thread.SpaceID != space || thread.OwnerUserID != scope.UserID {
		return domain.Run{}, domain.ErrForbidden
	}
	run, err := s.store.Runs().GetRun(ctx, scope, id)
	if err != nil {
		return domain.Run{}, err
	}
	if run.TurnID != "" {
		if run.ThreadID != threadID {
			return domain.Run{}, domain.ErrForbidden
		}
	} else {
		m, err := s.store.Matters().GetMatter(ctx, scope, run.MatterID)
		if err != nil {
			return domain.Run{}, err
		}
		if m.ThreadID != threadID || m.SpaceID != space || m.OwnerUserID != scope.UserID {
			return domain.Run{}, domain.ErrForbidden
		}
	}
	return run, nil
}

func (s *Server) handleWorkspaceReview(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	w.Header().Set("Cache-Control", "private, no-store")
	q := r.URL.Query()
	run, err := s.reviewRun(r.Context(), scope, q.Get("space_id"), q.Get("thread_id"), r.PathValue("id"))
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), "该会话没有可访问的运行快照")
		return
	}
	if run.WorktreePath == "" || run.LastCheckpointRef == "" {
		writeJSONError(w, 404, "此运行没有保留 Git 快照")
		return
	}
	if s.nodeHub == nil {
		writeJSONError(w, 503, "节点离线")
		return
	}
	connected, supported := s.nodeHub.HasCapability(run.NodeID, domain.NodeCapWorkspaceReview)
	if !connected {
		writeJSONError(w, 503, "节点离线，重新连接后可读取快照")
		return
	}
	if !supported {
		writeJSONError(w, 501, "请升级执行节点以查看运行快照")
		return
	}
	scopeID := strings.TrimSpace(run.WorktreeScope)
	if scopeID == "" {
		scopeID = strings.TrimSpace(run.MatterID)
	}
	if scopeID == "" {
		scopeID = strings.TrimSpace(run.ThreadID)
	}
	if scopeID == "" {
		scopeID = run.ID
	}
	if strings.Contains(run.WorktreePath, "/runs/"+run.ID+"/") || strings.HasSuffix(run.WorktreePath, "/runs/"+run.ID) {
		scopeID = run.ID
	}
	cmd := &nodepb.ReviewWorkspaceCommand{CommandId: domain.NewID(), TenantId: scope.TenantID, UserId: scope.UserID,
		ScopeId: scopeID, RunId: run.ID, WorktreePath: run.WorktreePath, Checkpoint: run.LastCheckpointRef,
		View: q.Get("view"), Branch: q.Get("branch"), Base: q.Get("base"), Path: q.Get("path"), Revision: q.Get("revision"), Before: q.Get("before") == "true"}
	out, err := s.nodeHub.workspaceReview(r.Context(), run.NodeID, cmd)
	if err != nil {
		writeJSONError(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, out)
}

func (h *NodeHub) workspaceReview(ctx context.Context, nodeID string, cmd *nodepb.ReviewWorkspaceCommand) (openapi.WorkspaceReview, error) {
	var out openapi.WorkspaceReview
	env := &nodepb.Envelope{ProtocolVersion: protocolVersion, RequestId: cmd.CommandId, Traceparent: obs.InjectTraceparent(ctx), SentAtUnixNs: time.Now().UTC().UnixNano(), Payload: &nodepb.Envelope_ReviewWorkspace{ReviewWorkspace: cmd}}
	ack, err := h.sendCommandAndWaitRawAck(ctx, nodeID, cmd.CommandId, env, 12*time.Second)
	if err != nil {
		return out, fmt.Errorf("读取快照超时或节点不可用: %w", err)
	}
	if !ack.Accepted {
		return out, fmt.Errorf("读取快照失败: %s", ack.RejectReason)
	}
	if err := json.Unmarshal(ack.ResultJson, &out); err != nil {
		return out, fmt.Errorf("解析节点快照: %w", err)
	}
	return out, nil
}

func (s *Server) handleTopicEntries(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	t, err := s.store.Threads().GetThread(r.Context(), scope, r.PathValue("id"))
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), "无法读取会话")
		return
	}
	if t.Topic == "" || t.OwnerUserID != scope.UserID {
		writeJSONError(w, 403, "未关联可访问的话题")
		return
	}
	entries, err := s.store.Threads().ListTopicEntries(r.Context(), scope, t.SpaceID, t.Topic, r.URL.Query().Get("cursor"))
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), "读取话题资料失败")
		return
	}
	var plans map[string][]domain.TopicPlan
	if r.URL.Query().Get("plans") == "true" {
		plans, err = engine.TopicPlans(r.Context(), s.store, scope, t, entries)
		if err != nil {
			writeJSONError(w, statusForDomainErr(err), "无法核对计划来源")
			return
		}
	}
	result := make([]openapi.TopicEntryDTO, 0, len(entries))
	for _, e := range entries {
		dto := openapi.TopicEntryDTO{Id: e.ID, ThreadId: e.ThreadID, Kind: e.Kind, Body: e.Body, MatterId: e.MatterID, CreatedAt: e.CreatedAt}
		for _, p := range plans[e.ID] {
			dto.Plans = append(dto.Plans, openapi.TopicPlan{Thread: p.Thread, Title: p.Title, Next: p.Next, Standard: p.Standard, Matter: p.Matter, Questions: p.Questions, QuestionBodies: p.QuestionBodies})
		}
		result = append(result, dto)
	}
	writeJSON(w, 200, result)
}
func (s *Server) handleAddTopicEntry(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.TopicEntryInput
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, 400, "提交内容无效")
		return
	}
	err := s.engine.ShareTopicEntry(r.Context(), scope, domain.TopicEntry{ThreadID: r.PathValue("id"), Topic: req.Topic, Kind: string(req.Kind), Body: req.Body})
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), "未能保存，请检查话题归属和内容")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
