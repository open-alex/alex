package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

var createProjectPhrase = regexp.MustCompile(`^(?:(?:请|帮我|给我|麻烦|先|再|现在|开始做一个新任务[，,。 ]*)\s*)*(?:创建|新建|建立|建)(?:一个|个)?(?:新)?项目(?:[，,。 ]*(?:名为|叫做|叫|名称为|取名为|项目名为|：|:)\s*([^，,。？?]{1,70}))?[。！! ]*$`)

func asksForGoal(text string) bool {
	if strings.ContainsAny(text, "?？\n「」“”`") || strings.Contains(text, "不要") || strings.Contains(text, "别") || strings.Contains(text, "不用") || strings.Contains(text, "先不") {
		return false
	}
	for _, intent := range []string{"设为目标", "新建目标", "创建目标", "新建事项", "托管这个", "持续推进", "推进到", "推进至", "推进这个", "负责到底", "做到收尾", "完成这一期", "把这个项目做好", "做完这个项目", "替我跟进", "帮我跟进", "完成这个项目", "继续推进"} {
		if strings.Contains(text, intent) {
			return true
		}
	}
	return false
}

func progressInquiry(text string) bool {
	if len([]rune(text)) > 80 || hasWorkInstruction(text) {
		return false
	}
	for _, phrase := range []string{"现在在做什么", "正在做什么", "哪些做了", "哪些还没做", "哪些还没完成", "整体进度", "进展如何", "哪些在跑", "有没有需要我", "有哪些等我", "还有哪些任务", "当前任务进度", "现在的进度", "目前的进度"} {
		if strings.Contains(text, phrase) {
			return true
		}
	}
	return false
}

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
		if result, handled, err := h.ownerIntent(r.Context(), &req, route); handled || err != nil {
			return result, err
		}
	}
	if route {
		return h.IntakeSend(r.Context(), req)
	}
	return h.Send(r.Context(), req)
}

