package hub

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/sag2"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/store"
)

// NodeFSClient executes scoped filesystem read/write RPCs on a target Node.
type NodeFSClient interface {
	ReadFile(ctx context.Context, nodeID domain.NodeID, p protocol.NodeFSReadParams) (protocol.NodeFSReadResult, error)
	WriteFile(ctx context.Context, nodeID domain.NodeID, p protocol.NodeFSWriteParams) (protocol.NodeFSWriteResult, error)
}

// SessionSender sends a message or follow-up turn to another session via the Hub.
type SessionSender func(ctx context.Context, from domain.Session, targetSessionID domain.SessionID, message string, notification bool) (map[string]any, error)

// MCPGateway evaluates every tool call forwarded by a Node's UDS mcp-shim
// against Policy + Persona Allowlist + Session ScopeRoots before executing.
type MCPGateway struct {
	hub            *Hub
	recordTool     func(context.Context, domain.ToolRun)
	mu             sync.RWMutex
	store          *store.Store
	vault          *store.Vault
	feishuClient   feishu.Client
	nodeFS         NodeFSClient
	sessionSender  SessionSender
	sag2Idx        *sag2.Index
	consumedGrants map[domain.ApprovalID]bool
}

func NewMCPGateway(st *store.Store, vault *store.Vault) *MCPGateway {
	return &MCPGateway{
		store:          st,
		vault:          vault,
		consumedGrants: make(map[domain.ApprovalID]bool),
	}
}

func (g *MCPGateway) SetFeishuClient(c feishu.Client) {
	g.mu.Lock()
	g.feishuClient = c
	g.mu.Unlock()
}

func (g *MCPGateway) SetNodeFS(fs NodeFSClient) {
	g.mu.Lock()
	g.nodeFS = fs
	g.mu.Unlock()
}

func (g *MCPGateway) SetSessionSender(fn SessionSender) {
	g.mu.Lock()
	g.sessionSender = fn
	g.mu.Unlock()
}

func (g *MCPGateway) SetSAG2(idx *sag2.Index) {
	g.mu.Lock()
	g.sag2Idx = idx
	g.mu.Unlock()
}

func (g *MCPGateway) sag2() *sag2.Index {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.sag2Idx
}

func (g *MCPGateway) feishu() feishu.Client {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.feishuClient
}

func (g *MCPGateway) fsClient() NodeFSClient {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.nodeFS
}

func (g *MCPGateway) sender() SessionSender {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.sessionSender
}

