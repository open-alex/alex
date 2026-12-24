package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

func shorten(text string, n int) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) > n {
		return string(runes[:n]) + "…"
	}
	return string(runes)
}

// titleFrom names a conversation after its first sentence.
func titleFrom(said string) string {
	title := []rune(cleanThreadTitle(said))
	if len(title) > 48 {
		return string(title[:48]) + "..."
	}
	return string(title)
}

func (h *Hub) projectPolicy(w http.ResponseWriter, r *http.Request) {
	if !h.ownerWorkspace(r) {
		http.Error(w, say.T("请在本人网页管理项目托管范围"), http.StatusForbidden)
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
		http.Error(w, say.T("请明确项目和策略，或者明确停用"), http.StatusBadRequest)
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
	if req.ExternalMsgID != "" {
		ctx, release := once(r.Context(), h, req.ExternalMsgID)
		defer release()
		r = r.WithContext(ctx)
		again := req // one that never went out goes on in Send, where its old place counts
		if res, done, err := saidBefore(ctx, h, &again); done || err != nil {
			return res, err
		}
	}
	if h.verifiedOwner(r.Context(), req.ownerBinding) && req.missionItemID == "" && req.AgentName == "" && req.PersonaName == "" {
		if result, handled, err := stopCommand(r.Context(), h, req); handled {
			return result, err
		}
		if result, handled, err := answerAsked(r.Context(), h, req); handled || err != nil {
			return result, err
		}
		if !route {
			if saysStop(r.Context(), h, req, req.ThreadID) {
				return stopNamed(r.Context(), h, req, req.ThreadID, nil)
			}
			hearPlace(r.Context(), h, &req, req.ThreadID)
		}
	}
	if route {
		return h.IntakeSend(r.Context(), req)
	}
	if err := inDefaultProject(r.Context(), h, &req); err != nil {
		return SendResult{}, err
	}
	return h.Send(r.Context(), req)
}

// inDefaultProject opens a new conversation of the owner's in the default
// project, unless they said where. A conversation that goes on stays where it is.
func inDefaultProject(ctx context.Context, h *Hub, req *SendRequest) error {
	if req.ThreadID != "" || req.ownerBinding != webOwner || !h.verifiedOwner(ctx, req.ownerBinding) || req.missionItemID != "" || req.AgentName != "" || req.PersonaName != "" {
		return nil
	}
	if req.PermissionMode == domain.PermPlan || req.PermissionMode == domain.PermBypass || req.CWD != "" && req.CWD != "." || req.ProjectID != "" {
		return nil
	}
	// The private site does not drop a plain sentence into the default checkout
	// yet. See observeProject.
	if req.remoteWebOwner {
		return nil
	}
	projects, err := h.store.HostedProjects(ctx)
	if err != nil {
		return err
	}
	var selected domain.NodeID
	if req.NodeName != "" && req.NodeName != "auto" {
		selected = domain.NodeID(req.NodeName)
		if n, e := h.store.GetNodeByName(ctx, req.NodeName); e == nil {
			selected = n.ID
		}
	}
	if project, ok := store.MatchProject(projects, selected, req.ScopeRoots); !ok {
		return nil
	} else if anyOf(req.Nodes).has(project.NodeID) {
		req.NodeName, req.CWD = string(project.NodeID), project.Repository
	} else if holds(ctx, h, project.ID, req.Nodes) { // the device they named has it too
		req.ProjectID = project.ID
	}
	return nil
}

func projectMilestones(p store.ProjectPolicy) []string {
	steps := policyMilestones(p)
	for i, step := range steps {
		steps[i] = say.T(step)
	}
	return steps
}

func policyMilestones(p store.ProjectPolicy) []string {
	steps := []string{say.Later("独立检查通过")}
	if p.Finish == "commit" || p.Finish == "staging" {
		steps = append(steps, say.Later("提交已进入目标分支"))
	}
	if p.Finish == "staging" {
		steps = append(steps, say.Later("构建完成"), say.Later("演练站已切换"), say.Later("版本和设备已回读"))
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