func (h *Hub) ownerIntent(ctx context.Context, req *SendRequest, route bool) (SendResult, bool, error) {
	text := strings.TrimSpace(req.Prompt)
	none := SendResult{}
	var existing domain.Thread
	if req.ThreadID != "" {
		var err error
		existing, err = h.store.GetThread(ctx, req.ThreadID)
		if err != nil || !h.localProfileAllowed(ctx, existing) {
			return none, false, nil
		}
	}
	if len(req.AssetIDs) == 0 && (completionQuestion.MatchString(text) || reasonQuestion.MatchString(text)) {
		body, err := h.auditAnswer(ctx, existing.MissionID, reasonQuestion.MatchString(text))
		if err != nil {
			return none, true, err
		}
		res, err := h.receipt(ctx, *req, existing.MissionID, body)
		return res, true, err
	}
	if len(req.AssetIDs) == 0 && progressInquiry(text) {
		summary, err := h.coverageReport(ctx, req.ThreadID)
		if err != nil {
			return none, true, err
		}
		if summary == "" {
			summary = h.progressSummary(ctx, true)
		}
		if route {
			return SendResult{RouteAction: "status_reply", RouteBackend: "heuristic", RouteConfidence: 1, StatusText: summary}, true, nil
		}
		res, err := h.receipt(ctx, *req, existing.MissionID, summary)
		return res, true, err
	}
	if req.PermissionMode == domain.PermPlan || req.PermissionMode == domain.PermBypass {
		return none, false, nil
	}
	if len(req.AssetIDs) == 0 && coverageRequest.MatchString(text) {
		res, err := h.cover(ctx, *req, existing.MissionID)
		return res, true, err
	}
	if len(req.AssetIDs) == 0 && req.ThreadID == "" {
		if parts := createProjectPhrase.FindStringSubmatch(text); parts != nil {
			name := strings.Trim(strings.TrimSpace(parts[1]), "「」“”\"")
			if name == "" {
				name = "新项目 " + h.now().Local().Format("01-02 15:04:05")
			}
			project, err := h.store.SaveProject(ctx, store.Project{Name: name})
			if err != nil {
				return none, true, err
			}
			ag, _, err := h.EnsureDefaults(ctx)
			if err != nil {
				return none, true, err
			}
			m, _, err := h.store.CreateLinkedMission(ctx, domain.Mission{Title: name + " · 启动", AgentID: ag.ID}, projectSetupGoal, nil, nil, "owner", project, "")
			if err != nil {
				return none, true, err
			}
			msg := fmt.Sprintf("已创建项目 [%s](/projects/%s)，本次对话已关联。直接告诉我希望交付什么，后续工作会留在这个项目里。", name, project)
			res, err := h.receipt(ctx, *req, m.ID, msg)
			h.bus.Publish("project.updated", map[string]any{"id": project})
			return res, true, err
		}
	}
	projects, err := h.store.HostedProjects(ctx)
	if err != nil {
		return none, false, err
	}
	paths := append([]string(nil), req.ScopeRoots...)
	if req.CWD != "" && req.CWD != "." {
		paths = append(paths, req.CWD)
	}
	var selected domain.NodeID
	if req.NodeName != "" && req.NodeName != "auto" {
		selected = domain.NodeID(req.NodeName)
		if n, e := h.store.GetNodeByName(ctx, req.NodeName); e == nil {
			selected = n.ID
		}
	}
	project, hasProject := store.MatchProject(projects, selected, paths)
	if existing.MissionID != "" {
		project, hasProject = h.boundProject(ctx, existing.MissionID, projects)
	}
	if len(req.AssetIDs) == 0 {
		if res, handled, e := h.waitIntent(ctx, *req, existing, project); handled || e != nil {
			return res, handled, e
		}
	}
	if req.remoteWebOwner {
		// The private site neither registers goals nor drops a plain sentence
		// into the default checkout yet. See observeProject.
		return none, false, nil
	}
	if !asksForGoal(text) || len(req.AssetIDs) > 0 {
		if hasProject && (req.CWD == "" || req.CWD == ".") && req.ThreadID == "" {
			req.NodeName = string(project.NodeID)
			req.CWD = project.Repository
		}
		return none, false, nil
	}
	if err = takesGoal(ctx, h, req.ThreadID); err != nil {
		return none, true, err
	}
	mid := existing.MissionID
	if mid == "" && hasProject && req.ThreadID == "" && !strings.Contains(text, "新建") && !strings.Contains(text, "创建") {
		mid = h.soleActiveGoal(ctx, project.ID)
		if mid != "" {
			c, e := h.store.Control(ctx, mid)
			if e != nil {
				return none, true, e
			}
			if c.WaitID != "" || c.Asked || c.Job != nil {
				mid = ""
			}
		}
	}
	if mid == "" {
		ag, _, e := h.EnsureDefaults(ctx)
		if e != nil {
			return none, true, e
		}
		milestones := []string{"目标已落实", "交付结果已核验"}
		if hasProject {
			milestones = projectMilestones(project.ProjectPolicy)
		}
		m, _, e := h.store.CreateLinkedMission(ctx, domain.Mission{AgentID: ag.ID, Title: shorten(text, 48)}, text, nil, milestones, "owner", project.ID, req.ThreadID)
		if e != nil {
			return none, true, e
		}
		mid = m.ID
	}
	if hasProject {
		req.NodeName = string(project.NodeID)
		req.CWD = project.Repository
	}
	result, e := h.InstructMission(ctx, mid, MissionInstructRequest{ThreadID: req.ThreadID, Instruction: text, NodeName: req.NodeName, CWD: req.CWD, Harness: req.Harness, Tier: req.Tier, Model: req.Model, Effort: req.Effort, AuthorID: "owner", fromOwnerWeb: true})
	if e != nil {
		return none, true, e
	}
	if result.SendResult != nil {
		out := *result.SendResult
		out.StatusText = "已接手目标，进度会保存在事项中。"
		return out, true, nil
	}
	return SendResult{ThreadID: req.ThreadID, Queued: true, StatusText: "已加入原事项，当前工作结束后继续。", RouteAction: "status_reply"}, true, nil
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
	return h.receiptWithCoverage(ctx, req, mid, text, nil)
}

func (h *Hub) receiptWithCoverage(ctx context.Context, req SendRequest, mid domain.MissionID, text string, coverage json.RawMessage) (SendResult, error) {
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
	if err = h.store.AppendReceipt(ctx, th, req.Prompt, text, coverage); err != nil {
		return out, err
	}
	h.bus.Publish("mission.updated", map[string]any{"mission_id": mid, "thread_id": th.ID})
	return SendResult{ChatID: th.ChatID, ThreadID: th.ID, RouteAction: "receipt", StatusText: text}, nil
}