func (g *MCPGateway) Handle(ctx context.Context, req protocol.MCPProxyRequest) protocol.MCPProxyResponse {
	started := time.Now().UTC()
	sess, err := g.store.GetSession(ctx, req.SessionID)
	if err != nil {
		return protocol.MCPProxyResponse{Allowed: false, Reason: fmt.Sprintf("unknown session %q", req.SessionID)}
	}
	if sess.NodeID != req.NodeID {
		return protocol.MCPProxyResponse{Allowed: false, Reason: "session node mismatch"}
	}
	th, err := g.store.GetThread(ctx, sess.ThreadID)
	if err != nil {
		return protocol.MCPProxyResponse{Allowed: false, Reason: "session thread not found"}
	}
	var (
		allow            []string
		trustDomain      = domain.TrustDomainOwner
		chatPersonaAllow []string
		external         string // the chat outside, if there is one
	)
	if th.ChatID != "" {
		if ch, cErr := g.store.GetChat(ctx, th.ChatID); cErr == nil {
			if strings.TrimSpace(ch.TrustDomain) != "" {
				trustDomain = ch.TrustDomain
			}
			chatPersonaAllow = ch.PersonaTools
			external = cmp.Or(outside(ch.ExternalChatID), outside(ch.TrustDomain))
		} else {
			return protocol.MCPProxyResponse{Reason: "session chat unavailable"}
		}
	}
	lost := trustDomain == domain.TrustDomainOwner && g.hub != nil && lostOwner(ctx, g.hub, sess.ID)
	if lost {
		trustDomain = domain.ExternalTrustDomain("former-account")
	}
	if th.PersonaID != "" {
		if per, err := g.store.GetPersona(ctx, th.PersonaID); err == nil {
			allow = per.ToolAllow
		}
	}

	binding, _ := protocol.LookupBuiltin(req.ToolName)
	recordRun := func(status, outPreview string) {
		if g.store == nil || (req.ExtensionCatalog && req.ToolName == "alex_extension_list") {
			return
		}
		done := time.Now().UTC()
		var target, input string
		switch {
		case binding.ExtensionCall:
			target, input = externalAudit(req.Arguments)
			outPreview = ""
		case binding.Project, strings.HasPrefix(req.ToolName, "alex_extension_"),
			req.ToolName == "alex_kb_search", req.ToolName == "alex_kb_read",
			req.ToolName == protocol.UserDMTool, req.ToolName == protocol.UserAuthTool,
			req.ToolName == protocol.PrivateImageTool, req.ToolName == "alex_im_history", req.ToolName == "alex_im_search", req.ToolName == protocol.MeetTool:
			outPreview = ""
		default:
			input = string(req.Arguments)
			var argMap map[string]any
			if json.Unmarshal(req.Arguments, &argMap) == nil {
				for _, k := range []string{"path", "doc_id", "session_id", "name", "query", "chat_id"} {
					if v, ok := argMap[k].(string); ok && v != "" {
						target = v
						break
					}
				}
			}
		}
		run := domain.ToolRun{
			SessionID:     sess.ID,
			ThreadID:      th.ID,
			Kind:          "mcp",
			Tool:          req.ToolName,
			Target:        target,
			InputPreview:  input,
			OutputPreview: outPreview,
			Status:        status,
			DurationMS:    done.Sub(started).Milliseconds(),
			StartedAt:     started,
			CompletedAt:   &done,
		}
		if g.recordTool != nil {
			g.recordTool(ctx, run)
		} else {
			_, _ = g.store.UpsertToolRun(ctx, run)
		}
	}

	if domain.InGroup(external) {
		res, err := groupTool(ctx, g.hub, sess, th, req.ToolName, req.Arguments)
		if err != nil {
			recordRun("refused", err.Error())
			return protocol.MCPProxyResponse{Reason: err.Error()}
		}
		raw, _ := json.Marshal(res)
		recordRun("ok", string(raw))
		return protocol.MCPProxyResponse{Allowed: true, Result: raw}
	}
	var extension protocol.ToolAction
	if binding.ExtensionCall {
		extension = extensionPolicy(ctx, g.hub, req.Arguments)
	}
	asksHim := binding.Plan == protocol.PlanQuestion // which a turn that only reads may do
	decision := protocol.EvaluateToolPolicyWithContext(
		req.ToolName,
		req.Arguments,
		allow,
		sess.ScopeRoots,
		protocol.ToolPolicyContext{
			ExtensionRead:    extension == protocol.ActionAllow,
			ReadOnly:         sess.PermissionMode == domain.PermPlan && !asksHim && (binding.Plan != protocol.PlanOwnerRequest || !wrapOnly(req.Arguments) && !mayAsk(ctx, g.hub, sess)),
			TrustDomain:      trustDomain,
			ChatPersonaAllow: chatPersonaAllow,
		},
	)
	if extension == protocol.ActionDeny {
		decision = protocol.PolicyDecision{Action: protocol.ActionDeny, Reason: say.T("连接未授权、参数不符或版本已变化")}
	}
	if lost && decision.Action == protocol.ActionDeny {
		decision.Reason = say.T(accountChanged)
	}
	if (binding.Project || strings.HasPrefix(req.ToolName, "alex_extension_")) && (!g.hub.extensionOwner(ctx, sess) || len(req.Arguments) > 32768 || store.RedactAndBoundPreview(string(req.Arguments), 32768) != string(req.Arguments)) {
		decision.Action = protocol.ActionDeny
		decision.Reason = say.T("只有本人的主助理能用，也不能传入凭据")
	}
	if decision.Action != protocol.ActionDeny {
		if e := letsTool(ctx, g.hub, sess, th, req.ToolName, req.Arguments); e != nil {
			decision.Action, decision.Reason = protocol.ActionDeny, e.Error()
		}
	}
	if decision.Action == protocol.ActionDeny {
		recordRun("refused", decision.Reason) // nobody was asked
		return protocol.MCPProxyResponse{Allowed: false, Reason: decision.Reason}
	}
	owner := g.hub.extensionOwner(ctx, sess)
	if owner {
		if e := g.hub.hooks(ctx, "PreToolUse", req.ToolName); e != nil {
			recordRun("refused", e.Error())
			return protocol.MCPProxyResponse{Reason: e.Error()}
		}
	}
	if req.ToolName == protocol.UserAuthTool && (!owner || trustDomain != domain.TrustDomainOwner) {
		why := say.T("只有本人可以连接飞书用户账号")
		recordRun("refused", why)
		return protocol.MCPProxyResponse{Reason: why}
	}
	if req.ToolName == protocol.PrivateImageTool || req.ToolName == protocol.UserDMTool {
		if !owner || trustDomain != domain.TrustDomainOwner || decision.Action != protocol.ActionAsk {
			why := say.T("只有本人可以使用飞书私信")
			recordRun("refused", why)
			return protocol.MCPProxyResponse{Reason: why}
		}
		// Approval names the immutable picture and the actual app, not just two mutable titles.
		bind := bindPrivateImage
		if req.ToolName == protocol.UserDMTool {
			bind = bindUserDM
		}
		bound, err := bind(ctx, g.hub, th.ID, req.Arguments)
		if err != nil {
			recordRun("refused", err.Error())
			return protocol.MCPProxyResponse{Reason: err.Error()}
		}
		req.Arguments = bound
	}
	if decision.Action == protocol.ActionAsk {
		if !g.consumeApprovedGrant(ctx, sess.ID, req.ToolName, req.Arguments) {
			apr, err := g.store.CreateApproval(ctx, domain.Approval{
				ID:        domain.ApprovalID(domain.NewID(toolAsk)),
				SessionID: sess.ID,
				ThreadID:  th.ID,
				NodeID:    sess.NodeID,
				Kind:      domain.ApprovalToolPerm,
				Payload:   fmt.Sprintf(`{"tool":%q,"args":%s}`, req.ToolName, string(req.Arguments)),
				Status:    domain.ApprovalPending,
			})
			if err != nil {
				recordRun("error", err.Error())
				return protocol.MCPProxyResponse{Allowed: false, Reason: err.Error()}
			}
			resBytes, _ := json.Marshal(map[string]any{"approval_id": apr.ID, "status": "pending_approval"})
			recordRun("pending", "explicit approval required ("+string(apr.ID)+")")
			why := "explicit approval required"
			if page := g.hub.pageFor(ctx, sess.ID, "/c/"+string(th.ID)); strings.Contains(page, "://") { // Feishu shows no card for this
				why = say.T("这一步要他本人批准。请他在[网页的这条对话](%s)里点「批准」，再回来说一声「继续」，那时原样再调用一次。", page)
			}
			return protocol.MCPProxyResponse{
				Allowed:  false,
				NeedsAsk: true,
				Reason:   why,
				Result:   resBytes,
			}
		}
	}

	if g.hub != nil {
		if err := startsDeskWork(ctx, g.hub, domain.ToolRun{SessionID: sess.ID, ThreadID: th.ID, Tool: req.ToolName}, ""); err != nil {
			return protocol.MCPProxyResponse{Reason: err.Error()}
		}
	}
	res, err := g.execute(ctx, sess, th, trustDomain, req.ToolName, req.Arguments)
	if owner {
		_ = g.hub.hooks(ctx, "PostToolUse", req.ToolName)
	}
	if err != nil {
		recordRun("error", err.Error())
		return protocol.MCPProxyResponse{Allowed: false, Reason: err.Error()}
	}
	raw, _ := json.Marshal(res)
	recordRun("ok", string(raw))
	return protocol.MCPProxyResponse{Allowed: true, Result: raw}
}

