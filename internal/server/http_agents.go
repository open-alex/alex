package server

import (
	"context"
	"net/http"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/mcp"
)

// HandleAgentDispatch is the only external delivery path for confirmed A2A messages.
func (s *Server) HandleAgentDispatch(ctx context.Context, task domain.OutboxTask) error {
	return s.engine.DeliverAgent(ctx, task, mcp.DelegateText)
}

func agentDTO(a domain.ExternalAgent) openapi.AgentRecord {
	return openapi.AgentRecord{Id: a.ID, Name: a.Name, Endpoint: a.Endpoint, Version: a.Version, Skills: a.Skills, Enabled: a.Enabled, Retired: a.Retired}
}

func (s *Server) handleAgentDirectory(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	w.Header().Set("Cache-Control", "private, no-store")
	// An agent capability token cannot authorize or inspect peer delegations.
	if extractBearer(r.Header.Get("Authorization")) != "" {
		writeJSONError(w, 403, "仅可在登录后的网页管理外部委托")
		return
	}
	space := r.PathValue("space")
	if r.Method == http.MethodGet {
		agents, receipts, err := s.engine.AgentDirectory(r.Context(), scope, space)
		if err != nil {
			writeJSONError(w, statusForDomainErr(err), "无法读取外部委托")
			return
		}
		out := openapi.AgentDirectory{Agents: make([]openapi.AgentRecord, 0, len(agents)), Receipts: make([]openapi.AgentReceipt, 0, len(receipts))}
		for _, agent := range agents {
			out.Agents = append(out.Agents, agentDTO(agent))
		}
		for _, receipt := range receipts {
			out.Receipts = append(out.Receipts, openapi.AgentReceipt{Id: receipt.ID, AgentId: receipt.AgentID, State: receipt.State, Recorded: receipt.Recorded, Result: receipt.Result})
		}
		writeJSON(w, 200, out)
		return
	}
	var in openapi.AgentAction
	if err := readJSON(w, r, &in); err != nil {
		writeJSONError(w, 400, "无效的委托操作")
		return
	}
	c := engine.AgentChoice{Space: space, Action: in.Action, ID: in.Id, Message: in.Message, RequestID: in.RequestId, Confirmation: in.Confirmation}
	if c.Action == "preview" || c.Action == "register" {
		card, err := mcp.ReviewCard(in.Card)
		if err != nil {
			writeJSONError(w, 400, "请提供支持纯文本、公开 HTTPS、无需凭据的 A2A 0.3.0 JSON-RPC 名片")
			return
		}
		if c.Action == "preview" {
			writeJSON(w, 200, agentDTO(card))
			return
		}
		c.Card = card
	}
	var card domain.ExternalAgent
	var err error
	if c.Action == "refresh" {
		card, err = s.engine.RefreshAgentTask(r.Context(), scope, c, mcp.ReadAgentTask)
	} else {
		card, err = s.engine.ApplyAgentChoice(r.Context(), scope, c)
	}
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), "无法提交。请检查地址是否已登记、状态或授权是否已变化，请勿重复发送。")
		return
	}
	writeJSON(w, 200, agentDTO(card))
}
