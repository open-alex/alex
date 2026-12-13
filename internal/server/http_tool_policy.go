package server

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
)

func (s *Server) handleToolPolicy(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	w.Header().Set("Cache-Control", "private, no-store")
	space := r.PathValue("space")
	sp, err := s.store.Spaces().GetSpace(r.Context(), scope, space)
	if err != nil || sp.ID != space || sp.OwnerUserID != scope.UserID || extractBearer(r.Header.Get("Authorization")) != "" {
		writeJSONError(w, 403, "请在本人的空间中管理工具")
		return
	}
	if r.Method == http.MethodGet {
		policies, err := s.store.Capabilities().ToolPolicies(r.Context(), scope, space)
		if err != nil {
			writeJSONError(w, 500, "读取范围失败")
			return
		}
		calls, err := s.store.Capabilities().RecentToolCalls(r.Context(), scope, space)
		if err != nil {
			writeJSONError(w, 500, "读取使用记录失败")
			return
		}
		out := openapi.ToolDirectory{Policies: make([]openapi.ToolPolicy, 0, len(policies)), Receipts: make([]openapi.ToolReceipt, 0, len(calls))}
		for _, p := range policies {
			out.Policies = append(out.Policies, openapi.ToolPolicy{Key: p.Key, Enabled: p.Enabled, Nodes: p.Nodes, Version: p.Version})
		}
		for _, c := range calls {
			out.Receipts = append(out.Receipts, openapi.ToolReceipt{Key: c.Key, Action: c.Action, Node: c.Node, Run: c.Run, Thread: c.Thread, At: c.At, Ok: c.OK})
		}
		writeJSON(w, 200, out)
		return
	}
	var input openapi.ToolPolicy
	if err := readJSON(w, r, &input); err != nil || input.Version < 0 || len(input.Nodes) > 128 || !s.knownTool(r.Context(), scope, space, input.Key) {
		writeJSONError(w, 400, "请检查能力名称和来源")
		return
	}
	err = s.store.WithTx(r.Context(), func(ctx context.Context, tx domain.Repos) error {
		nodes, err := tx.Nodes().ListNodes(ctx, scope)
		if err != nil {
			return err
		}
		available := make(map[string]bool, len(nodes))
		for _, n := range nodes {
			if n.OwnerUserID == scope.UserID {
				available[n.ID] = true
			}
		}
		for _, id := range input.Nodes {
			if !available[id] {
				return domain.ErrForbidden
			}
			delete(available, id)
		}
		if err := tx.Capabilities().SaveToolPolicy(ctx, scope, space, domain.ToolPolicy{Key: input.Key, Nodes: input.Nodes, Enabled: input.Enabled, Version: input.Version}); err != nil {
			return err
		}
		now := time.Now().UTC()
		ev := domain.Event{ID: domain.NewID(), SpaceID: space, ActorUserID: scope.UserID, TraceID: obs.GetCorrelation(ctx).TraceID, Source: "gateway", Kind: "capability.scope.changed", Visibility: domain.VisibilityPrivate, Identity: domain.IdentityOwner, Summary: "已更新当前空间的工具使用范围", OccurredAt: now}
		if err := tx.Events().AppendEvent(ctx, scope, ev); err != nil {
			return err
		}
		return tx.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{ID: domain.NewID(), Topic: engine.OutboxInboxChanged, PayloadJSON: []byte("{}"), TraceID: ev.TraceID, RunAt: now, MaxAttempts: 3, IdempotencyKey: ev.ID})
	})
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), "保存失败，范围可能已变化，请重新加载")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) knownTool(ctx context.Context, scope domain.AuthScope, space, key string) bool {
	if name, ok := strings.CutPrefix(key, "mcp:"); ok && s.mcpGW != nil {
		for _, m := range s.mcpGW.ListExternalServers() {
			if m.Name == name {
				return true
			}
		}
	}
	if path, ok := strings.CutPrefix(key, "skill:"); ok && s.brain != nil {
		doc, err := s.brain.ReadDoc(ctx, scope, path, domain.VisibilityPrivate)
		return err == nil && doc.Path == path && doc.Category == "skills" && (doc.SpaceID == space || doc.SpaceID == domain.SharedSpaceID || doc.SpaceID == "" && strings.HasPrefix(doc.Path, "shared/skills/"))
	}
	return false
}