func outside(name string) string {
	if domain.IsExternalTrustDomain(name) {
		return name
	}
	return ""
}

// consumeApprovedGrant checks whether an approved, unconsumed one-shot tool_perm
// approval already exists for the exact (session_id, tool, target resource) tuple.
func (g *MCPGateway) consumeApprovedGrant(ctx context.Context, sessionID domain.SessionID, toolName string, reqArgs json.RawMessage) bool {
	if g.store == nil {
		return false
	}
	approved, err := g.store.ListApprovals(ctx, string(domain.ApprovalApproved))
	if err != nil || len(approved) == 0 {
		return false
	}
	for _, apr := range approved {
		if apr.SessionID != sessionID || apr.Kind != domain.ApprovalToolPerm || !time.Now().Before(apr.ExpiresAt) {
			continue
		}
		var pl struct {
			Tool string          `json:"tool"`
			Args json.RawMessage `json:"args"`
		}
		if err := json.Unmarshal([]byte(apr.Payload), &pl); err != nil || pl.Tool != toolName {
			continue
		}
		if (toolName == protocol.PrivateImageTool || toolName == protocol.UserDMTool) && !isToolAsk(apr.ID) {
			continue
		}
		if !grantArgsMatch(toolName, pl.Args, reqArgs) {
			continue
		}
		consumed, cErr := g.store.TryConsumeGrant(ctx, apr.ID)
		if cErr != nil {
			continue
		}
		if consumed {
			g.mu.Lock()
			if g.consumedGrants == nil {
				g.consumedGrants = make(map[domain.ApprovalID]bool)
			}
			g.consumedGrants[apr.ID] = true
			g.mu.Unlock()
			return true
		}
	}
	return false
}

// Bind every parameter affecting the operation, including the distinction
// between a recoverable forget and a permanent purge.
func grantArgsMatch(toolName string, grantedRaw, reqRaw json.RawMessage) bool {
	if toolName == protocol.PrivateImageTool || toolName == protocol.UserDMTool {
		// Both are marshalled from a fixed struct by the Hub.
		return len(reqRaw) > 0 && bytes.Equal(grantedRaw, reqRaw)
	}
	if toolName == "alex_extension_call" {
		var a, b connectorArgs
		if json.Unmarshal(grantedRaw, &a) != nil || json.Unmarshal(reqRaw, &b) != nil || !a.validID() {
			return false
		}
		var ga, gb bytes.Buffer
		return json.Compact(&ga, grantedRaw) == nil && json.Compact(&gb, reqRaw) == nil && bytes.Equal(ga.Bytes(), gb.Bytes())
	}
	var granted, requested struct {
		Path    string `json:"path"`
		Content string `json:"content"`
		Name    string `json:"name"`
		Purpose string `json:"purpose"`
		DocID   string `json:"doc_id"`
		Purge   bool   `json:"purge"`
	}
	if json.Unmarshal(grantedRaw, &granted) != nil || json.Unmarshal(reqRaw, &requested) != nil || granted != requested {
		return false
	}
	switch toolName {
	case "alex_write_file_scoped":
		return granted.Path != ""
	case "alex_secret_use":
		return granted.Name != ""
	case "alex_kb_forget":
		return granted.DocID != ""
	default:
		return false
	}
}

