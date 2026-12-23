package hub

import (
	"context"
	"encoding/json"

	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

type projectToolInput struct {
	Project     string            `json:"project_id"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Repos       []string          `json:"repository_ids"`
	Revision    int               `json:"revision"`
	Primary     string            `json:"primary_id"`
	Reasons     map[string]string `json:"reasons"`
}
type projectDraft struct {
	projectToolInput
	Created time.Time `json:"created"`
}
type projectBrief struct {
	ID, Name, Description string
	Repositories          []store.RepositoryLink
}

var projectTools = []string{"alex_scan_repositories", "alex_list_projects", "alex_list_repositories", "alex_get_project_meta", "alex_suggest_project_repositories", "alex_prepare_project"}

func isProjectTool(tool string) bool { return slices.Contains(projectTools, tool) }
func (h *Hub) projectTool(ctx context.Context, session domain.Session, tool string, args json.RawMessage) (any, error) {
	if !h.extensionOwner(session) {
		return nil, say.Errorf("仅限本人网页主助理使用")
	}
	var in projectToolInput
	if len(args) > 24<<10 || json.Unmarshal(args, &in) != nil || len(in.Repos) > 50 || len(in.Name) > 240 || len(in.Description) > 3000 || store.RedactAndBoundPreview(string(args), len(args)) != string(args) {
		return nil, say.Errorf("请只提供项目描述、仓库标识和脱敏依据")
	}
	projects, e := h.store.ListProjects(ctx)
	if e != nil {
		return nil, e
	}
	inv, e := h.repoState(ctx)
	if e != nil {
		return nil, e
	}
	resolveRegisteredRepositories(inv, projects)
	var brief []projectBrief
	for _, p := range projects {
		if in.Project != "" && p.ID != in.Project {
			continue
		}
		brief = append(brief, projectBrief{p.ID, p.Name, store.RedactAndBoundPreview(p.Description, 800), p.Repositories})
		if in.Project != "" {
			in.Name = p.Name
			if in.Description == "" {
				in.Description = p.Description
			}
		}
	}
	if in.Project != "" && len(brief) != 1 {
		return nil, say.Errorf("未找到目标项目")
	}
	if tool == "alex_list_projects" {
		return brief, nil
	}
	if tool == "alex_scan_repositories" && len(inv.Nodes) == 0 {
		nodes, err := h.store.ListNodes(ctx)
		if err != nil {
			return nil, err
		}
		var ids []domain.NodeID
		for _, n := range nodes {
			if h.nodes.IsOnline(n.ID) {
				ids = append(ids, n.ID)
			}
		}
		if len(ids) == 0 {
			return nil, say.Errorf("没有可用的在线设备")
		}
		inv, err = h.discover(ctx, inv, ids, false)
		if err != nil {
			return nil, err
		}
		if err = h.saveRepoState(ctx, &inv); err != nil {
			return nil, err
		}
	}
	cards := repositoryCards(inv, projects)
	if tool == "alex_list_repositories" || tool == "alex_scan_repositories" {
		return map[string]any{"revision": inv.Revision, "repositories": cards, "scan_entry": "/repositories"}, nil
	}
	if tool == "alex_get_project_meta" {
		return map[string]any{"revision": inv.Revision, "projects": brief, "repositories": cards}, nil
	}
	if tool == "alex_suggest_project_repositories" {
		return map[string]any{"revision": inv.Revision, "candidates": suggestRepositories(cards, in.Project, in.Name, in.Description, in.Repos), "instructions": "按依赖证据核对候选。调用 alex_prepare_project 生成待确认草稿，不自动写入。"}, nil
	}
	if tool != "alex_prepare_project" {
		return nil, say.Errorf("未知仓库工具")
	}
	key, err := h.saveProjectDraft(ctx, session.ThreadID, inv, cards, in)
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	turn, ok := h.turnPrompt[session.ID]
	if ok && turn.recognition != nil {
		turn.proposalKey = key
		h.turnPrompt[session.ID] = turn
	}
	h.mu.Unlock()
	status := "needs_owner_confirmation"
	if ok && turn.recognition != nil && turn.recognition.Auto {
		status = "awaiting_hub_verification"
	}
	return map[string]any{"status": status, "review_url": "/projects?draft=" + key, "repository_count": len(in.Repos)}, nil
}
func (h *Hub) projectDraftHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.ownerWorkspace(r) || !h.ownerBrowserRequest(r) {
		http.Error(w, say.T("仅限本人查看"), http.StatusForbidden)
		return
	}
	id := r.URL.Query().Get("id")
	if r.Method != http.MethodGet || len(id) != 24 {
		http.Error(w, say.T("请从建议链接打开"), http.StatusBadRequest)
		return
	}
	raw, e := h.store.GetSystemState(r.Context(), "project-draft:"+id)
	var d projectDraft
	current, err := h.repoState(r.Context())
	if e != nil || err != nil || json.Unmarshal([]byte(raw), &d) != nil || h.now().Sub(d.Created) > 24*time.Hour || current.Revision != d.Revision || len(current.Nodes) == 0 {
		http.Error(w, say.T("建议已过期或清单有变化，请重新识别"), http.StatusConflict)
		return
	}
	writeJSON(w, 200, d)
}

func projectToolDigest(in projectToolInput) string {
	raw, _ := json.Marshal(in)
	return domain.ComputeHash(string(raw))
}

func (h *Hub) saveProjectDraft(ctx context.Context, thread domain.ThreadID, inv repositoryState, cards []repoCard, in projectToolInput) (string, error) {
	if len(in.Repos) > 50 {
		return "", say.Errorf("候选项过多")
	}
	if len(in.Repos) == 0 {
		return "", say.Errorf("没有要关联的仓库就不用预览。本人要新建项目时，用 alex_owner_request 的 create_project 直接建")
	}
	if in.Revision != inv.Revision || strings.TrimSpace(in.Name) == "" || in.Primary != "" && !slices.Contains(in.Repos, in.Primary) {
		return "", say.Errorf("请核对项目名称、仓库和当前清单版本")
	}
	for i, id := range in.Repos {
		if slices.Contains(in.Repos[:i], id) || !slices.ContainsFunc(cards, func(c repoCard) bool { return c.ID == id }) {
			return "", say.Errorf("只能选择当前清单中已授权的独立仓库")
		}
		why := strings.TrimSpace(in.Reasons[id])
		if why == "" || utf8.RuneCountInString(why) > 240 || strings.ContainsAny(why, "\n\r\x00") {
			return "", say.Errorf("每个仓库需给出简短的可核对依据")
		}
	}
	if len(in.Reasons) != len(in.Repos) {
		return "", say.Errorf("依据与仓库不匹配")
	}
	// A preview never grants permission to work in any of its directories.
	draft := projectDraft{in, h.now().UTC()}
	raw, err := json.Marshal(draft)
	if err != nil || len(raw) > 32<<10 {
		return "", say.Errorf("建议过长")
	}
	key := domain.ComputeHash(string(thread), projectToolDigest(in))[:24]
	if err = h.store.SetSystemState(ctx, "project-draft:"+key, string(raw)); err != nil {
		return "", err
	}
	return key, nil
}
