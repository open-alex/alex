package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

func shorten(text string, n int) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) > n {
		return string(runes[:n]) + "…"
	}
	return string(runes)
}

func (h *Hub) projectPolicy(w http.ResponseWriter, r *http.Request) {
	if !h.ownerWorkspace(r) {
		http.Error(w, "请在本人网页管理项目托管范围", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	if r.Method == http.MethodGet {
		list, err := h.store.HostedProjects(ctx)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, 200, list)
		return
	}
	if r.Method != http.MethodPut {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ProjectID string               `json:"project_id"`
		Policy    *store.ProjectPolicy `json:"policy"`
		Disable   bool                 `json:"disable"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	dec.DisallowUnknownFields()
	if dec.Decode(&body) != nil || body.ProjectID == "" || (body.Policy == nil) != body.Disable {
		http.Error(w, "请明确项目和策略，或者明确停用", http.StatusBadRequest)
		return
	}
	if err := h.store.SetProjectPolicy(ctx, body.ProjectID, body.Policy); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	h.bus.Publish("project.updated", map[string]any{"id": body.ProjectID})
	writeJSON(w, 200, map[string]any{"project_id": body.ProjectID, "enabled": body.Policy != nil})
}

// Only verified owner input enters the deterministic control path.
// Free-form work still goes to the selected native CLI. Remote content,
// copied quotes and automation payloads cannot grant control of a project.
func (h *Hub) submitWeb(r *http.Request, req SendRequest, route bool) (SendResult, error) {
	h.identifyWebRequest(r, &req)
	if err := h.authorizeRecognition(r, &req); err != nil {
		return SendResult{}, err
	}
	if answer, ok := h.nativeShortcut(r.Context(), req); ok {
		return h.receipt(r.Context(), req, "", answer)
	}
	if req.Channel == "web" && len(req.AssetIDs) == 0 && asksIdentity(req.Prompt) {
		answer := h.identityAnswer(req.ownerBinding)
		if req.ThreadID != "" {
			th, err := h.store.GetThread(r.Context(), req.ThreadID)
			if err != nil {
				return SendResult{}, err
			}
			if req.ownerBinding != "" && !h.localProfileAllowed(r.Context(), th) {
				answer = "此对话未授权使用本人档案。请在本人的新对话中询问。"
			}
		}
		return h.receipt(r.Context(), req, "", answer)
	}
	if h.verifiedOwner(r.Context(), req.ownerBinding) && req.missionItemID == "" && req.AgentName == "" && req.PersonaName == "" {
		if result, handled, err := stopCommand(r.Context(), h, req); handled {
			return result, err
		}
		if result, handled, err := h.ownerIntent(r.Context(), &req); handled || err != nil {
			return result, err
		}
	}
	if route {
		return h.IntakeSend(r.Context(), req)
	}
	return h.Send(r.Context(), req)
}

// ownerIntent hands the owner's words to the work that waits for them and opens a
// new conversation in the default project. What the words mean is up to the model.
func (h *Hub) ownerIntent(ctx context.Context, req *SendRequest) (SendResult, bool, error) {
	var none SendResult
	if req.PermissionMode == domain.PermPlan || req.PermissionMode == domain.PermBypass {
		return none, false, nil
	}
	if req.ThreadID != "" {
		th, err := h.store.GetThread(ctx, req.ThreadID)
		if err != nil || !h.localProfileAllowed(ctx, th) {
			return none, false, nil
		}
		return answerAsked(ctx, h, *req, th)
	}
	// The private site does not drop a plain sentence into the default checkout
	// yet. See observeProject.
	if req.remoteWebOwner || req.CWD != "" && req.CWD != "." {
		return none, false, nil
	}
	projects, err := h.store.HostedProjects(ctx)
	if err != nil {
		return none, false, err
	}
	var selected domain.NodeID
	if req.NodeName != "" && req.NodeName != "auto" {
		selected = domain.NodeID(req.NodeName)
		if n, e := h.store.GetNodeByName(ctx, req.NodeName); e == nil {
			selected = n.ID
		}
	}
	if project, ok := store.MatchProject(projects, selected, req.ScopeRoots); ok {
		req.NodeName, req.CWD = string(project.NodeID), project.Repository
	}
	return none, false, nil
}

func projectMilestones(p store.ProjectPolicy) []string {
	steps := []string{"独立检查通过"}
	if p.Finish == "commit" || p.Finish == "staging" {
		steps = append(steps, "提交已进入目标分支")
	}
	if p.Finish == "staging" {
		steps = append(steps, "构建完成", "演练站已切换", "版本和节点已回读")
	}
	return steps
}

func (h *Hub) soleActiveGoal(ctx context.Context, id string) domain.MissionID {
	var mid string
	err := h.store.Reader().QueryRowContext(ctx, `SELECT min(m.id) FROM missions m JOIN mission_workspace w ON m.id=w.mission_id WHERE w.project_id=? AND m.status='active' HAVING count(*)=1`, id).Scan(&mid)
	if err != nil {
		return ""
	}
	return domain.MissionID(mid)
}

func (h *Hub) boundProject(ctx context.Context, mid domain.MissionID, all []store.HostedProject) (store.HostedProject, bool) {
	var id string
	if h.store.Reader().QueryRowContext(ctx, "SELECT project_id FROM mission_workspace WHERE mission_id=?", mid).Scan(&id) == nil {
		for _, p := range all {
			if p.ID == id {
				return p, true
			}
		}
	}
	return store.HostedProject{}, false
}

func (h *Hub) receipt(ctx context.Context, req SendRequest, mid domain.MissionID, text string) (SendResult, error) {
	var out SendResult
	ag, per, err := h.EnsureDefaults(ctx)
	if err != nil {
		return out, err
	}
	var th domain.Thread
	if req.ThreadID == "" {
		ch, e := h.store.UpsertChat(ctx, domain.Chat{Channel: "web", ExternalChatID: "main", AgentID: ag.ID, PersonaID: per.ID})
		if e != nil {
			return out, e
		}
		th, err = h.store.CreateThread(ctx, domain.Thread{ChatID: ch.ID, AgentID: ag.ID, PersonaID: per.ID, MissionID: mid, Title: shorten(req.Prompt, 48), Status: "completed", SlotState: domain.SlotReleased})
	} else {
		th, err = h.store.GetThread(ctx, req.ThreadID)
	}
	if err != nil {
		return out, err
	}
	question := domain.Message{ThreadID: th.ID, ChatID: th.ChatID, SenderID: cmp.Or(req.Channel, "web"), Content: req.Prompt, ExternalMsgID: req.ExternalMsgID}
	if err = h.store.AppendReceipt(ctx, question, text); err != nil {
		return out, err
	}
	h.bus.Publish("mission.updated", map[string]any{"mission_id": mid, "thread_id": th.ID})
	return SendResult{ChatID: th.ChatID, ThreadID: th.ID, RouteAction: "receipt", StatusText: text}, nil
}