func (g *MCPGateway) execute(ctx context.Context, sess domain.Session, th domain.Thread, trustDomain string, tool string, argsJSON json.RawMessage) (any, error) {
	binding, ok := protocol.LookupBuiltin(tool)
	if !ok || binding.Run == nil {
		return nil, fmt.Errorf("unhandled tool %q (len=%d)", strings.TrimSpace(tool), len(argsJSON))
	}
	if binding.Offer == protocol.DeskOnly {
		h := g.hub
		if h == nil || !isDesk(ctx, h, th.ID) && !satThere(ctx, h, th.ID) || !h.localProfileAllowed(ctx, th) {
			return nil, say.Errorf("只有坐过总台的对话能用这个工具")
		}
	}
	return binding.Run(&builtinCall{g: g, sess: sess, th: th, trustDomain: trustDomain, tool: tool, args: argsJSON}, ctx)
}

type builtinCall struct {
	g                 *MCPGateway
	sess              domain.Session
	th                domain.Thread
	trustDomain, tool string
	args              json.RawMessage
}

func (c *builtinCall) Project(ctx context.Context) (any, error) {
	if c.g.hub == nil || c.trustDomain != domain.TrustDomainOwner {
		return nil, say.Errorf("仅限本人主助理")
	}
	return c.g.hub.projectTool(ctx, c.sess, c.tool, c.args)
}

func (c *builtinCall) OwnerRequest(ctx context.Context) (any, error) {
	return ownerRequest(ctx, c.g.hub, c.sess, c.th, c.args)
}

func (c *builtinCall) GoToRepository(ctx context.Context) (any, error) {
	return goToRepository(ctx, c.g.hub, c.sess, c.th, c.args)
}

func (c *builtinCall) Meet(ctx context.Context) (any, error) {
	return meetCards(ctx, c.g.hub, c.th.ID, c.args)
}

func (c *builtinCall) History(ctx context.Context) (any, error) {
	return historyAsked(ctx, c.g.hub, c.th, c.args)
}

func (c *builtinCall) Extension(ctx context.Context) (any, error) {
	return c.g.hub.extension(ctx, c.sess, c.tool == "alex_extension_list", c.args)
}

func (c *builtinCall) Ping(ctx context.Context) (any, error) {
	return map[string]any{"pong": "PONG_ALEX", "session_id": c.sess.ID, "node_id": c.sess.NodeID}, nil
}

func (c *builtinCall) WorktreeInfo(ctx context.Context) (any, error) {
	return map[string]any{
		"cwd":           c.sess.CWD,
		"worktree_path": c.sess.WorktreePath,
		"scope_roots":   c.sess.ScopeRoots,
		"prefix_hash":   c.sess.PrefixHash,
	}, nil
}

func (c *builtinCall) MissionStatus(ctx context.Context) (any, error) {
	var args struct {
		MissionID domain.MissionID `json:"mission_id"`
		All       bool             `json:"all"`
	}
	_ = json.Unmarshal(c.args, &args)
	return missionReport(ctx, c.g.hub, c.th, args.MissionID, args.All)
}

func (c *builtinCall) MissionRevise(ctx context.Context) (any, error) {
	var args struct {
		MissionID domain.MissionID `json:"mission_id"`
		Goal      string           `json:"goal"`
		Reason    string           `json:"reason"`
	}
	if err := json.Unmarshal(c.args, &args); err != nil {
		return nil, err
	}
	mid := args.MissionID
	if mid == "" {
		mid = c.th.MissionID
	}
	m, rev, note, err := reword(ctx, c.g, c.sess, c.th, mid, args.Goal, args.Reason)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"mission_id": m.ID, "revision_no": rev.RevisionNo, "revision_id": rev.ID}
	if note != "" {
		out["note"] = note
	}
	return out, nil
}

func (c *builtinCall) TaskUpdate(ctx context.Context) (any, error) {
	var args struct {
		TaskID        domain.TaskID     `json:"task_id"`
		Status        domain.TaskStatus `json:"status"`
		ReportSummary string            `json:"report_summary"`
		TranscriptRef string            `json:"transcript_ref"`
	}
	if err := json.Unmarshal(c.args, &args); err != nil {
		return nil, err
	}
	if err := c.g.store.UpdateTaskReport(ctx, args.TaskID, args.Status, args.ReportSummary, args.TranscriptRef); err != nil {
		return nil, err
	}
	return map[string]any{"task_id": args.TaskID, "status": args.Status}, nil
}

func (c *builtinCall) ThreadList(ctx context.Context) (any, error) {
	var args listArgs
	if len(c.args) > 0 {
		if err := json.Unmarshal(c.args, &args); err != nil {
			return nil, err
		}
	}
	out, err := threadList(ctx, c.g.hub, c.th, args)
	if err != nil {
		return nil, err
	}
	turnsBeside(ctx, c.g.hub, c.sess, c.th).mark(ctx, c.g.hub, out, 40)
	return out, nil
}

func (c *builtinCall) DeviceList(ctx context.Context) (any, error) {
	return deviceList(ctx, c.g.hub, c.sess)
}

func (c *builtinCall) DeviceSessions(ctx context.Context) (any, error) {
	return deviceSessionsFor(ctx, c.g.hub, c.sess, c.args)
}

func (c *builtinCall) FileThreads(ctx context.Context) (any, error) {
	return fileThreadsFor(ctx, c.g.hub, c.sess, c.th, c.args)
}

func (c *builtinCall) ThreadSearch(ctx context.Context) (any, error) {
	var args struct {
		Query string `json:"query"`
	}
	if err := json.Unmarshal(c.args, &args); err != nil {
		return nil, err
	}
	out, err := threadSearch(ctx, c.g.store, args.Query, c.th.ID)
	if err != nil {
		return nil, err
	}
	turnsBeside(ctx, c.g.hub, c.sess, c.th).mark(ctx, c.g.hub, out, 40)
	return out, nil
}

func (c *builtinCall) AskChoice(ctx context.Context) (any, error) {
	return askChoice(ctx, c.g.hub, c.sess, c.th, c.args)
}

func (c *builtinCall) Product(ctx context.Context) (any, error) {
	return recordProducts(ctx, c.g.hub, c.sess, c.th, c.args)
}

func (c *builtinCall) SecretList(ctx context.Context) (any, error) {
	if c.g.vault == nil {
		return map[string]any{"secrets": []any{}}, nil
	}
	metas, err := c.g.vault.ListSecrets(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{"secrets": metas}, nil
}

func (c *builtinCall) SecretUse(ctx context.Context) (any, error) {
	var args struct {
		Name    string `json:"name"`
		Purpose string `json:"purpose,omitempty"`
	}
	if err := json.Unmarshal(c.args, &args); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(args.Name)
	if name == "" {
		return nil, fmt.Errorf("secret name required")
	}
	if c.g.vault == nil {
		return nil, fmt.Errorf("vault not configured")
	}
	secretVal, scope, err := c.g.vault.GetSecret(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("secret %q unavailable", name)
	}
	// Never expose secret plaintext, substrings, length, or reversible digests in output/logs.
	_ = secretVal
	handleID := domain.NewID("sec")
	return map[string]any{
		"name":      name,
		"scope":     scope,
		"verified":  true,
		"handle_id": handleID,
		"redacted":  true,
		"note":      "secret resolved inside Hub vault; plaintext never returned to prompt or logs",
	}, nil
}

func (c *builtinCall) SessionSend(ctx context.Context) (any, error) {
	if domain.IsExternalTrustDomain(c.trustDomain) {
		return nil, fmt.Errorf("alex_session_send disabled in external trust_domain %q", c.trustDomain)
	}
	var args struct {
		Kind      string           `json:"kind"`
		SessionID domain.SessionID `json:"session_id"`
		ThreadID  domain.ThreadID  `json:"thread_id"`
		Message   string           `json:"message"`
		Prompt    string           `json:"prompt"`
	}
	if err := json.Unmarshal(c.args, &args); err != nil {
		return nil, err
	}
	targetID := domain.SessionID(strings.TrimSpace(string(args.SessionID)))
	msg := strings.TrimSpace(args.Message)
	if msg == "" {
		msg = strings.TrimSpace(args.Prompt)
	}
	if msg == "" {
		return nil, fmt.Errorf("message required")
	}
	if tid := domain.ThreadID(strings.TrimSpace(string(args.ThreadID))); tid != "" {
		last, err := c.g.store.GetLatestSessionByThread(ctx, tid)
		if err != nil || !onlyHis(ctx, c.g.hub, tid) {
			return nil, say.Errorf("没有带过去：没有这条对话，或者那里不只本人能看到。thread_id 用 %s 查", recapTool)
		}
		targetID = last.ID
	}
	if targetID == "" {
		return nil, fmt.Errorf("thread_id required")
	}
	fn := c.g.sender()
	if fn == nil {
		return nil, fmt.Errorf("session_send handler not configured")
	}
	if args.Kind != "" && args.Kind != "task" && args.Kind != "notification" {
		return nil, fmt.Errorf("kind must be task or notification")
	}
	return fn(ctx, c.sess, targetID, msg, args.Kind == "notification")
}

func (c *builtinCall) KBWrite(ctx context.Context) (any, error) {
	if domain.IsExternalTrustDomain(c.trustDomain) {
		return nil, fmt.Errorf("alex_kb_write disabled in external trust_domain %q", c.trustDomain)
	}
	var args struct {
		ID             string         `json:"id"`
		Title          string         `json:"title"`
		Content        string         `json:"content"`
		Kind           string         `json:"kind"`
		VisibilityRank *int           `json:"visibility_rank"`
		SourceRef      string         `json:"source_ref"`
		Keywords       []string       `json:"keywords"`
		Links          []sag2.DocLink `json:"links"`
	}
	if err := json.Unmarshal(c.args, &args); err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.Title) == "" || strings.TrimSpace(args.Content) == "" {
		return nil, fmt.Errorf("title and content required")
	}
	vis := domain.VisibilityPrivate
	if args.VisibilityRank != nil {
		vis = domain.NormalizeVisibilityRank(*args.VisibilityRank)
	}
	// Others find what is marked for them, in every group. A model asks for the
	// mark, only the owner gives it, also for new text in place of one that has it.
	trust := trustOf(ctx, c.g.hub, c.sess)
	asks := vis == domain.VisibilityExternalSafe && trust == domain.TrustDomainOwner
	if vis == domain.VisibilityExternalSafe {
		vis = domain.VisibilityPrivate
	}
	if idx := c.g.sag2(); idx != nil {
		doc, supersededID, err := idx.WriteDoc(ctx, sag2.Document{
			AsksPublic:     asks,
			ID:             args.ID,
			AgentID:        string(c.th.AgentID),
			Title:          args.Title,
			Body:           args.Content,
			Kind:           args.Kind,
			VisibilityRank: vis,
			TrustOrigin:    trust,
			SourceRef:      args.SourceRef,
			Tags:           searchWords(args.Keywords),
			Links:          args.Links,
		}, 0.72)
		if err != nil {
			return nil, err
		}
		out := map[string]any{
			"id":              doc.ID,
			"path":            doc.Path,
			"visibility_rank": doc.VisibilityRank,
			"title":           doc.Title,
			"superseded_id":   supersededID,
		}
		var notes []string
		if protocol.Scrub(args.Title) != args.Title || protocol.Scrub(args.Content) != args.Content {
			notes = append(notes, "Credentials were left out and read [REDACTED] now. Tell him so, and that they belong into the vault.")
		}
		if asks {
			notes = append(notes, "Saved as private. Whether others may read it waits for the owner's answer on the knowledge page. Tell him so.")
		}
		if len(notes) > 0 {
			out["note"] = strings.Join(notes, " ")
		}
		return out, nil
	}
	saved, err := c.g.store.UpsertKnowledgeItem(ctx, domain.KnowledgeItem{
		ID:             args.ID,
		AgentID:        c.th.AgentID,
		Title:          protocol.Scrub(args.Title),
		Content:        protocol.Scrub(args.Content),
		VisibilityRank: vis,
		TrustOrigin:    trust,
		SourceRef:      protocol.Scrub(args.SourceRef),
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"id":              saved.ID,
		"visibility_rank": saved.VisibilityRank,
		"title":           saved.Title,
	}, nil
}

func (c *builtinCall) KBSearch(ctx context.Context) (any, error) {
	var args struct {
		Query             string `json:"query"`
		Limit             int    `json:"limit"`
		MaxVisibilityRank *int   `json:"max_visibility_rank"`
	}
	if err := json.Unmarshal(c.args, &args); err != nil {
		return nil, err
	}
	maxAllowed := domain.VisibilityPrivate
	if domain.IsExternalTrustDomain(c.trustDomain) {
		maxAllowed = domain.VisibilityExternalSafe
	}
	effectiveMax := maxAllowed
	if args.MaxVisibilityRank != nil {
		reqMax := *args.MaxVisibilityRank
		if reqMax < domain.VisibilityExternalSafe || reqMax > domain.VisibilityPrivate {
			effectiveMax = domain.VisibilityExternalSafe
		} else if reqMax < maxAllowed {
			effectiveMax = reqMax
		}
	}
	var notes []map[string]any
	if effectiveMax == domain.VisibilityPrivate && strings.TrimSpace(args.Query) != "" && c.privateFeishuAllowed(ctx) {
		var e error
		notes, e = c.privateNotes(ctx, args.Query, "", args.Limit)
		if e != nil {
			return nil, e
		}
	}
	var sources, learned []map[string]string
	if effectiveMax == domain.VisibilityPrivate {
		learned = c.searchLearned(ctx, args.Query, args.Limit)
		sources = c.g.hub.externalSources(ctx, c.sess, args.Query)
	}
	if idx := c.g.sag2(); idx != nil {
		sr, err := idx.Search(ctx, sag2.SearchRequest{
			AgentID:           string(c.th.AgentID),
			Query:             args.Query,
			MaxVisibilityRank: effectiveMax,
			IncludeArchive:    effectiveMax == domain.VisibilityPrivate && c.g.maySearchArchive(ctx, c.sess, c.th, c.trustDomain),
			ArchiveAllowed:    func(source string) bool { return c.g.hub.visibleArchive(ctx, c.th.AgentID, source) },
			Limit:             args.Limit,
			MaxHops:           2,
		})
		if err != nil {
			return nil, err
		}
		for i, hit := range sr.Hits {
			if hit.Kind == "archive" {
				sr.Hits[i].Title = say.T("已完结 · %s", hit.Title)
			}
		}
		return map[string]any{
			"trust_domain":        c.trustDomain,
			"max_visibility_rank": effectiveMax,
			"degrade_level":       sr.DegradeLevel,
			"rewritten_terms":     sr.RewrittenTerms,
			"degrade_fallback":    sr.DegradeFallback,
			"related_paths":       sr.RelatedPaths,
			"items":               sr.Hits, "external_sources": sources, "private_feishu": notes, "conversation_knowledge": learned,
		}, nil
	}
	items, err := c.g.store.SearchKnowledgeItems(ctx, c.th.AgentID, args.Query, effectiveMax, args.Limit)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"trust_domain":        c.trustDomain,
		"max_visibility_rank": effectiveMax,
		"items":               items, "external_sources": sources, "private_feishu": notes, "conversation_knowledge": learned,
	}, nil
}

func (c *builtinCall) KBRead(ctx context.Context) (any, error) {
	var args struct {
		DocID string `json:"doc_id"`
	}
	if err := json.Unmarshal(c.args, &args); err != nil {
		return nil, err
	}
	docID := strings.TrimSpace(args.DocID)
	if docID == "" {
		return nil, fmt.Errorf("doc_id required")
	}
	if strings.HasPrefix(docID, "fsnote_") {
		if c.privateFeishuAllowed(ctx) {
			notes, e := c.privateNotes(ctx, "", docID, 1)
			if e == nil && len(notes) == 1 {
				return notes[0], nil
			}
		}
		return nil, fmt.Errorf("document unavailable")
	}
	maxAllowed := domain.VisibilityPrivate
	if domain.IsExternalTrustDomain(c.trustDomain) {
		maxAllowed = domain.VisibilityExternalSafe
	}
	if idx := c.g.sag2(); idx != nil {
		doc, err := idx.ReadDoc(ctx, docID, maxAllowed)
		if err != nil {
			return nil, err
		}
		if doc.Kind == "archive" && (!c.g.maySearchArchive(ctx, c.sess, c.th, c.trustDomain) || !c.g.hub.visibleArchive(ctx, c.th.AgentID, doc.SourceRef)) {
			return nil, fmt.Errorf("document unavailable")
		}
		if doc.Status != "active" || (doc.AgentID != "shared" && doc.AgentID != string(c.th.AgentID)) {
			return nil, fmt.Errorf("document unavailable")
		}
		return doc, nil
	}
	item, err := c.g.store.GetKnowledgeItem(ctx, docID, maxAllowed)
	if err != nil {
		return nil, err
	}
	if item.AgentID != "shared" && item.AgentID != c.th.AgentID {
		return nil, fmt.Errorf("document unavailable")
	}
	return item, nil
}

func (c *builtinCall) KBLinks(ctx context.Context) (any, error) {
	var args struct {
		DocID   string `json:"doc_id"`
		MaxHops int    `json:"max_hops"`
	}
	if err := json.Unmarshal(c.args, &args); err != nil {
		return nil, err
	}
	docID := strings.TrimSpace(args.DocID)
	if docID == "" {
		return nil, fmt.Errorf("doc_id required")
	}
	maxAllowed := domain.VisibilityPrivate
	if domain.IsExternalTrustDomain(c.trustDomain) {
		maxAllowed = domain.VisibilityExternalSafe
	}
	idx := c.g.sag2()
	if idx == nil {
		return nil, fmt.Errorf("sag2 index not configured")
	}
	edges, err := idx.LinksForAgent(ctx, string(c.th.AgentID), docID, args.MaxHops, maxAllowed)
	if err != nil {
		return nil, err
	}
	return map[string]any{"doc_id": docID, "max_visibility_rank": maxAllowed, "links": edges}, nil
}

func (c *builtinCall) KBForget(ctx context.Context) (any, error) {
	if domain.IsExternalTrustDomain(c.trustDomain) {
		return nil, fmt.Errorf("alex_kb_forget disabled in external trust_domain %q", c.trustDomain)
	}
	var args struct {
		DocID string `json:"doc_id"`
		Purge bool   `json:"purge"`
	}
	if err := json.Unmarshal(c.args, &args); err != nil {
		return nil, err
	}
	docID := strings.TrimSpace(args.DocID)
	if docID == "" {
		return nil, fmt.Errorf("doc_id required")
	}
	idx := c.g.sag2()
	if idx == nil {
		return nil, fmt.Errorf("sag2 index not configured")
	}
	doc, err := idx.ReadDoc(ctx, docID, domain.VisibilityPrivate)
	if err != nil || doc.AgentID != string(c.th.AgentID) || doc.Kind == "archive" && !c.g.maySearchArchive(ctx, c.sess, c.th, c.trustDomain) {
		return nil, fmt.Errorf("document unavailable")
	}
	out := map[string]any{"doc_id": docID}
	if args.Purge {
		if out["purged"], err = idx.Purge(ctx, docID); err != nil {
			return nil, err
		}
	} else {
		if out["trashed_to"], err = idx.Forget(ctx, docID); err != nil {
			return nil, err
		}
		out["recovery_window_hours"] = 24
	}
	// What he said before under the same title counts again.
	left, err := idx.ListOwnerMemories(ctx, doc.AgentID)
	if i := slices.IndexFunc(left, func(m sag2.MemoryEntry) bool {
		return strings.EqualFold(strings.TrimSpace(m.Title), strings.TrimSpace(doc.Title))
	}); err == nil && doc.Kind == "memory" && i >= 0 {
		out["counts_now"] = left[i]
		out["note"] = "同一个标题下还有 counts_now 这一条，现在以它为准。把它的内容告诉本人，由他决定要不要也忘掉"
	}
	return out, nil
}

func (c *builtinCall) IM(ctx context.Context) (any, error) {
	var args struct {
		Online   *string `json:"openlark_source"`
		Personal bool    `json:"personal_archive"`
		ChatID   string  `json:"chat_id"`
		Query    string  `json:"query"`
		Limit    int     `json:"limit"`
	}
	if err := json.Unmarshal(c.args, &args); err != nil {
		return nil, err
	}
	search := c.tool == "alex_im_search"
	query := strings.ToLower(strings.TrimSpace(args.Query))
	if search && query == "" {
		return nil, fmt.Errorf("query required")
	}
	args.ChatID = strings.TrimSpace(args.ChatID)
	if args.Online != nil {
		if !search || args.Personal || strings.TrimSpace(*args.Online) == "" || args.ChatID == "" {
			return nil, say.Errorf("在线搜索只允许一个来源和一个会话")
		}
		return c.onlineSearch(ctx, *args.Online, args.ChatID, strings.TrimSpace(args.Query), args.Limit)
	}
	if args.Personal {
		if !search {
			return nil, say.Errorf("个人档案需要指定搜索内容")
		}
		return c.searchPersonal(ctx, query, args.ChatID, args.Limit)
	}
	if domain.IsExternalTrustDomain(c.trustDomain) {
		own := strings.TrimPrefix(strings.TrimPrefix(c.trustDomain, "ext:"), "dm:")
		if strings.HasPrefix(own, "bot:") {
			return nil, fmt.Errorf("secondary bot history unavailable")
		}
		if own == "" || (args.ChatID != "" && args.ChatID != own) {
			return nil, fmt.Errorf("outside session chat")
		}
		args.ChatID = own
	}
	fc := c.g.feishu()
	if fc == nil {
		return nil, fmt.Errorf("feishu connector not configured")
	}
	if args.Limit <= 0 {
		args.Limit = 10
	}
	args.Limit = min(50, args.Limit)
	var msgs []feishu.Message
	var cov string
	var err error
	source := "feishu:" + args.ChatID
	if args.ChatID != "" {
		window := args.Limit
		if search {
			window = 50
		}
		msgs, cov, err = fc.ListRecentMessages(ctx, args.ChatID, window)
		if search {
			cov = "recent:50:" + cov
		}
	} else if search {
		msgs, cov, err = fc.SearchMessages(ctx, args.Query, args.Limit)
		if errors.Is(err, feishu.ErrSearchNeedsChat) {
			return feishu.NotSearched(), nil
		}
		source = "feishu:search"
	} else {
		return nil, fmt.Errorf("chat_id required")
	}
	if err != nil {
		return nil, err
	}
	var sb strings.Builder
	count := 0
	for _, m := range msgs {
		if args.ChatID != "" && m.ChatID != "" && m.ChatID != args.ChatID {
			continue
		}
		if m.Content == "" || m.Content == feishu.PlaceholderCardText || (search && args.ChatID != "" && !strings.Contains(strings.ToLower(m.Content), query)) {
			continue
		}
		fmt.Fprintf(&sb, "[%s by %s]: %s\n", m.MessageID, m.SenderID, m.Content)
		count++
		if count >= args.Limit {
			break
		}
	}
	wrapped, nonce := WrapExternalData(source, cov, strings.TrimSpace(sb.String()))
	return map[string]any{"trust_origin": "external", "coverage": cov, "nonce": nonce, "count": count, "wrapped_content": wrapped}, nil
}

func (c *builtinCall) ReadFileScoped(ctx context.Context) (any, error) {
	var args struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(c.args, &args); err != nil {
		return nil, err
	}
	if !protocol.IsWithinScopeRoots(args.Path, c.sess.ScopeRoots) {
		return nil, fmt.Errorf("path %q outside session scope_roots", args.Path)
	}
	nfs := c.g.fsClient()
	if nfs == nil {
		return nil, fmt.Errorf("node filesystem RPC not configured")
	}
	res, err := nfs.ReadFile(ctx, c.sess.NodeID, protocol.NodeFSReadParams{
		SessionID:  c.sess.ID,
		Path:       args.Path,
		ScopeRoots: c.sess.ScopeRoots,
		MaxBytes:   4096,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"path":      res.Path,
		"content":   res.Content,
		"truncated": res.Truncated,
	}, nil
}

func (c *builtinCall) WriteFileScoped(ctx context.Context) (any, error) {
	var args struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(c.args, &args); err != nil {
		return nil, err
	}
	if !protocol.IsWithinScopeRoots(args.Path, c.sess.ScopeRoots) {
		return nil, fmt.Errorf("path %q outside session scope_roots", args.Path)
	}
	nfs := c.g.fsClient()
	if nfs == nil {
		return nil, fmt.Errorf("node filesystem RPC not configured")
	}
	res, err := nfs.WriteFile(ctx, c.sess.NodeID, protocol.NodeFSWriteParams{
		SessionID:  c.sess.ID,
		Path:       args.Path,
		Content:    args.Content,
		ScopeRoots: c.sess.ScopeRoots,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"path":          res.Path,
		"bytes_written": res.BytesWritten,
	}, nil
}
